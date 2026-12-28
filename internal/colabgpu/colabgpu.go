// Package colabgpu runs one model job or chat on a rented Colab GPU through the official
// colab CLI and guarantees the runtime is released: at once on any failure or
// interruption, and otherwise after a short idle window by a detached reaper.
// The CLI keeps its own sign-in; this package never reads or prints it.
package colabgpu

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

//go:embed notebooks/*.ipynb notebooks/*.jq
var notebooks embed.FS

// Prefix marks the runtimes this tool owns; it never stops any other.
const Prefix = "fmgpu-"

// DefaultIdle is how long a finished job's runtime stays warm for the next one.
const DefaultIdle = 5 * time.Minute

const stopTimeout = 2 * time.Minute

// Tool drives the colab CLI. StateDir is per user, not per project, because the
// Colab accounts and their compute units are shared by every caller.
type Tool struct {
	Colab    string   // colab executable
	StateDir string   // per-runtime locks and last-used stamps, reaper log
	Self     string   // this executable, started again as the reaper
	SelfArgs []string // words before the arguments that Self takes
	Idle     time.Duration
	Owner    string // caller's id, normally a task key; jobs and sweep touch only its runtimes
	Log      io.Writer
	Stdout   io.Writer      // command results; os.Stdout when nil
	Account  string         // "1", "2", or "" for whichever is free
	SignIn2  string         // account 2's credential file; while absent there is only account 1
	Retry    time.Duration  // between asks while Colab grants no runtime; 1 minute when 0
	Model    *settings.Chat // the chat's model; jobs need none
	Ledger   string         // the test runtimes' rental times, shared by both accounts

	credentials string // set on account 2's lane
}

// Session is one runtime reported by "colab sessions".
type Session struct{ Name, GPU string }

// File is a local file copied to or from the runtime.
type File struct{ Local, Remote string }

// Job is one model run.
type Job struct {
	HighMem  bool   // ask for the machine with more ordinary memory
	Notebook string // embedded notebook name without extension
	GPU      string // accelerator
	Inputs   []File
	Output   File
	Reuse    bool // run on a warm runtime if one is up
	Stop     bool // release the runtime as soon as the job ends
	// Timeout bounds asking for a runtime and, once one is granted, the job. 0 is no limit.
	Timeout time.Duration
}

var (
	reToken   = regexp.MustCompile(`(?i)((?:token|authorization)["']?[=:]\s*(?:bearer\s+)?)[^&"'\s]+|hf_[A-Za-z0-9]{20,}`)
	reSession = regexp.MustCompile(`(?m)^\[([^\]]+)\][^|\n]*\|\s*Hardware:\s*(\w+)`)
	reBalance = regexp.MustCompile(`balance:\s*([0-9.]+)`)
	reRate    = regexp.MustCompile(`rate:\s*([0-9.]+)`)
)

func redact(s string) string { return reToken.ReplaceAllString(s, "${1}[redacted]") }

// scrubbed redacts the proxy token the CLI sometimes echoes in errors.
type scrubbed struct{ w io.Writer }

func (s scrubbed) Write(p []byte) (int, error) {
	if _, err := io.WriteString(s.w, redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (t *Tool) logf(format string, args ...any) {
	fmt.Fprintf(t.Log, "fm-colab-gpu: "+format+"\n", args...)
}

// lostMarker is what the colab CLI prints when its link to the runtime drops. It
// then keeps waiting for output that can no longer arrive, and "exec --timeout 0"
// (needed for silent model downloads) removes its own limit on that wait.
const lostMarker = "Connection was lost."

// errConnectionLost ends a streamed command whose output reported lostMarker.
var errConnectionLost = errors.New(`connection to the runtime was lost (colab reported "RuntimeError: Connection was lost.")`)

// lostWatcher calls onLost once lostMarker has gone by, even when a write splits it.
type lostWatcher struct {
	w      io.Writer
	tail   string
	onLost func()
}

func (l *lostWatcher) Write(p []byte) (int, error) {
	seen := l.tail + string(p)
	if strings.Contains(seen, lostMarker) {
		l.onLost()
	}
	l.tail = seen[max(0, len(seen)-len(lostMarker)+1):]
	return l.w.Write(p)
}

// colab runs one CLI command and returns its output; with stream it is also
// copied to the log as it arrives.
func (t *Tool) colab(ctx context.Context, stream bool, args ...string) (string, error) {
	if stream {
		return t.colabTo(ctx, scrubbed{t.Log}, args...)
	}
	return t.colabTo(ctx, nil, args...)
}

// colabTo is colab with the output also copied to live, when live is not nil. A
// copied command is killed, with anything it started, as soon as it reports a
// lost connection.
func (t *Tool) colabTo(ctx context.Context, live io.Writer, args ...string) (string, error) {
	stream := live != nil
	var out strings.Builder
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	argv, env := t.cli(args)
	cmd := exec.CommandContext(ctx, t.Colab, argv...)
	cmd.Env = env
	var w io.Writer = &out
	if stream {
		w = &lostWatcher{w: io.MultiWriter(&out, live), onLost: func() { cancel(errConnectionLost) }}
	}
	cmd.Stdout, cmd.Stderr = w, w
	// The CLI starts helper processes that hold its output open; killing only the
	// CLI would leave Wait blocked on them.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		if errors.Is(context.Cause(ctx), errConnectionLost) {
			return out.String(), fmt.Errorf("colab %s: %w", args[0], errConnectionLost)
		}
		if stream { // already on screen
			return out.String(), fmt.Errorf("colab %s: %w", args[0], err)
		}
		return out.String(), fmt.Errorf("colab %s: %w: %s", args[0], err, tail(out.String()))
	}
	return out.String(), nil
}

