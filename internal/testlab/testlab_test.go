package testlab

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// rotation gives alpha Sunday, Monday and Thursday, beta Tuesday and Friday,
// gamma Wednesday and Saturday.
func rotation() Rotation {
	return NewRotation(settingstest.Example().Testlab)
}

// Intent: each weekday's turn is the one the settings file names for it.
func TestRepoFor(t *testing.T) {
	// 2026-12-20 is a Sunday.
	want := []string{"alpha", "alpha", "beta", "gamma", "alpha", "beta", "gamma"}
	for i, w := range want {
		d := time.Date(2026, 12, 20+i, 12, 0, 0, 0, time.UTC)
		if got := rotation().RepoFor(d); got != w {
			t.Errorf("%s: got %s want %s", d.Weekday(), got, w)
		}
	}
}

type fake struct {
	mu       sync.Mutex
	runs     int
	posts    []string
	postBody string
	auth     string
	query    string
	status   int
}

func (f *fake) server() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth = r.Header.Get("Authorization")
		if r.Method == "POST" {
			b, _ := io.ReadAll(r.Body)
			f.posts = append(f.posts, r.URL.Path)
			f.postBody = string(b)
			if f.status != 0 {
				w.WriteHeader(f.status)
				w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
				return
			}
			w.WriteHeader(204)
			return
		}
		f.query = r.URL.Query().Get("created")
		if f.query == "" {
			w.WriteHeader(400)
			return
		}
		w.Write([]byte(`{"total_count":` + string(rune('0'+f.runs)) + `}`))
	}))
}

func client(s *httptest.Server) *Client {
	return &Client{BaseURL: s.URL, Owner: "example", HTTP: s.Client(), Token: func(context.Context) (string, error) { return "sekret-token", nil }}
}

// Intent: call workflow_dispatch on testlab-rotation.yml.
func TestDispatchRequest(t *testing.T) {
	f := &fake{}
	s := f.server()
	defer s.Close()
	if err := client(s).Dispatch(context.Background(), "alpha"); err != nil {
		t.Fatal(err)
	}
	if len(f.posts) != 1 || f.posts[0] != "/repos/example/alpha/actions/workflows/testlab-rotation.yml/dispatches" {
		t.Fatalf("posts: %v", f.posts)
	}
	if f.postBody != `{"inputs":{"platforms":"both"},"ref":"main"}` {
		t.Errorf("body: %s", f.postBody)
	}
	if f.auth != "Bearer sekret-token" {
		t.Errorf("auth header not sent")
	}
}

// Intent: a refused sign-in is reported, and the credential never printed.
func TestDispatchRefusedHidesToken(t *testing.T) {
	f := &fake{status: 403}
	s := f.server()
	defer s.Close()
	err := client(s).Dispatch(context.Background(), "alpha")
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("want 403 error, got %v", err)
	}
	if strings.Contains(err.Error(), "sekret-token") {
		t.Error("token leaked")
	}
}

// Intent: start at 10:23, and never run a day twice.
func TestTick(t *testing.T) {
	sunday := func(h, m int) time.Time { return time.Date(2026, 12, 20, h, m, 0, 0, time.UTC) }
	cases := []struct {
		name  string
		now   time.Time
		runs  int
		want  string
		posts int
	}{
		{"before 10:23", sunday(10, 22), 0, "too-early", 0},
		{"at 10:23", sunday(10, 23), 0, "dispatched", 1},
		{"late catch-up after sleep", sunday(21, 40), 0, "dispatched", 1},
		{"cron already ran today", sunday(10, 30), 1, "already-run", 0},
	}
	for _, c := range cases {
		f := &fake{runs: c.runs}
		s := f.server()
		o, err := Tick(context.Background(), client(s), rotation(), c.now, false)
		s.Close()
		if c.runs > 0 && f.query != ">=2026-12-20T08:00:00Z" {
			t.Errorf("%s: runs counted from %q", c.name, f.query)
		}
		if err != nil || o.Action != c.want || o.Repo != "alpha" || len(f.posts) != c.posts {
			t.Errorf("%s: got %+v err %v posts %d", c.name, o, err, len(f.posts))
		}
	}
}
