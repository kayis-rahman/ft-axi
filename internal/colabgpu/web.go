package colabgpu

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

//go:embed web.html
var webPage []byte

// minRun is the least paid time worth renting for: loading alone takes about 4.5
// minutes.
const minRun = 6 * time.Minute

// stopMargin is kept back from the budget for releasing the runtime.
const stopMargin = 30 * time.Second

// retryEvery is the standing interval for work waiting on a Colab GPU.
const retryEvery = time.Minute

var errBudget = errors.New("the spending limit is reached")

// Web serves the chat as one private page. The page relays to the runtime through
// the colab CLI, so the runtime itself stays unreachable, as Colab's terms require.
type Web struct {
	Host     string      // the only Host header answered
	User     string      // the only Tailscale login answered
	MaxUnits float64     // compute units this server may spend over all its runtimes
	Once     bool        // ask each GPU once rather than retrying while Colab is full
	OnUp     func()      // the model is loaded
	OnDown   func(error) // a run is over; nil unless it failed
	DayFile  string      // when set, MaxUnits is a limit per calendar day, counted here across restarts

	tool   *Tool
	ctx    context.Context
	wg     sync.WaitGroup
	minRun time.Duration
	retry  time.Duration

	mu        sync.Mutex
	state     string // "stopped", "waiting", "requesting", "starting", "ready" or "answering"
	note      string
	messages  []message
	questions chan string
	calls     chan *Call
	ended     chan struct{} // closed when the run that takes calls is over
	stop      context.CancelFunc
	gpu       string
	spent     float64 // of runtimes already released
	rate      float64
	rentedAt  time.Time
	activeAt  time.Time // the idle window counts from here
	budget    *time.Timer
}

// NewWeb returns a server whose runtimes live no longer than ctx.
func NewWeb(ctx context.Context, t *Tool, host, user string, maxUnits float64) *Web {
	return &Web{Host: host, User: user, MaxUnits: maxUnits, tool: t, ctx: ctx, state: "stopped", minRun: minRun, retry: retryEvery}
}

// Wait returns once no runtime of this server is left being released.
func (w *Web) Wait() { w.wg.Wait() }

// Start rents a runtime and loads the model, unless one is already up or too
// little of the budget is left.
func (w *Web) Start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state != "stopped" || w.ctx.Err() != nil {
		return
	}
	w.today()
	if !w.affords(rates["L4"]) {
		w.note = fmt.Sprintf("Not started: %.2f of the %.2f compute unit limit is used.", w.spent, w.MaxUnits)
		if w.DayFile != "" {
			w.note += " The count starts again tomorrow."
		}
		return
	}
	ctx, cancel := context.WithCancelCause(w.ctx)
	w.questions = make(chan string, 1)
	w.calls, w.ended = make(chan *Call), make(chan struct{})
	w.stop = func() { cancel(context.Canceled) }
	w.state, w.note, w.gpu = "requesting", "", ""
	if len(w.messages) > 0 {
		w.messages = append(w.messages, message{"note", "New conversation. The model does not remember what is above."})
	}
	w.wg.Add(1)
	go w.run(ctx, cancel, w.questions, w.calls, w.ended)
}

func (w *Web) affords(rate float64) bool {
	return (w.MaxUnits-w.spent)/rate*float64(time.Hour) >= float64(w.minRun)
}

// run is one runtime's whole life.
func (w *Web) run(ctx context.Context, cancel context.CancelCauseFunc, questions <-chan string, calls <-chan *Call, ended chan<- struct{}) {
	defer w.wg.Done()
	defer close(ended)
	defer cancel(nil)
	tool := *w.tool
	tool.Stdout = answerWriter{w}
	chat := Chat{
		Questions: questions,
		Calls:     calls,
		Reuse:     true, // a restarted server takes over the model it left loaded
		OnCall: func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.state, w.note = "answering", ""
		},
		TakeA100: true,
		Stop:     true,
		OnRent:   func(gpu string) { w.rented(gpu, cancel) },
		OnGrant: func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.state = "starting"
		},
		OnReady: func() {
			w.mu.Lock()
			w.state, w.activeAt = "ready", time.Now()
			w.mu.Unlock()
			if w.OnUp != nil {
				w.OnUp()
			}
		},
		OnTurn: func(note string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.state, w.note, w.activeAt = "ready", note, time.Now()
			// The terminal's closing newline has no place in the page's bubble.
			if n := len(w.messages); n > 0 {
				w.messages[n-1].Content = strings.TrimRight(w.messages[n-1].Content, "\n")
			}
		},
	}
	var err error
	for {
		if err = tool.Chat(ctx, chat); err == nil || ctx.Err() != nil || w.Once || !NoGPU(err) {
			break
		}
		w.mu.Lock()
		w.state, w.gpu = "waiting", ""
		w.note = fmt.Sprintf("Colab grants no L4 or A100 now: %s. Trying again every %s; nothing is being spent.", refusal(err), short(w.retry))
		w.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(w.retry):
			continue
		}
		break
	}

	if w.OnDown != nil {
		// Deferred first, so it runs after the state below is settled and unlocked.
		failed := err
		if errors.Is(context.Cause(ctx), errBudget) {
			failed = errBudget
		} else if ctx.Err() != nil {
			failed = nil
		}
		defer w.OnDown(failed)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	unanswered := w.state == "answering"
	w.charge()
	switch {
	case errors.Is(context.Cause(ctx), errBudget):
		w.note = "Stopped: the spending limit is reached."
	case ctx.Err() != nil:
		w.note = "Stopped."
	case err != nil && NoGPU(err):
		w.note = fmt.Sprintf("Colab grants no L4 or A100 now: %s.", refusal(err))
	case err != nil:
		w.note, _, _ = strings.Cut("Stopped on an error: "+redact(err.Error()), "\n")
	default:
		w.note = fmt.Sprintf("Stopped after %s without a question.", short(tool.Idle))
	}
	if unanswered {
		w.note += " Your last question was not answered."
	}
	if err != nil {
		tool.logf("chat ended: %v", err)
	}
	w.state = "stopped"
}

