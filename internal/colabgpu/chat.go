package colabgpu

import (
	"bufio"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// rates are compute units an hour, measured in 2026-12 unless noted.
var rates = map[string]float64{
	"T4":   2.17, // the high-memory machine
	"L4":   2.73,
	"A100": 9.59,
	// Not measured here: the highest rate others report, so the cap ends a G4 early.
	"G4": 10.05,
}

// DefaultStartup bounds renting a runtime, downloading the model and loading it,
// which took about 4.5 minutes when proven.
const DefaultStartup = 20 * time.Minute

// answerSilence is how long an answer may produce nothing before it counts as
// hung. It does not limit how long a flowing answer may take.
const answerSilence = "180"

// hangupGrace is how long the end of input waits for a signal behind it.
const hangupGrace = 200 * time.Millisecond

// capacity matches the colab CLI's words for a runtime Colab will not grant now:
// no free machine of that GPU type, or the account has all it may hold.
var reCapacity = regexp.MustCompile(`Backend returned HTTP 50[234] while allocating|Allocation refused \(precondition failed\)`)

var errTooLong = errors.New("the conversation no longer fits the model's window")

// errLink is a question lost on the way to or from a runtime that is kept.
var errLink = errors.New("the link to the runtime failed")

// Chat is one question-and-answer session with the settings' model. The
// setup cell picks the build and window that suit the GPU.
type Chat struct {
	GPU     string // "" takes L4, or whichever of L4 and A100 is already warm; T4 only when named
	Reuse   bool
	Stop    bool          // release the runtime as soon as the chat ends
	Startup time.Duration // limit up to the first prompt; DefaultStartup when 0
	In      io.Reader     // one question a line

	// For a caller that is not a terminal, such as the web page.
	Questions <-chan string     // read instead of In; a question may hold newlines
	TakeA100  bool              // take an A100 without asking when L4 is full
	NoPrompt  bool              // nobody can be asked: without TakeA100 a full L4 ends the chat
	OnRent    func(gpu string)  // about to rent gpu, which starts costing; "" when none was had
	OnGrant   func()            // the runtime is had; loading the model comes next
	OnReady   func()            // the model is loaded
	Calls     <-chan *Call      // API requests, answered between questions
	OnCall    func()            // an API request is being answered
	OnTurn    func(note string) // a question is done; note says why it has no answer
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Chat rents a runtime, loads the model and answers questions until In ends, a
// line says /exit, or t.Idle passes after an answer with no new question. It
// holds its runtime's lock from renting to the end, so the idle reaper acts only
// once this process is gone.
func (t *Tool) Chat(ctx context.Context, chat Chat) (err error) {
	owner, err := OwnerSlug(t.Owner)
	if err != nil {
		return err
	}
	if t.Model == nil {
		return errNoModel
	}
	work, err := os.MkdirTemp("", "fm-colab-gpu-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	for _, name := range []string{"chat.ipynb", "chat_ask.ipynb", "chat_api.ipynb", "chat_answer.jq"} {
		raw, err := notebooks.ReadFile("notebooks/" + name)
		if err != nil {
			return err
		}
		if name == "chat.ipynb" {
			if raw, err = setupNotebook(raw, t.Model); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(work, name), raw, 0o600); err != nil {
			return err
		}
	}
	lines := chat.Questions
	if lines == nil {
		lines = t.readLines(ctx, chat.In)
	}

	startup := chat.Startup
	if startup <= 0 {
		startup = DefaultStartup
	}
	started := time.Now()
	lane, s, reused, unlock, err := t.acquireChat(ctx, owner, chat, startup)
	if err != nil && chat.GPU != "A100" && !chat.TakeA100 && ctx.Err() == nil && NoGPU(err) {
		reason := refusal(err)
		if chat.NoPrompt {
			return fmt.Errorf("Colab refused an L4: %s; pass --a100 to take an A100 (9.59 units an hour), or try again later", reason)
		}
		if err := t.confirmA100(ctx, lines, reason); err != nil {
			return err
		}
		chat.GPU = "A100"
		started = time.Now()
		lane, s, reused, unlock, err = t.acquireChat(ctx, owner, chat, startup)
	}
	if err != nil {
		return err
	}
	defer unlock() // after the release below
	t = lane
	before, _ := t.usage(ctx)
	// A warm runtime may be another GPU than the one announced before renting.
	if reused && chat.OnRent != nil {
		chat.OnRent(s.GPU)
	}
	if chat.OnGrant != nil {
		chat.OnGrant()
	}
	var rate float64
	idled := false
	defer func() {
		// The stamp is not touched here: the idle window counts from the last
		// answer, not from the end of the command.
		keep := err == nil && !chat.Stop && !idled
		if keep {
			t.logf("%s left warm; it stops %s after the last answer ('chat --reuse' uses it, 'sweep' stops it now)", s.Name, t.Idle)
		}
		err = t.release(s, keep, err, before, rate, started)
	}()
	// Also for a reused runtime: its first timer is gone if this machine restarted.
	if err := t.startReaper(s.Name); err != nil {
		return fmt.Errorf("start idle timer: %w", err)
	}
	rate = t.hourly(ctx, s.GPU, s.GPU == "T4")

	setup, cancel := context.WithTimeout(ctx, startup)
	defer cancel()
	t.logf("downloading and loading the model; a new runtime takes a few minutes")
	load := func() (string, error) {
		return t.colab(setup, true, "exec", "-s", s.Name, "-f", filepath.Join(work, "chat.ipynb"), "--timeout", "0")
	}
	out, err := load()
	// The link can drop while the runtime stays up, and the notebook picks up a
	// model server that is already there.
	if errors.Is(err, errConnectionLost) && setup.Err() == nil {
		t.logf("lost the connection while loading; trying once more")
		out, err = load()
	}
	switch {
	case strings.Contains(out, "FMQ-NOT-ON-GPU"):
		return errors.New("the model is not running on the GPU")
	case err != nil:
		return errors.Join(fmt.Errorf("loading the model: %w", err), setup.Err())
	case !strings.Contains(out, "FMQ-READY"):
		return errors.New("loading the model ended without confirming it is on the GPU")
	}
	if _, err := t.colab(setup, false, "upload", "-s", s.Name, filepath.Join(work, "chat_answer.jq"), "/content/answer.jq"); err != nil {
		return err
	}
	if err := t.touch(s.Name); err != nil {
		return err
	}
	if chat.OnReady != nil {
		chat.OnReady()
	}
	t.logf("ready. One question a line; /exit or Ctrl-D ends. The runtime closes after %s without a question.", t.Idle)

	var history []message
	answered := time.Now().Round(0) // wall clock, so time asleep counts
	for {
		fmt.Fprint(t.Log, "> ")
		question, call, ok, idle := t.await(ctx, lines, chat.Calls, answered)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case idle:
			idled = true
			t.logf("no question for %s; closing", t.Idle)
			return nil
		case call != nil:
			if err := t.touch(s.Name); err != nil {
				call.done <- err
				return err
			}
			if chat.OnCall != nil {
				chat.OnCall()
			}
			err := t.relay(ctx, s.Name, work, call)
			call.done <- err
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case err != nil:
				// The link to a healthy runtime can fail, and loading again costs
				// minutes of paid time. The idle window is left as it was, so a
				// runtime that stays unreachable is still released.
				t.logf("a request failed: %v", err)
			default:
				if err := t.touch(s.Name); err != nil {
					return err
				}
				answered = time.Now().Round(0)
			}
			if chat.OnTurn != nil {
				chat.OnTurn("")
			}
			continue
		case !ok:
			// A closing terminal can end input just before its SIGHUP arrives,
			// and that must stop the runtime, not leave it warm.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(hangupGrace):
				return nil
			}
		case question == "/exit":
			return nil
		case question == "":
			continue
		}
		if err := t.touch(s.Name); err != nil {
			return err
		}
		history = append(history, message{"user", question})
		note := ""
		for {
			// Only the terminal chat keeps the model when the link fails.
			answer, err := t.ask(ctx, s.Name, work, history, chat.Questions == nil)
			if errors.Is(err, errTooLong) {
				if len(history) > 1 {
					t.logf("the conversation is full; forgetting the oldest exchange")
					history = history[2:]
					continue
				}
				note = "that question is too long for the model; ask a shorter one"
				t.logf("%s", note)
				history = nil
			} else if errors.Is(err, errLink) {
				// The link to a healthy runtime can fail, and loading again costs
				// minutes of paid time. The idle window restarts below, or a late
				// failure would close the runtime before the person could ask again.
				t.logf("%v", err)
				if answer == "" {
					t.logf("your question has no answer; the model is kept, ask again")
					history = history[:len(history)-1]
				} else {
					t.logf("that answer may be incomplete; the model is kept")
					history = append(history, message{"assistant", answer})
				}
			} else if err != nil {
				return err
			} else {
				history = append(history, message{"assistant", answer})
			}
			break
		}
		if err := t.touch(s.Name); err != nil {
			return err
		}
		answered = time.Now().Round(0)
		if chat.OnTurn != nil {
			chat.OnTurn(note)
		}
	}
}

