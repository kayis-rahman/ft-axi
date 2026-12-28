package colabgpu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	webHost = "mac.example-tailnet.ts.net:8473"
	webUser = "owner@example.com"
)

func newPage(t *testing.T, maxUnits float64) (*chatRun, *Web) {
	t.Helper()
	r := newChatRun(t)
	ctx, cancel := context.WithCancel(context.Background())
	w := NewWeb(ctx, r.tool, webHost, webUser, maxUnits)
	t.Cleanup(func() { cancel(); w.Wait() })
	return r, w
}

// send is one request as tailscale serve passes it on from the owner's phone.
func send(w *Web, method, path, body string, edit ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+webHost+path, strings.NewReader(body))
	req.Header.Set("Tailscale-User-Login", webUser)
	if method == "POST" {
		req.Header.Set("X-Fm-Chat", "1")
	}
	for _, e := range edit {
		e(req)
	}
	rec := httptest.NewRecorder()
	w.ServeHTTP(rec, req)
	return rec
}

func waitState(t *testing.T, w *Web, ok func(webState) bool) webState {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var s webState
		rec := send(w, "GET", "/state", "")
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out at %+v", s)
		}
	}
}

func in(state string) func(webState) bool { return func(s webState) bool { return s.State == state } }

// Intent: "Run and give me the url to chat", then "Stick with 5 min idle close
// it": the page answers, the runtime stops when no question comes, and the same
// link starts it again.
func TestPageChatsClosesWhenIdleAndStartsAgain(t *testing.T) {
	r, w := newPage(t, 5)
	r.tool.Idle = time.Second
	send(w, "POST", "/start", "")
	waitState(t, w, in("ready"))
	question := "one line\nand another"
	if rec := send(w, "POST", "/ask", question); rec.Code != http.StatusOK {
		t.Fatalf("ask: %d %s", rec.Code, rec.Body)
	}
	s := waitState(t, w, func(s webState) bool { return s.State == "ready" && len(s.Messages) == 2 })
	want := []message{{"user", question}, {"assistant", strings.TrimRight(answerTo(question), "\n")}}
	if s.Messages[0] != want[0] || s.Messages[1] != want[1] {
		t.Errorf("messages = %q", s.Messages)
	}
	s = waitState(t, w, in("stopped"))
	if s.Note != "Stopped after 1s without a question." || r.up(t) != "" || len(stops(t, r.log)) != 1 {
		t.Errorf("note %q, up %q, stops %q", s.Note, r.up(t), stops(t, r.log))
	}
	send(w, "POST", "/start", "")
	waitState(t, w, in("ready"))
	if news := callsTo(t, r.log, "new"); len(news) != 2 {
		t.Errorf("want a second runtime, rented %q", news)
	}
}

