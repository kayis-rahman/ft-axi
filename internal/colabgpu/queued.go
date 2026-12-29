package colabgpu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// LineWait is how long a queued test run waits in the heavy-run line before it
// is sent to Colab. The line says nothing about how long a wait will be, so the
// wait so far is what decides.
const LineWait = 30 * time.Minute

// claimPoll is how often a run waiting for Colab looks whether the line has
// started it meanwhile.
const claimPoll = 100 * time.Millisecond

// errLineHasIt cancels an ask to Colab for a run the line has started or
// dropped, which the run record must not read as an interrupted run.
var errLineHasIt = errors.New("the heavy-run line has the run")

// LineRun is a turn in the heavy-run line.
type LineRun struct {
	Program    string // the line's command
	Processors string
	MemoryMiB  string
	After      time.Duration // the wait before Colab is asked
	// Admitted is the command line the line starts, up to its --claim flag; it
	// calls Admitted with what follows.
	Admitted []string
}

// TestQueued runs job's command in the heavy-run line, and on Colab instead
// when the line has not started it after line.After.
//
// The command must never run in both places, and the line may start it at any
// moment. So each side takes a claim file before running it, which only one can
// create. The run keeps its place in the line until Colab has a runtime for it,
// so a Colab that refuses costs nothing but the wait.
func (t *Tool) TestQueued(ctx context.Context, job TestJob, line LineRun, colab func() (*settings.ColabTest, Checkout, error)) error {
	work, err := os.MkdirTemp("", "ft-axi-test-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	claim := filepath.Join(work, "claim")
	// The line's program writes here while this one does.
	if _, file := t.Log.(*os.File); !file {
		t.Log = &lockedWriter{w: t.Log}
	}

	args := []string{"run", "--processors", line.Processors, "--memory-mib", line.MemoryMiB, "--"}
	args = append(args, line.Admitted...)
	args = append(append(args, "--claim", claim, "--"), job.Command...)
	cmd := exec.Command(line.Program, args...)
	// The line speaks on its error output. The command does not: Admitted gives it
	// this process's output for both.
	notices := &lineNotices{w: t.Log}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, t.Log, notices
	cmd.WaitDelay = 10 * time.Second
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the heavy-run line: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait() // the exit status is read from cmd.ProcessState
		notices.flush()
		close(done)
	}()
	ended := func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	// The line's program is this process's own child, so this reaches no other
	// run; it takes its whole group with it, out of the line or off this Mac.
	leave := func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		<-done
	}
	inLine := func() error {
		select {
		case <-ctx.Done():
			leave()
			return fmt.Errorf("stopped: %w", ctx.Err())
		case <-done:
		}
		code := cmd.ProcessState.ExitCode()
		if !exists(claim) {
			return &axi.Error{Code: 1, Message: fmt.Sprintf("the heavy-run line never started the command (exit status %d); what it said is above", code)}
		}
		var d toon.Doc
		d.Field("ran", "line")
		d.Field("exit", code)
		d.Field("seconds", int(time.Since(started).Seconds()))
		if _, err := io.WriteString(t.Out(), d.String()); err != nil {
			return err
		}
		if code != 0 {
			return &axi.Error{Code: 1, Message: fmt.Sprintf("the tests failed in the heavy-run line with exit status %d", code)}
		}
		return nil
	}

	select {
	case <-ctx.Done():
		return inLine()
	case <-done:
		return inLine()
	case <-time.After(line.After):
	}
	if exists(claim) {
		return inLine()
	}
	stay := func(why error) error {
		t.logf("not switching to Colab: %v; the run stays in the heavy-run line", why)
		return inLine()
	}
	cfg, checkout, err := colab()
	if err != nil {
		t.RecordRefusal("", "no usable colab_test settings or git working copy")
		return stay(err)
	}
	job.Checkout = checkout

	t.logf("still waiting in the line after %s; asking Colab, and keeping the place in line until it has a runtime", short(line.After))
	colabCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		tick := time.NewTicker(claimPoll)
		defer tick.Stop()
		for !exists(claim) {
			select {
			case <-stop:
				return
			case <-done: // cancelled or failed in line, so nobody wants it on Colab
			case <-tick.C:
				continue
			}
			break
		}
		cancel(errLineHasIt)
	}()
	unwatch := sync.OnceFunc(func() { close(stop); <-watched })
	defer unwatch()
	switched := false
	job.Commit = func() bool {
		unwatch() // leaving the line below must not read as the line giving up
		if ended() || !take(claim) {
			return false
		}
		switched = true
		notices.leaving.Store(true)
		leave()
		t.logf("Colab has a runtime, so the run left the heavy-run line for Colab")
		return true
	}
	job.LineWait = time.Since(started)
	err = t.Test(colabCtx, cfg, job)
	switch {
	case switched:
		return err
	case ctx.Err() != nil, ended():
		return inLine()
	case exists(claim):
		// Cancelling the ask is how Colab is left, so only another fault is news.
		if err != nil && colabCtx.Err() == nil {
			t.logf("leaving Colab: %v", err)
		}
		t.logf("the heavy-run line started the run; not using Colab")
		return inLine()
	}
	return stay(err)
}

// Admitted is what the line starts: it takes the claim and becomes the command,
// or does nothing when Colab has the run already.
func Admitted(claim string, command []string) error {
	if !take(claim) {
		fmt.Fprintln(os.Stderr, "ft-axi: not running here: this run was sent to Colab")
		return nil
	}
	// One word is a shell line, as it is on Colab.
	if len(command) == 1 {
		command = []string{"/bin/sh", "-c", command[0]}
	}
	path, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	// The error output carries the line's own notices, which TestQueued filters.
	if err := dupTo(1, 2); err != nil {
		return fmt.Errorf("give the command its error output: %w", err)
	}
	return syscall.Exec(path, command, os.Environ())
}

// take creates the claim file, and says whether this call was the one to.
func take(claim string) bool {
	f, err := os.OpenFile(claim, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if !errors.Is(err, os.ErrExist) {
			fmt.Fprintf(os.Stderr, "ft-axi: %v\n", err)
		}
		return false
	}
	return f.Close() == nil
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