// readLines sends in's lines, trimmed, until it ends.
func (t *Tool) readLines(ctx context.Context, in io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			select {
			case lines <- strings.TrimSpace(sc.Text()):
			case <-ctx.Done():
				return
			}
		}
		if err := sc.Err(); err != nil {
			t.logf("could not read the question: %v", err)
		}
	}()
	return lines
}

// acquireChat rents the runtime, taking an A100 for a caller that asked for that
// when Colab refuses an L4.
func (t *Tool) acquireChat(ctx context.Context, owner string, chat Chat, startup time.Duration) (*Tool, Session, bool, func(), error) {
	try := func(gpu string) (*Tool, Session, bool, func(), error) {
		ctx, cancel := context.WithTimeout(ctx, startup)
		defer cancel()
		t.logf("%s costs %.2f compute units an hour", cmp.Or(gpu, "L4"), rates[cmp.Or(gpu, "L4")])
		if chat.OnRent != nil {
			chat.OnRent(cmp.Or(gpu, "L4"))
		}
		// A model's tables can stay in ordinary memory, which a plain T4 machine
		// has too little of: one loaded on it and then never answered.
		lane, s, reused, unlock, err := t.take(ctx, owner, Job{GPU: gpu, Reuse: chat.Reuse, HighMem: gpu == "T4"})
		if err != nil && chat.OnRent != nil {
			chat.OnRent("")
		}
		return lane, s, reused, unlock, err
	}
	lane, s, reused, unlock, err := try(chat.GPU)
	if err == nil || chat.GPU == "A100" || !chat.TakeA100 || ctx.Err() != nil || !NoGPU(err) {
		return lane, s, reused, unlock, err
	}
	t.logf("Colab refused an L4: %s; taking an A100", refusal(err))
	return try("A100")
}

