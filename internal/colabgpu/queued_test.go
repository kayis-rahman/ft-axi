// Intent (the owner's choice for `test run`): queue first, switch to Colab after
// 30 minutes' wait. The command runs once, in the heavy-run line or on Colab,
// and never silently on this Mac once Colab has it.
package colabgpu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// queuedStandIns makes the test binary the heavy-run line, or what the line
// starts, when it is run as one.
func queuedStandIns() {
	args := os.Args[1:]
	switch {
	case len(args) > 0 && args[0] == "run":
		fakeLine(args)
	case len(args) > 5 && args[0] == "test" && args[1] == "admitted":
		if err := Admitted(args[3], args[5:]); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// fakeLine is `infinitary-load-axi run`: it holds the program after "--" until
// the file FAKE_LINE_GATE names exists, then becomes it. A gate holding
// "cancel" ends the run unstarted, as the app's cancel does.
func fakeLine(args []string) {
	// The real line's words when it is ended while it waits, from a moved run's log.
	ending := make(chan os.Signal, 1)
	signal.Notify(ending, syscall.SIGTERM)
	go func() {
		<-ending
		fmt.Fprintln(os.Stderr, "ended: signal TERM from outside the program ended this run while it waited in line; its program never started")
		os.Exit(143)
	}()
	_ = os.WriteFile(os.Getenv("FAKE_LINE_PID"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	i := slices.Index(args, "--")
	_ = os.WriteFile(os.Getenv("FAKE_LINE_PID")+".declared", []byte(strings.Join(args[:i], " ")), 0o600)
	holdUntil("FAKE_LINE_GATE")
	if raw, _ := os.ReadFile(os.Getenv("FAKE_LINE_GATE")); string(raw) == "cancel" {
		os.Exit(143)
	}
	err := syscall.Exec(args[i+1], args[i+1:], os.Environ())
	fmt.Println(err)
	os.Exit(127)
}

type queuedRun struct {
	tool             *Tool
	stdout           func() string
	calls            string // the colab CLI calls made
	log              *watchedLog
	gate, ran, pid   string
	after            time.Duration
	checkout         Checkout
	unreadableConfig error
	cap              float64
}

// watchedLog calls on once the log holds when.
type watchedLog struct {
	bytes.Buffer
	when string
	on   func()
}

func (w *watchedLog) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if w.on != nil && strings.Contains(w.String(), w.when) {
		w.on()
		w.on = nil
	}
	return n, err
}

func newQueuedRun(t *testing.T) *queuedRun {
	t.Helper()
	tool, stdout, calls := testTool(t)
	dir := t.TempDir()
	q := &queuedRun{tool: tool, stdout: stdout, calls: calls, log: &watchedLog{},
		gate: filepath.Join(dir, "gate"), ran: filepath.Join(dir, "ran"), pid: filepath.Join(dir, "pid"),
		after: 50 * time.Millisecond, checkout: checkout(t, "example/game"), cap: testConfig().MonthlyUnits}
	tool.Log = q.log
	t.Setenv("FAKE_LINE_GATE", q.gate)
	t.Setenv("FAKE_LINE_PID", q.pid)
	return q
}

func (q *queuedRun) open(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(q.gate, []byte(content), 0o600); err != nil {
		t.Error(err)
	}
}

// run queues a command that records each time it runs here and ends with exit.
func (q *queuedRun) run(ctx context.Context, exit int) error {
	command := fmt.Sprintf("echo here >> '%s'; exit %d", q.ran, exit)
	return q.tool.TestQueued(ctx, TestJob{Command: []string{command}, Timeout: time.Minute},
		LineRun{Program: os.Args[0], Processors: "2", MemoryMiB: "1100", After: q.after, Admitted: []string{os.Args[0], "test", "admitted"}},
		func() (*settings.ColabTest, Checkout, error) {
			cfg := testConfig()
			cfg.MonthlyUnits = q.cap
			return cfg, q.checkout, q.unreadableConfig
		})
}

func (q *queuedRun) ranHere() int {
	raw, _ := os.ReadFile(q.ran)
	return strings.Count(string(raw), "here")
}

func (q *queuedRun) colabCalls() string {
	raw, _ := os.ReadFile(q.calls)
	return string(raw)
}

// lineGone says the line's program has ended, so it can start nothing later.
func (q *queuedRun) lineGone(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(q.pid)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the line's program %d is still there: %v", pid, err)
	}
}

func TestARunTheLineStartsInTimeRunsHereOnly(t *testing.T) {
	q := newQueuedRun(t)
	q.after = time.Hour
	q.open(t, "")
	err := q.run(context.Background(), 3)
	if err == nil || !strings.Contains(err.Error(), "failed in the heavy-run line with exit status 3") {
		t.Fatalf("err = %v", err)
	}
	if out := q.stdout(); !strings.Contains(out, "ran: line\nexit: 3\n") {
		t.Errorf("out:\n%s", out)
	}
	if n := q.ranHere(); n != 1 {
		t.Errorf("ran here %d times", n)
	}
	if calls := q.colabCalls(); calls != "" {
		t.Errorf("colab was called: %s", calls)
	}
	if declared, _ := os.ReadFile(q.pid + ".declared"); string(declared) != "run --processors 2 --memory-mib 1100" {
		t.Errorf("declared %q", declared)
	}
}

// The record tells a moved run by its line wait.
func TestARunStillWaitingMovesToColab(t *testing.T) {
	q := newQueuedRun(t)
	q.after = 1100 * time.Millisecond // whole seconds can show it
	if err := q.run(context.Background(), 0); err != nil {
		t.Fatalf("%v\n%s", err, q.log.String())
	}
	if out := q.stdout(); !strings.Contains(out, "ran: colab\n") || !strings.Contains(out, "exit: 0\n") {
		t.Errorf("out:\n%s", out)
	}
	q.lineGone(t)
	// A moved run must not read as a killed one.
	if said := q.log.String(); strings.Contains(said, "from outside") || !strings.Contains(said, "left the heavy-run line for Colab") {
		t.Errorf("said:\n%s", said)
	}
	if n := q.ranHere(); n != 0 {
		t.Errorf("ran here %d times", n)
	}
	if all := records(t, q.tool); len(all) != 1 || all[0].LineWait < 1 || told(all[0]) != `example/game demo-288 account="2" reused=false exit=0 refused="" failed=""` {
		t.Errorf("recorded %+v", all)
	}
}

func TestTheLineStartingWhileColabGrantsNothingKeepsTheRunHere(t *testing.T) {
	q := newQueuedRun(t)
	t.Setenv("FAKE_COLAB_GRANT", filepath.Join(t.TempDir(), "never"))
	go func() {
		for !strings.Contains(q.colabCalls(), "new -s") {
			time.Sleep(time.Millisecond)
		}
		q.open(t, "")
	}()
	if err := q.run(context.Background(), 0); err != nil {
		t.Fatalf("%v\n%s", err, q.log.String())
	}
	if out := q.stdout(); !strings.Contains(out, "ran: line\n") {
		t.Errorf("out:\n%s", out)
	}
	if n := q.ranHere(); n != 1 {
		t.Errorf("ran here %d times", n)
	}
	if calls := q.colabCalls(); strings.Contains(calls, "upload ") || strings.Contains(calls, "exec ") {
		t.Errorf("sent to colab: %s", calls)
	}
	// Neither a pass nor an interrupted run.
	if all := records(t, q.tool); len(all) != 1 || told(all[0]) != `example/game demo-288 account="" reused=false exit=none refused="left to the heavy-run line" failed=""` {
		t.Errorf("recorded %+v", all)
	}
}

func TestARuntimeNoLongerWantedIsReleasedWithNothingSent(t *testing.T) {
	tool, _, log := testTool(t)
	err := tool.Test(context.Background(), testConfig(), TestJob{Checkout: checkout(t, "example/game"), Command: []string{"true"}, Commit: func() bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(log)
	if strings.Contains(string(raw), "upload ") || strings.Contains(string(raw), "exec ") {
		t.Errorf("sent to colab: %s", raw)
	}
	if n := stopped(t, log); n != 1 {
		t.Errorf("stopped %d runtimes, want the new one: %s", n, raw)
	}
	if all := records(t, tool); len(all) != 1 || told(all[0]) != `example/game demo-288 account="2" reused=false exit=none refused="left to the heavy-run line" failed=""` {
		t.Errorf("recorded %+v", all)
	}
}

func TestARunColabCannotTakeStaysInTheLine(t *testing.T) {
	for name, arrange := range map[string]struct {
		set     func(t *testing.T, q *queuedRun)
		said    string
		refused string
	}{
		"unlisted repository":     {func(t *testing.T, q *queuedRun) { q.checkout = checkout(t, "example/other") }, "not on the settings list", "repository not on the settings list"},
		"the month's units spent": {func(_ *testing.T, q *queuedRun) { q.cap = 0 }, "of this month's 0 units", "monthly unit cap reached"},
		"no settings":             {func(_ *testing.T, q *queuedRun) { q.unreadableConfig = errors.New("no colab_test section") }, "no colab_test section", "no usable colab_test settings or git working copy"},
	} {
		t.Run(name, func(t *testing.T) {
			q := newQueuedRun(t)
			arrange.set(t, q)
			q.log.when, q.log.on = "the run stays in the heavy-run line", func() { q.open(t, "") }
			if err := q.run(context.Background(), 0); err != nil {
				t.Fatalf("%v\n%s", err, q.log.String())
			}
			if said := q.log.String(); !strings.Contains(said, "not switching to Colab: ") || !strings.Contains(said, arrange.said) {
				t.Errorf("said:\n%s", said)
			}
			if n := q.ranHere(); n != 1 {
				t.Errorf("ran here %d times", n)
			}
			if calls := q.colabCalls(); calls != "" {
				t.Errorf("colab was called: %s", calls)
			}
			if all := records(t, q.tool); len(all) != 1 || all[0].Refused != arrange.refused {
				t.Errorf("recorded %+v", all)
			}
		})
	}
}

func TestAColabRunWithNoResultIsNotRunHere(t *testing.T) {
	q := newQueuedRun(t)
	t.Setenv("FAKE_TEST_EXIT", "none")
	err := q.run(context.Background(), 0)
	var e *axi.Error
	if !errors.As(err, &e) || !strings.Contains(e.Message, "no exit status") || !strings.Contains(strings.Join(e.Help, " "), "Nothing ran on this Mac") {
		t.Fatalf("err = %#v", err)
	}
	q.lineGone(t)
	if n := q.ranHere(); n != 0 {
		t.Errorf("ran here %d times", n)
	}
}

func TestARunCancelledInLineIsNotSentToColab(t *testing.T) {
	q := newQueuedRun(t)
	t.Setenv("FAKE_COLAB_GRANT", filepath.Join(t.TempDir(), "never"))
	go func() {
		for !strings.Contains(q.colabCalls(), "new -s") {
			time.Sleep(time.Millisecond)
		}
		q.open(t, "cancel")
	}()
	err := q.run(context.Background(), 0)
	if err == nil || !strings.Contains(err.Error(), "never started the command (exit status 143)") {
		t.Fatalf("err = %v\n%s", err, q.log.String())
	}
	if calls := q.colabCalls(); strings.Contains(calls, "upload ") {
		t.Errorf("sent to colab: %s", calls)
	}
	if n := q.ranHere(); n != 0 {
		t.Errorf("ran here %d times", n)
	}
}

func TestInterruptingAWaitingRunTakesItOutOfTheLine(t *testing.T) {
	q := newQueuedRun(t)
	q.after = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for _, err := os.Stat(q.pid + ".declared"); err != nil; _, err = os.Stat(q.pid + ".declared") {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	err := q.run(ctx, 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	q.lineGone(t)
}

// The line starts its program after Colab has taken the run.
func TestWhatTheLineStartsDoesNothingOnceColabHasTheRun(t *testing.T) {
	q := newQueuedRun(t)
	claim := filepath.Join(t.TempDir(), "claim")
	if !take(claim) {
		t.Fatal("could not take a new claim")
	}
	out, err := exec.Command(os.Args[0], "test", "admitted", "--claim", claim, "--", "echo here >> '"+q.ran+"'").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "sent to Colab") {
		t.Fatalf("err = %v: %s", err, out)
	}
	if n := q.ranHere(); n != 0 {
		t.Errorf("ran here %d times", n)
	}
}
