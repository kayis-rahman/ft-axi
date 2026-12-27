package colabgpu

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The intent behind these, from the owner on 2026-12-26: "Free the account while
// a job waits for a GPU. Gets: other jobs can use it." A waiting chat therefore
// holds no runtime and no lock.

// holding returns the runtime locks and stamps left in the state folders.
func holding(t *testing.T, tool *Tool) []string {
	t.Helper()
	var held []string
	for _, pattern := range []string{"fmgpu-*", "account2/fmgpu-*"} {
		found, err := filepath.Glob(filepath.Join(tool.StateDir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, found...)
	}
	return held
}

// atQuestion runs do when the chat asks about the A100, before any answer is read.
type atQuestion struct {
	io.Writer
	do func()
}

func (a atQuestion) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "[y/N]") {
		a.do()
	}
	return a.Writer.Write(p)
}

func TestChatHoldsNothingWhileItAsksAboutAnA100(t *testing.T) {
	for _, c := range []struct {
		name     string
		second   bool   // account 2 is signed in
		taken    bool   // another job takes account 1 during the question
		accounts string // where runtimes were asked for, in order
		gpus     string
	}{
		{"nobody else comes", false, false, "1,1", "L4,A100"},
		{"another job takes the only account", false, true, "1,1", "L4,A100"},
		{"another job takes account 1 of two", true, true, "1,2,1,2", "L4,L4,A100,A100"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newChatRun(t)
			t.Setenv("FAKE_COLAB_FULL", "L4")
			t.Setenv("FAKE_COLAB_LIMIT", "1")
			if c.second {
				r.tool.SignIn2 = filepath.Join(t.TempDir(), "application_default_credentials.json")
				if err := os.WriteFile(r.tool.SignIn2, []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			asked := false
			r.tool.Log = atQuestion{r.tool.Log, func() {
				asked = true
				if held := holding(t, r.tool); len(held) != 0 || r.up(t) != "" {
					t.Errorf("the chat holds %q while it waits for an answer", held)
				}
				if c.taken {
					full(t, r.sessions)
				}
			}}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			err := r.tool.Chat(ctx, Chat{In: strings.NewReader("y\n"), Stop: true})

			if !asked {
				t.Fatalf("never asked about an A100: %v", err)
			}
			if got := strings.Join(rented(t, r.tool, r.log), ","); got != c.accounts {
				t.Errorf("runtimes asked for on accounts %q, want %q", got, c.accounts)
			}
			var gpus []string
			raw, _ := os.ReadFile(r.log)
			for _, line := range strings.Split(string(raw), "\n") {
				if _, gpu, ok := strings.Cut(line, " --gpu "); ok {
					gpus = append(gpus, gpu)
				}
			}
			if got := strings.Join(gpus, ","); got != c.gpus {
				t.Errorf("asked for %q, want %q", got, c.gpus)
			}
			switch lost := c.taken && !c.second; {
			case lost && (err == nil || !NoGPU(err)):
				t.Errorf("want Colab's refusal, got %v", err)
			case !lost && err != nil:
				t.Error(err)
			}
		})
	}
}

// The page and the localhost API share this wait.
func TestPageHoldsNothingBetweenRetries(t *testing.T) {
	r, w := newPage(t, 5)
	w.retry = time.Hour
	t.Setenv("FAKE_COLAB_FULL", "L4 A100")
	send(w, "POST", "/start", "")
	waitState(t, w, func(s webState) bool { return s.State == "waiting" && len(callsTo(t, r.log, "new")) == 2 })
	if held := holding(t, r.tool); len(held) != 0 {
		t.Errorf("held between retries: %q", held)
	}
}