// confirmA100 asks for the dearer GPU; nil means yes. reason is why Colab
// refused the L4.
func (t *Tool) confirmA100(ctx context.Context, lines <-chan string, reason string) error {
	fmt.Fprintf(t.Log, "Colab refused an L4 (%.2f units an hour): %s. Use an A100 at %.2f units an hour instead? [y/N] ", rates["L4"], reason, rates["A100"])
	select {
	case answer := <-lines:
		if a := strings.ToLower(answer); a == "y" || a == "yes" {
			return nil
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	return fmt.Errorf("Colab refused an L4: %s; the A100 was not chosen, so try again later", reason)
}

// await returns the next line, or idle once t.Idle has passed since from.
func (t *Tool) await(ctx context.Context, lines <-chan string, calls <-chan *Call, from time.Time) (line string, call *Call, ok, idle bool) {
	tick := time.NewTicker(min(max(t.Idle/20, 10*time.Millisecond), time.Second))
	defer tick.Stop()
	for {
		select {
		case line, ok = <-lines:
			return line, nil, ok, false
		case call = <-calls:
			return "", call, true, false
		case <-ctx.Done():
			return "", nil, false, false
		case <-tick.C:
			if time.Now().Round(0).Sub(from) >= t.Idle {
				return "", nil, false, true
			}
		}
	}
}

// ask sends the conversation to the model and prints the answer as it arrives.
// With retry, a failed link is tried again, then reported as errLink with
// whatever of the answer arrived.
func (t *Tool) ask(ctx context.Context, name, work string, history []message, retry bool) (string, error) {
	body, err := json.Marshal(map[string]any{
		"messages":             history,
		"stream":               true,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	})
	if err != nil {
		return "", err
	}
	file := filepath.Join(work, "ask.json")
	if err := os.WriteFile(file, body, 0o600); err != nil {
		return "", err
	}
	if retry {
		err = t.uploadAsk(ctx, name, file)
	} else {
		_, err = t.colab(ctx, false, "upload", "-s", name, file, "/content/ask.json")
	}
	if err != nil {
		if retry && ctx.Err() == nil {
			err = fmt.Errorf("%w: %w", errLink, err)
		}
		return "", err
	}
	reply := &replyWriter{out: t.Out()}
	var raw string
	for try := 1; ; try++ {
		reply.line = reply.line[:0]
		raw, err = t.colabTo(ctx, reply, "exec", "-s", name, "-f", filepath.Join(work, "chat_ask.ipynb"), "--timeout", answerSilence)
		// Asking again is safe only while none of the answer has been printed.
		if !retry || ctx.Err() != nil || try == askTries || reply.text.Len() > 0 || !linkDropped(err, raw) {
			break
		}
		t.logf("the link to the runtime dropped before an answer; asking again")
	}
	if reply.text.Len() > 0 {
		fmt.Fprintln(t.Out())
	}
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case retry && linkDropped(err, raw):
		return reply.text.String(), fmt.Errorf("%w: %w", errLink, err)
	case err != nil:
		return "", fmt.Errorf("%w: %s", err, tail(raw))
	case strings.Contains(reply.failure, "exceed_context_size"):
		return "", errTooLong
	case reply.failure != "":
		return "", fmt.Errorf("the model server refused the question: %s", reply.failure)
	case reply.finish == "":
		return "", fmt.Errorf("the answer stopped before it was complete: %s", tail(raw))
	case reply.finish == "length":
		t.logf("the answer was cut short: the model's window is full")
	}
	return reply.text.String(), nil
}

// replyWriter turns the "@fm KIND BASE64" lines in the colab CLI's output into
// the answer, and ignores everything else the CLI prints.
type replyWriter struct {
	out             io.Writer
	line            []byte
	text            strings.Builder
	finish, failure string
}

func (r *replyWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		if b != '\n' {
			r.line = append(r.line, b)
			continue
		}
		fields := strings.Fields(string(r.line))
		r.line = r.line[:0]
		if len(fields) != 3 || fields[0] != "@fm" {
			continue
		}
		value, err := base64.StdEncoding.DecodeString(fields[2])
		if err != nil {
			continue
		}
		switch fields[1] {
		case "text":
			r.text.Write(value)
			// A closed terminal must not abort the run before the runtime is released.
			_, _ = r.out.Write(value)
		case "end":
			r.finish = string(value)
		case "error":
			r.failure = string(value)
		}
	}
	return len(p), nil
}