// Intent: "Make the link reachable only by the owner"; "No public tunnel".
func TestPageAnswersOnlyItsOwnerAtItsOwnAddress(t *testing.T) {
	r, w := newPage(t, 5)
	for name, c := range map[string]struct {
		method, path string
		edit         func(*http.Request)
	}{
		"no login":            {"GET", "/", func(q *http.Request) { q.Header.Del("Tailscale-User-Login") }},
		"another login":       {"POST", "/start", func(q *http.Request) { q.Header.Set("Tailscale-User-Login", "guest@example.com") }},
		"another host name":   {"POST", "/start", func(q *http.Request) { q.Host = "attacker.example:8473" }},
		"another site's form": {"POST", "/start", func(q *http.Request) { q.Header.Del("X-Fm-Chat") }},
	} {
		if rec := send(w, c.method, c.path, "", c.edit); rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	w.Wait()
	if got := callsTo(t, r.log, "new"); len(got) != 0 {
		t.Errorf("a refused request rented %q", got)
	}
	if rec := send(w, "GET", "/", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<title>Chat</title>") {
		t.Errorf("the owner got %d", rec.Code)
	}
}

// The server Pi starts keeps the 5 unit limit across restarts, as a limit per day.
func TestTheSpendingLimitHoldsForADayAcrossServers(t *testing.T) {
	r, first := newPage(t, 2.73*4/3600) // 4 seconds of an L4
	first.minRun = 0
	first.DayFile = filepath.Join(t.TempDir(), "spent")
	send(first, "POST", "/start", "")
	waitState(t, first, in("stopped"))
	first.Wait()

	restarted := NewWeb(context.Background(), r.tool, webHost, webUser, first.MaxUnits)
	restarted.DayFile = first.DayFile
	restarted.minRun = 3 * time.Second // more than the day has left, less than a new day's
	send(restarted, "POST", "/start", "")
	s := waitState(t, restarted, in("stopped"))
	if !strings.HasPrefix(s.Note, "Not started") || len(callsTo(t, r.log, "new")) != 1 {
		t.Errorf("note %q, rented %q", s.Note, callsTo(t, r.log, "new"))
	}

	if err := os.WriteFile(first.DayFile, []byte("2000-01-01 5.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nextDay := NewWeb(context.Background(), r.tool, webHost, webUser, 5)
	nextDay.DayFile = first.DayFile
	t.Cleanup(func() { send(nextDay, "POST", "/stop", ""); nextDay.Wait() })
	send(nextDay, "POST", "/start", "")
	waitState(t, nextDay, in("ready"))
}

// Intent: "Spend at most 5 Colab units in total".
func TestPageNeverRunsPastItsSpendingLimit(t *testing.T) {
	t.Run("too little left to load the model", func(t *testing.T) {
		r, w := newPage(t, 0.2) // under 6 minutes of an L4
		send(w, "POST", "/start", "")
		s := waitState(t, w, in("stopped"))
		if !strings.HasPrefix(s.Note, "Not started") || len(callsTo(t, r.log, "new")) != 0 {
			t.Errorf("note %q, rented %q", s.Note, callsTo(t, r.log, "new"))
		}
	})
	t.Run("runs out while ready", func(t *testing.T) {
		r, w := newPage(t, 2.73*4/3600) // 4 seconds of an L4
		w.minRun = 0
		send(w, "POST", "/start", "")
		s := waitState(t, w, func(s webState) bool { return s.State == "stopped" })
		if s.Note != "Stopped: the spending limit is reached." || r.up(t) != "" {
			t.Errorf("note %q, up %q", s.Note, r.up(t))
		}
		if s.Used <= 0 || s.Used > s.Max {
			t.Errorf("used %f of %f", s.Used, s.Max)
		}
	})
}

// Intent: "Use the L4; take an A100 only if L4 is full."
func TestPageTakesAnA100OnlyWhenL4IsFull(t *testing.T) {
	r, w := newPage(t, 5)
	t.Setenv("FAKE_COLAB_FULL", "L4")
	send(w, "POST", "/start", "")
	s := waitState(t, w, in("ready"))
	news := callsTo(t, r.log, "new")
	if len(news) != 2 || !strings.HasSuffix(news[0], "--gpu L4") || !strings.HasSuffix(news[1], "--gpu A100") {
		t.Errorf("rented %q", news)
	}
	if s.GPU != "A100" || s.Rate != rates["A100"] {
		t.Errorf("page shows %s at %v", s.GPU, s.Rate)
	}
}

// A request of 2026-12-26: jobs take as many GPUs as Colab grants on one account,
// and a refused one waits and retries.
func TestPageWaitsWhileTheAccountIsFullAndStartsWhenItIsNot(t *testing.T) {
	r, w := newPage(t, 5)
	w.retry = 50 * time.Millisecond
	t.Setenv("FAKE_COLAB_LIMIT", "1")
	full(t, r.sessions)
	send(w, "POST", "/start", "")
	waitState(t, w, func(s webState) bool { return s.State == "waiting" && len(callsTo(t, r.log, "new")) >= 2 })
	free(t, r.sessions)
	waitState(t, w, in("ready"))
}

// Standing ruling: work waiting for a Colab GPU retries every minute by default.
func TestDefaultRetryIsOneMinute(t *testing.T) {
	_, w := newPage(t, 5)
	if w.retry != time.Minute {
		t.Errorf("default retry = %s, want 1m", w.retry)
	}
}

// Standing ruling: work waiting for a Colab GPU retries every minute instead of
// giving up. Seen live on 2026-12-25: L4 and A100 both refused with HTTP 503.
func TestPageRetriesWhileColabIsFullAndChargesNothing(t *testing.T) {
	r, w := newPage(t, 5)
	w.retry = 200 * time.Millisecond
	t.Setenv("FAKE_COLAB_FULL", "L4 A100")
	send(w, "POST", "/start", "")
	s := waitState(t, w, func(s webState) bool { return len(callsTo(t, r.log, "new")) >= 4 && s.State == "waiting" })
	if s.Used != 0 || !strings.HasPrefix(s.Note, "Colab grants no L4 or A100 now: no free machine. Trying again every") {
		t.Errorf("used %f, note %q", s.Used, s.Note)
	}
	if strings.Contains(s.Note, "already holds a GPU") {
		t.Errorf("also named a held GPU in %q", s.Note)
	}
	// Seen live on 2026-12-25: the waiting page still showed the A100's rate.
	if s.GPU != "" || s.Rate != 0 {
		t.Errorf("waiting page shows %q at %v", s.GPU, s.Rate)
	}
	t.Setenv("FAKE_COLAB_FULL", "")
	waitState(t, w, in("ready"))
}

// Seen live on 2026-12-25: the page said the model was loading while a GPU was
// only being requested. It shows no rate and no loading until Colab grants one.
func TestPageSaysRequestingUntilColabGrantsAGPU(t *testing.T) {
	r, w := newPage(t, 5)
	grant, loaded := filepath.Join(r.dir, "grant"), filepath.Join(r.dir, "loaded")
	t.Setenv("FAKE_COLAB_GRANT", grant)
	t.Setenv("FAKE_COLAB_LOADED", loaded)
	send(w, "POST", "/start", "")
	s := waitState(t, w, func(webState) bool { return len(callsTo(t, r.log, "new")) == 1 })
	if s.State != "requesting" || s.GPU != "" || s.Rate != 0 {
		t.Errorf("while requesting: %s, %q at %v", s.State, s.GPU, s.Rate)
	}
	api := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "http://"+webHost+"/v1/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w.API(webHost).ServeHTTP(api, req)
	if !strings.Contains(api.Body.String(), "it is requesting a GPU") {
		t.Errorf("the API said %s", api.Body)
	}
	if err := os.WriteFile(grant, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s = waitState(t, w, in("starting"))
	if s.GPU != "L4" || s.Rate != rates["L4"] {
		t.Errorf("while loading: %q at %v", s.GPU, s.Rate)
	}
	if err := os.WriteFile(loaded, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitState(t, w, in("ready"))
}

// Intent: the page tells a 412 refusal (this account already holds a GPU)
// apart from a 503 refusal (no free machine), while waiting and when stopped.
func TestPageNoteNamesWhyColabRefused(t *testing.T) {
	const held, noMachine = "this account already holds a GPU", "no free machine"
	for _, c := range []struct {
		name, want, not string
		refuse          func(t *testing.T, r *chatRun)
	}{
		{"412", held, noMachine, func(t *testing.T, r *chatRun) {
			t.Setenv("FAKE_COLAB_LIMIT", "1")
			full(t, r.sessions)
		}},
		{"503", noMachine, held, func(t *testing.T, _ *chatRun) { t.Setenv("FAKE_COLAB_FULL", "L4 A100") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Run("waiting", func(t *testing.T) {
				r, w := newPage(t, 5)
				w.retry = 50 * time.Millisecond
				c.refuse(t, r)
				send(w, "POST", "/start", "")
				s := waitState(t, w, func(s webState) bool {
					return s.State == "waiting" && strings.Contains(s.Note, "Colab grants no L4 or A100 now: "+c.want+".")
				})
				if strings.Contains(s.Note, c.not) {
					t.Errorf("also said %q in %q", c.not, s.Note)
				}
				if s.Used != 0 || !strings.Contains(s.Note, "Trying again every") {
					t.Errorf("used %f, note %q", s.Used, s.Note)
				}
			})
			t.Run("stopped", func(t *testing.T) {
				r, w := newPage(t, 5)
				c.refuse(t, r)
				w.Once = true
				send(w, "POST", "/start", "")
				s := waitState(t, w, in("stopped"))
				if want := "Colab grants no L4 or A100 now: " + c.want + "."; s.Note != want {
					t.Errorf("note %q, want %q", s.Note, want)
				}
				if got := callsTo(t, r.log, "new"); len(got) != 2 {
					t.Errorf("rented %q, want L4 and A100", got)
				}
			})
		})
	}
}

// The page's Stop button releases the runtime at once.
func TestPageStopReleasesTheRuntime(t *testing.T) {
	r, w := newPage(t, 5)
	send(w, "POST", "/start", "")
	waitState(t, w, in("ready"))
	send(w, "POST", "/stop", "")
	s := waitState(t, w, in("stopped"))
	if s.Note != "Stopped." || r.up(t) != "" || len(stops(t, r.log)) != 1 {
		t.Errorf("note %q, up %q, stops %q", s.Note, r.up(t), stops(t, r.log))
	}
}