// tail is the redacted end of a command's output, for an error message.
func tail(out string) string {
	s := redact(strings.TrimSpace(out))
	if len(s) > 2000 {
		s = s[len(s)-2000:]
	}
	return s
}

// Sessions lists every runtime on the account, owned or not.
func (t *Tool) Sessions(ctx context.Context) ([]Session, error) {
	out, err := t.colab(ctx, false, "sessions")
	if err != nil {
		return nil, err
	}
	var list []Session
	for _, m := range reSession.FindAllStringSubmatch(out, -1) {
		list = append(list, Session{Name: m[1], GPU: strings.ToUpper(m[2])})
	}
	return list, nil
}

// usage returns the unit balance and hourly burn rate, -1 when unreadable.
func (t *Tool) usage(ctx context.Context) (balance, rate float64) {
	out, err := t.colab(ctx, false, "usage")
	if err != nil {
		t.logf("could not read compute units: %v", err)
		return -1, -1
	}
	num := func(re *regexp.Regexp) float64 {
		if m := re.FindStringSubmatch(out); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				return v
			}
		}
		return -1
	}
	return num(reBalance), num(reRate)
}

// lock takes this account's job lock, which older builds hold around a whole job,
// waiting up to wait for it.
func (t *Tool) lock(wait time.Duration) (func(), error) {
	if err := os.MkdirAll(t.StateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(t.StateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return func() { _ = f.Close() }, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, errBusy
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (t *Tool) stamp(name string) string { return filepath.Join(t.StateDir, name+".used") }

func (t *Tool) touch(name string) error { return os.WriteFile(t.stamp(name), nil, 0o600) }

// idleFor reports how long the runtime has been unused, in wall-clock time so
// time the Mac spent asleep counts. ok is false once the runtime was stopped.
func (t *Tool) idleFor(name string) (d time.Duration, ok bool) {
	info, err := os.Stat(t.stamp(name))
	if err != nil {
		return 0, !errors.Is(err, os.ErrNotExist)
	}
	return time.Now().Round(0).Sub(info.ModTime()), true
}

// stop releases one runtime. It runs even after the caller was interrupted.
func (t *Tool) stop(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		var out string
		out, err = t.colab(ctx, false, "stop", "-s", name)
		if err == nil || strings.Contains(out, "not found") {
			_ = os.Remove(t.stamp(name))
			_ = os.Remove(t.lockFile(name))
			t.logf("runtime %s is stopped", name)
			if strings.HasPrefix(name, TestPrefix) {
				return t.closeRentals(func(r rental) bool { return r.Name == name })
			}
			return nil
		}
		time.Sleep(time.Second)
	}
	again := "fm-colab-gpu sweep"
	if strings.HasPrefix(name, TestPrefix) {
		again = "ft-axi colab test stop"
	}
	return fmt.Errorf("could not stop %s - run '%s' until it is gone: %w", name, again, err)
}

// startReaper detaches the idle timer so it outlives this process, even if this
// process is killed.
func (t *Tool) startReaper(name string) error {
	logFile, err := os.OpenFile(filepath.Join(t.StateDir, "reaper.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	args := []string{"reap", "--session", name, "--idle", t.Idle.String()}
	if t.credentials != "" {
		args = append(args, "--account", t.Account)
	}
	cmd := exec.Command(t.Self, slices.Concat(t.SelfArgs, args)...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Reap stops the named runtime once no job holds its lock and it has been unused
// for t.Idle. A failed stop is retried until it succeeds.
func (t *Tool) Reap(name string) error {
	accounts, err := t.accounts()
	if err != nil {
		return err
	}
	t = accounts[0] // one account's timer; account 1's is started without --account
	poll := min(max(t.Idle/20, 50*time.Millisecond), 10*time.Second)
	for ; ; time.Sleep(poll) {
		idle, up := t.idleFor(name)
		if !up {
			return nil
		}
		if idle < t.Idle {
			continue
		}
		unlock, err := t.lockRuntime(name)
		if err != nil {
			continue // a job is running on it
		}
		// Re-read under the lock: a job may have just finished.
		if idle, up = t.idleFor(name); up && idle >= t.Idle {
			t.logf("%s %s idle for %s", time.Now().Format(time.RFC3339), name, t.Idle)
			if err := t.stop(name); err != nil {
				t.logf("%v", err)
			}
		}
		unlock()
	}
}

// Sweep lists each account's runtimes and stops the caller's own: those named for
// its owner. With all it stops every runtime this tool ever started, whoever the
// owner, for recovery after a crash or sleep; it needs no owner. A runtime with a
// job on it is stopped only with force.
func (t *Tool) Sweep(ctx context.Context, force, all bool) error {
	var owner string
	if !all {
		var err error
		if owner, err = OwnerSlug(t.Owner); err != nil {
			return err
		}
	}
	accounts, err := t.accounts()
	if err != nil {
		return err
	}
	var errs []error
	var rows [][]any
	for _, a := range accounts {
		if len(accounts) > 1 {
			t.logf("Colab account %s:", a.Account)
		}
		found, err := a.sweep(ctx, owner, force, all)
		for _, r := range found {
			rows = append(rows, append([]any{cmp.Or(a.Account, "1")}, r...))
		}
		errs = append(errs, err)
	}
	var d toon.Doc
	// A listing that failed is not an empty one.
	if len(rows) > 0 || errors.Join(errs...) == nil {
		d.Table("runtimes", "0 runtimes up", []string{"account", "name", "gpu", "result"}, rows)
		_, err := io.WriteString(t.Out(), d.String())
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// sweep is Sweep on one account. It returns each runtime's name, GPU and what
// became of it.
func (t *Tool) sweep(ctx context.Context, owner string, force, all bool) ([][]any, error) {
	list, err := t.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	var errs []error
	var rows [][]any
	say := func(s Session, result string) { rows = append(rows, []any{s.Name, s.GPU, result}) }
	for _, s := range list {
		test := strings.HasPrefix(s.Name, TestPrefix)
		if test && !all {
			t.logf("left alone (a shared test runtime, 'colab test stop' stops it): %s", s.Name)
			say(s, "left: a test runtime")
			continue
		}
		if !strings.HasPrefix(s.Name, Prefix) && !test {
			t.logf("left alone (not started by this tool): %s on %s", s.Name, s.GPU)
			say(s, "left: not started by this tool")
			continue
		}
		if !all && ownerOf(s.Name) != owner {
			t.logf("left alone (another owner's, 'sweep --all' stops it): %s on %s", s.Name, s.GPU)
			say(s, "left: another owner's")
			continue
		}
		unlock, err := t.lockRuntime(s.Name)
		switch {
		case err == nil:
		case force:
			unlock = func() {}
		default:
			errs = append(errs, fmt.Errorf("%s: %w (or pass --force to stop it anyway)", s.Name, err))
			say(s, "left: busy")
			continue
		}
		t.logf("leftover runtime %s on %s", s.Name, s.GPU)
		if err := t.stop(s.Name); err != nil {
			errs = append(errs, err)
			say(s, "stop failed")
		} else {
			say(s, "stopped")
		}
		unlock()
	}
	if len(list) == 0 {
		t.logf("no runtimes are up")
	}
	balance, rate := t.usage(ctx)
	t.logf("compute units: %.2f left, %.2f/hr in use", balance, rate)
	return rows, errors.Join(errs...)
}

// Run executes job and releases the runtime unless it is left warm on success.
func (t *Tool) Run(ctx context.Context, job Job) (err error) {
	owner, err := OwnerSlug(t.Owner)
	if err != nil {
		return err
	}
	for _, in := range job.Inputs {
		if info, serr := os.Stat(in.Local); serr != nil || info.IsDir() {
			return fmt.Errorf("input %s is not a readable file", in.Local)
		}
	}
	if err := os.MkdirAll(filepath.Dir(job.Output.Local), 0o755); err != nil {
		return err
	}
	raw, err := notebooks.ReadFile("notebooks/" + job.Notebook + ".ipynb")
	if err != nil {
		return err
	}
	// The CLI writes the executed notebook next to this copy.
	work, err := os.MkdirTemp("", "fm-colab-gpu-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	notebook := filepath.Join(work, job.Notebook+".ipynb")
	if err := os.WriteFile(notebook, raw, 0o600); err != nil {
		return err
	}
	t, s, reused, unlock, started, err := t.waitForRuntime(ctx, owner, job, job.Timeout)
	if err != nil {
		return err
	}
	defer unlock() // after the release below
	// The wait for a GPU costs nothing, so the job's time starts here.
	if job.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, job.Timeout)
		defer cancel()
	}

	before, _ := t.usage(ctx)
	var rate float64
	defer func() {
		keep := err == nil && !job.Stop
		if keep {
			if terr := t.touch(s.Name); terr != nil {
				keep, err = false, terr
			}
		}
		if keep {
			t.logf("%s left warm; it stops after %s idle ('fm-colab-gpu sweep' stops it now)", s.Name, t.Idle)
		}
		err = t.release(s, keep, err, before, rate, started)
	}()
	if !reused {
		if err := t.startReaper(s.Name); err != nil {
			return fmt.Errorf("start idle timer: %w", err)
		}
	}
	rate = t.hourly(ctx, s.GPU, job.HighMem)
	ready := time.Now()
	t.logf("%s ready on %s in %.0fs", s.Name, s.GPU, ready.Sub(started).Seconds())

	for _, in := range job.Inputs {
		if _, err := t.colab(ctx, false, "upload", "-s", s.Name, in.Local, in.Remote); err != nil {
			return err
		}
	}
	// --timeout 0: model downloads are silent for minutes; ctx bounds the job.
	if _, err := t.colab(ctx, true, "exec", "-s", s.Name, "-f", notebook, "--timeout", "0"); err != nil {
		return errors.Join(err, ctx.Err())
	}
	t.logf("model finished after %.0fs", time.Since(ready).Seconds())
	part := job.Output.Local + ".part"
	defer os.Remove(part)
	if _, err := t.colab(ctx, false, "download", "-s", s.Name, job.Output.Remote, part); err != nil {
		return err
	}
	if err := os.Rename(part, job.Output.Local); err != nil {
		return err
	}
	t.logf("wrote %s", job.Output.Local)
	return nil
}

// release stops the runtime unless keep, and reports what the run cost. It
// returns err joined with any failure to stop.
func (t *Tool) release(s Session, keep bool, err error, before, rate float64, started time.Time) error {
	if !keep {
		err = errors.Join(err, t.stop(s.Name))
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	after, _ := t.usage(ctx)
	minutes := time.Since(started).Minutes()
	t.logf("compute units before %.2f, after %.2f (Colab posts charges late)", before, after)
	if rate > 0 {
		t.logf("run cost about %.2f units: %.1f min on %s at %.2f/hr", rate*minutes/60, minutes, s.GPU, rate)
	}
	return err
}

// Usage prints each account's compute-unit balance and burn rate. It only reads.
func (t *Tool) Usage(ctx context.Context) error {
	accounts, err := t.accounts()
	if err != nil {
		return err
	}
	var errs []error
	var rows [][]any
	for _, a := range accounts {
		out, err := a.colab(ctx, false, "usage")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		rows = append(rows, usageRow(cmp.Or(a.Account, "1"), redact(out)))
	}
	if len(rows) > 0 {
		var d toon.Doc
		d.Table("accounts", "", []string{"account", "balance", "rate", "assignments"}, rows)
		_, err = io.WriteString(t.Out(), d.String())
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

var reUsage = regexp.MustCompile(`(?s)Current balance: ([0-9.]+) compute units.*Usage rate: ([0-9.]+)/hr.*Active assignments: ([0-9]+)`)

// usageRow reads the numbers out of `colab usage`. Words it does not know are
// shown as they came, in the balance column, so nothing is lost.
func usageRow(account, out string) []any {
	m := reUsage.FindStringSubmatch(out)
	if m == nil {
		return []any{account, strings.TrimSpace(out), nil, nil}
	}
	balance, _ := strconv.ParseFloat(m[1], 64)
	rate, _ := strconv.ParseFloat(m[2], 64)
	assignments, _ := strconv.Atoi(m[3])
	return []any{account, balance, rate, assignments}
}

// Out is where command results go, as opposed to the log.
func (t *Tool) Out() io.Writer {
	if t.Stdout != nil {
		return t.Stdout
	}
	return os.Stdout
}