// rented starts the meter for gpu and ends the runtime before it can spend past
// the limit.
func (w *Web) rented(gpu string, cancel context.CancelCauseFunc) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if gpu == "" { // nothing was had, so nothing is charged
		w.rentedAt = time.Time{}
	}
	w.charge()
	if gpu == "" {
		return
	}
	w.state, w.note = "requesting", ""
	w.gpu, w.rate, w.rentedAt = gpu, rates[gpu], time.Now()
	if !w.affords(w.rate) {
		cancel(errBudget)
		return
	}
	left := time.Duration((w.MaxUnits - w.spent) / w.rate * float64(time.Hour))
	w.budget = time.AfterFunc(max(left-stopMargin, left/2), func() { cancel(errBudget) })
}

// charge adds the running meter to spent and stops it.
func (w *Web) charge() {
	if w.budget != nil {
		w.budget.Stop()
		w.budget = nil
	}
	used := w.running()
	w.rentedAt = time.Time{}
	w.today()
	w.spent += used
	if used == 0 || w.DayFile == "" {
		return
	}
	line := fmt.Sprintf("%s %f\n", time.Now().Format(time.DateOnly), w.spent)
	if err := os.WriteFile(w.DayFile, []byte(line), 0o600); err != nil {
		w.tool.logf("today's spend is counted in this server only: %v", err)
		w.DayFile = "" // or the older count in the file would replace this one
	}
}

// today takes over what has been spent today, by this server or one before it.
// The caller holds mu.
func (w *Web) today() {
	if w.DayFile == "" {
		return
	}
	var day string
	var units float64
	data, _ := os.ReadFile(w.DayFile)
	if n, _ := fmt.Sscan(string(data), &day, &units); n != 2 || day != time.Now().Format(time.DateOnly) {
		units = 0
	}
	w.spent = units
}

func (w *Web) running() float64 {
	if w.rentedAt.IsZero() {
		return 0
	}
	// Wall clock, so time asleep counts.
	return w.rate * time.Now().Round(0).Sub(w.rentedAt.Round(0)).Hours()
}

// answerWriter adds the streamed answer to the page's last message.
type answerWriter struct{ w *Web }

func (a answerWriter) Write(p []byte) (int, error) {
	a.w.mu.Lock()
	defer a.w.mu.Unlock()
	if n := len(a.w.messages); n > 0 {
		if a.w.messages[n-1].Role != "assistant" {
			a.w.messages = append(a.w.messages, message{Role: "assistant"})
			n++
		}
		a.w.messages[n-1].Content += string(p)
	}
	return len(p), nil
}

func short(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}

type webState struct {
	State    string    `json:"state"`
	Note     string    `json:"note"`
	GPU      string    `json:"gpu"`
	Rate     float64   `json:"rate"`
	Used     float64   `json:"used"`
	Max      float64   `json:"max"`
	IdleLeft int       `json:"idleLeft"` // seconds, while ready
	Messages []message `json:"messages"`
}

func (w *Web) snapshot() webState {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := webState{State: w.state, Note: w.note, Max: w.MaxUnits,
		Used: w.spent + w.running(), Messages: append([]message{}, w.messages...)}
	// The meter runs from the request, but a GPU Colab has not granted has no
	// rate to show.
	switch w.state {
	case "starting", "ready", "answering":
		s.GPU, s.Rate = w.gpu, w.rate
	}
	if w.state == "ready" {
		s.IdleLeft = max(0, int((w.tool.Idle - time.Since(w.activeAt)).Seconds()))
	}
	return s
}

func (w *Web) ask(question string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state != "ready" {
		return fmt.Errorf("not ready for a question: the chat is %s", w.state)
	}
	select {
	case w.questions <- question:
	default:
		return errors.New("the last question is still waiting")
	}
	w.messages = append(w.messages, message{"user", question})
	w.state, w.note = "answering", ""
	return nil
}

func (w *Web) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	// tailscale serve sets the login from the caller's own device and drops any
	// the caller sent. The Host check keeps another site's name, pointed at this
	// machine, from reaching the page.
	if r.Host != w.Host || r.Header.Get("Tailscale-User-Login") != w.User {
		http.Error(rw, "forbidden", http.StatusForbidden)
		return
	}
	rw.Header().Set("Cache-Control", "no-store")
	switch r.Method + " " + r.URL.Path {
	case "GET /":
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = rw.Write(webPage)
		return
	case "GET /state":
	case "POST /start", "POST /stop", "POST /ask":
		// Another site cannot send this header without a preflight, which is refused.
		if r.Header.Get("X-Fm-Chat") != "1" {
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/start":
			w.Start()
		case "/stop":
			w.mu.Lock()
			if w.state != "stopped" {
				w.stop()
			}
			w.mu.Unlock()
		case "/ask":
			raw, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, 64<<10))
			question := strings.TrimSpace(string(raw))
			if err != nil || question == "" || question == "/exit" {
				http.Error(rw, "send one question of up to 64 KB", http.StatusBadRequest)
				return
			}
			if err := w.ask(question); err != nil {
				http.Error(rw, err.Error(), http.StatusConflict)
				return
			}
		}
	default:
		http.NotFound(rw, r)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(w.snapshot())
}
