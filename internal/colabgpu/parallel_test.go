package colabgpu

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The intent behind these, from a request of 2026-12-26: "parallel tasks ...
// in one account", settled as "Jobs take as many GPUs as Colab grants on one
// account", a refused job waiting and retrying.

// running starts job and returns where its result arrives.
func running(tool *Tool, job Job) <-chan error {
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	go func() {
		defer cancel()
		done <- tool.Run(ctx, job)
	}()
	return done
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func finish(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the job never ended")
	}
}

// held makes every run wait on the runtime until the returned func is called.
func held(t *testing.T) func() {
	t.Helper()
	file := filepath.Join(t.TempDir(), "run")
	t.Setenv("FAKE_COLAB_RUN", file)
	return func() {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// ranOn returns the runtime of each "exec" call.
func ranOn(t *testing.T, log string) []string {
	t.Helper()
	var names []string
	for _, call := range callsTo(t, log, "exec") {
		names = append(names, strings.Fields(call)[2])
	}
	return names
}

func TestJobsOfOneAccountRunSideBySide(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		t.Run(map[bool]string{false: "new runtimes", true: "--reuse with the warm one busy"}[reuse], func(t *testing.T) {
			t.Setenv("FAKE_COLAB_SESSIONS", filepath.Join(t.TempDir(), "sessions"))
			tool, _, log := fakeTool(t, "demo-87")
			tool.Log = &lockedBuffer{}
			release := held(t)
			first := running(tool, trellisJob(t, "L4", reuse))
			eventually(t, "the first job to run", func() bool { return len(ranOn(t, log)) == 1 })
			second := running(tool, trellisJob(t, "L4", reuse))
			eventually(t, "the second job to run beside it", func() bool { return len(ranOn(t, log)) == 2 })
			if got := ranOn(t, log); got[0] == got[1] {
				t.Errorf("both jobs ran on %s", got[0])
			}
			release()
			finish(t, first)
			finish(t, second)
		})
	}
}

// A busy runtime is neither idle nor a leftover: only --force may take it.
func TestIdleTimerAndSweepLeaveABusyRuntimeAlone(t *testing.T) {
	t.Setenv("FAKE_COLAB_SESSIONS", filepath.Join(t.TempDir(), "sessions"))
	tool, _, log := fakeTool(t, "demo-87")
	tool.Log = &lockedBuffer{}
	release := held(t)
	job := running(tool, trellisJob(t, "L4", false))
	eventually(t, "the job to run", func() bool { return len(ranOn(t, log)) == 1 })
	name := ranOn(t, log)[0]

	timer := *tool
	timer.Idle = 100 * time.Millisecond
	reaped := make(chan error, 1)
	go func() { reaped <- timer.Reap(name) }()
	if err := tool.Sweep(context.Background(), false, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("sweep of a busy runtime: %v", err)
	}
	time.Sleep(500 * time.Millisecond) // several idle windows
	if got := stops(t, log); len(got) != 0 {
		t.Errorf("stopped a busy runtime: %q", got)
	}
	release()
	finish(t, job)
	eventually(t, "the idle timer to stop it", func() bool { return slices.Contains(stops(t, log), name) })
	finish(t, reaped)
}

// An older build marks its job with the account's one lock and no runtime lock.
func TestARuntimeOfAnOlderBuildsJobIsLeftAlone(t *testing.T) {
	sessions := filepath.Join(t.TempDir(), "sessions")
	t.Setenv("FAKE_COLAB_SESSIONS", sessions)
	tool, _, log := fakeTool(t, "demo-87")
	const old = "fmgpu-demo-87-l4-1798200000"
	if err := os.WriteFile(sessions, []byte(old+"|L4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tool.touch(old); err != nil {
		t.Fatal(err)
	}
	unlock, err := tool.lock(0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := tool.Run(context.Background(), trellisJob(t, "L4", true)); err != nil {
		t.Fatal(err)
	}
	if got := ranOn(t, log); len(got) != 1 || got[0] == old {
		t.Errorf("ran on %q", got)
	}
	if err := tool.Sweep(context.Background(), false, false); err == nil {
		t.Error("sweep took an older build's busy runtime")
	}
	if slices.Contains(stops(t, log), old) {
		t.Errorf("stopped %s", old)
	}
}

// The wait for a GPU is free, so it does not use up the job's own time limit.
func TestARefusedJobWaitsPastItsTimeLimitAndRuns(t *testing.T) {
	sessions := filepath.Join(t.TempDir(), "sessions")
	t.Setenv("FAKE_COLAB_SESSIONS", sessions)
	t.Setenv("FAKE_COLAB_LIMIT", "1")
	full(t, sessions)
	tool, _, log := fakeTool(t, "demo-87")
	tool.Log = &lockedBuffer{}
	tool.Retry = 50 * time.Millisecond
	job := trellisJob(t, "L4", false)
	job.Timeout = 3 * time.Second
	started := time.Now()
	done := running(tool, job)
	eventually(t, "asks past the time limit", func() bool {
		return time.Since(started) > job.Timeout && len(callsTo(t, log, "new")) > 1
	})
	free(t, sessions)
	finish(t, done)
	if _, err := os.Stat(job.Output.Local); err != nil {
		t.Error(err)
	}
}

// lockedBuffer is a log two jobs may write at once.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
