package colabgpu

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newServer(t *testing.T, maxUnits float64) (*chatRun, *Server) {
	t.Helper()
	r := newChatRun(t)
	return r, startServer(t, r, maxUnits)
}

func startServer(t *testing.T, r *chatRun, maxUnits float64) *Server {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := NewServer(ctx, r.tool, maxUnits)
	t.Cleanup(func() { cancel(); w.Wait() })
	return w
}

type serverState struct {
	State, Note, GPU string
	Rate, Used, Max  float64
}

func readState(w *Server) serverState {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := serverState{State: w.state, Note: w.note, Max: w.MaxUnits, Used: w.spent + w.running()}
	// The meter runs from the request, but a GPU Colab has not granted has no
	// rate to show.
	switch w.state {
	case "starting", "ready", "answering":
		s.GPU, s.Rate = w.gpu, w.rate
	}
	return s
}

func waitState(t *testing.T, w *Server, ok func(serverState) bool) serverState {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s := readState(w)
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out at %+v", s)
		}
	}
}

func in(state string) func(serverState) bool {
	return func(s serverState) bool { return s.State == state }
}

// The server Pi starts keeps the 5 unit limit across restarts, as a limit per day.
func TestTheSpendingLimitHoldsForADayAcrossServers(t *testing.T) {
	r, first := newServer(t, 2.73*4/3600) // 4 seconds of an L4
	first.minRun = 0
	first.DayFile = filepath.Join(t.TempDir(), "spent")
	first.Start()
	waitState(t, first, in("stopped"))
	first.Wait()

	restarted := startServer(t, r, first.MaxUnits)
	restarted.DayFile = first.DayFile
	restarted.minRun = 3 * time.Second // more than the day has left, less than a new day's
	restarted.Start()
	s := waitState(t, restarted, in("stopped"))
	if !strings.HasPrefix(s.Note, "Not started") || len(callsTo(t, r.log, "new")) != 1 {
		t.Errorf("note %q, rented %q", s.Note, callsTo(t, r.log, "new"))
	}

	if err := os.WriteFile(first.DayFile, []byte("2000-01-01 5.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nextDay := startServer(t, r, 5)
	nextDay.DayFile = first.DayFile
	nextDay.Start()
	waitState(t, nextDay, in("ready"))
}

// Intent: "Spend at most 5 Colab units in total".
func TestServerNeverRunsPastItsSpendingLimit(t *testing.T) {
	t.Run("too little left to load the model", func(t *testing.T) {
		r, w := newServer(t, 0.2) // under 6 minutes of an L4
		w.Start()
		s := waitState(t, w, in("stopped"))
		if !strings.HasPrefix(s.Note, "Not started") || len(callsTo(t, r.log, "new")) != 0 {
			t.Errorf("note %q, rented %q", s.Note, callsTo(t, r.log, "new"))
		}
	})
	t.Run("runs out while ready", func(t *testing.T) {
		r, w := newServer(t, 2.73*4/3600) // 4 seconds of an L4
		w.minRun = 0
		w.Start()
		s := waitState(t, w, in("stopped"))
		if s.Note != "Stopped: the spending limit is reached." || r.up(t) != "" {
			t.Errorf("note %q, up %q", s.Note, r.up(t))
		}
		if s.Used <= 0 || s.Used > s.Max {
			t.Errorf("used %f of %f", s.Used, s.Max)
		}
	})
}

// Intent: "Use the L4; take an A100 only if L4 is full."
func TestServerTakesAnA100OnlyWhenL4IsFull(t *testing.T) {
	r, w := newServer(t, 5)
	t.Setenv("FAKE_COLAB_FULL", "L4")
	w.Start()
	s := waitState(t, w, in("ready"))
	news := callsTo(t, r.log, "new")
	if len(news) != 2 || !strings.HasSuffix(news[0], "--gpu L4") || !strings.HasSuffix(news[1], "--gpu A100") {
		t.Errorf("rented %q", news)
	}
	if s.GPU != "A100" || s.Rate != rates["A100"] {
		t.Errorf("server shows %s at %v", s.GPU, s.Rate)
	}
}

// A request of 2026-12-26: jobs take as many GPUs as Colab grants on one account,
// and a refused one waits and retries.
func TestServerWaitsWhileTheAccountIsFullAndStartsWhenItIsNot(t *testing.T) {
	r, w := newServer(t, 5)
	w.retry = 50 * time.Millisecond
	t.Setenv("FAKE_COLAB_LIMIT", "1")
	full(t, r.sessions)
	w.Start()
	waitState(t, w, func(s serverState) bool { return s.State == "waiting" && len(callsTo(t, r.log, "new")) >= 2 })
	free(t, r.sessions)
	waitState(t, w, in("ready"))
}

// Standing ruling: work waiting for a Colab GPU retries every minute by default.
func TestDefaultRetryIsOneMinute(t *testing.T) {
	_, w := newServer(t, 5)
	if w.retry != time.Minute {
		t.Errorf("default retry = %s, want 1m", w.retry)
	}
}

// Standing ruling: work waiting for a Colab GPU retries every minute instead of
// giving up. Seen live on 2026-12-25: L4 and A100 both refused with HTTP 503.
func TestServerRetriesWhileColabIsFullAndChargesNothing(t *testing.T) {
	r, w := newServer(t, 5)
	w.retry = 200 * time.Millisecond
	t.Setenv("FAKE_COLAB_FULL", "L4 A100")
	w.Start()
	s := waitState(t, w, func(s serverState) bool { return len(callsTo(t, r.log, "new")) >= 4 && s.State == "waiting" })
	if s.Used != 0 || !strings.HasPrefix(s.Note, "Colab grants no L4 or A100 now: no free machine. Trying again every") {
		t.Errorf("used %f, note %q", s.Used, s.Note)
	}
	if strings.Contains(s.Note, "already holds a GPU") {
		t.Errorf("also named a held GPU in %q", s.Note)
	}
	// Seen live on 2026-12-25: the waiting server still showed the A100's rate.
	if s.GPU != "" || s.Rate != 0 {
		t.Errorf("waiting server shows %q at %v", s.GPU, s.Rate)
	}
	t.Setenv("FAKE_COLAB_FULL", "")
	waitState(t, w, in("ready"))
}

// Seen live on 2026-12-25: the API said the model was loading while a GPU was
// only being requested. It shows no rate and no loading until Colab grants one.
func TestServerSaysRequestingUntilColabGrantsAGPU(t *testing.T) {
	r, w := newServer(t, 5)
	grant, loaded := filepath.Join(r.dir, "grant"), filepath.Join(r.dir, "loaded")
	t.Setenv("FAKE_COLAB_GRANT", grant)
	t.Setenv("FAKE_COLAB_LOADED", loaded)
	w.Start()
	s := waitState(t, w, func(serverState) bool { return len(callsTo(t, r.log, "new")) == 1 })
	if s.State != "requesting" || s.GPU != "" || s.Rate != 0 {
		t.Errorf("while requesting: %s, %q at %v", s.State, s.GPU, s.Rate)
	}
	api := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "http://127.0.0.1:8474/v1/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w.API("127.0.0.1:8474").ServeHTTP(api, req)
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

// Intent: the API tells a 412 refusal (this account already holds a GPU) apart
// from a 503 refusal (no free machine), while waiting and when stopped.
func TestServerNoteNamesWhyColabRefused(t *testing.T) {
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
				r, w := newServer(t, 5)
				w.retry = 50 * time.Millisecond
				c.refuse(t, r)
				w.Start()
				s := waitState(t, w, func(s serverState) bool {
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
				r, w := newServer(t, 5)
				c.refuse(t, r)
				w.Once = true
				w.Start()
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
