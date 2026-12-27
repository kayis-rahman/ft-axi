package colabgpu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// callsTo returns the logged colab CLI calls that start with verb.
func callsTo(t *testing.T, log, verb string) []string {
	t.Helper()
	raw, _ := os.ReadFile(log)
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.HasPrefix(line, verb+" ") {
			out = append(out, line)
		}
	}
	return out
}

func trellisJob(t *testing.T, gpu string, reuse bool) Job {
	t.Helper()
	return Job{Notebook: "trellis", GPU: gpu, Reuse: reuse,
		Output: File{Local: filepath.Join(t.TempDir(), "out.glb"), Remote: "/content/out.glb"}}
}

// A render once logged "RuntimeError: Connection was lost." and stayed alive,
// holding the runtime and the job lock for 29 minutes until stopped by hand. The
// job must end and release the runtime when that line appears, long before its
// own time limit.
func TestRunEndsAndStopsRuntimeWhenConnectionIsLost(t *testing.T) {
	tool, _, log := fakeTool(t, "demo-109")
	t.Setenv("FAKE_COLAB_SESSIONS", filepath.Join(t.TempDir(), "sessions"))
	t.Setenv("FAKE_COLAB_EXEC", "lost")

	const limit = 20 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	start := time.Now()
	err := tool.Run(ctx, trellisJob(t, "L4", false))
	took := time.Since(start)

	if err == nil || !strings.Contains(err.Error(), "Connection was lost") {
		t.Errorf("want an error saying the connection was lost, got %v", err)
	}
	if took > limit/2 {
		t.Errorf("job ran %s of its %s limit instead of ending when the connection was lost", took.Round(100*time.Millisecond), limit)
	}
	if got := stops(t, log); len(got) != 1 {
		t.Errorf("want the runtime stopped once, got %q", got)
	}
}

// The marker can arrive split across two reads of the CLI's output.
func TestLostWatcherSeesMarkerSplitAcrossWrites(t *testing.T) {
	lost := false
	w := &lostWatcher{w: &strings.Builder{}, onLost: func() { lost = true }}
	for _, chunk := range []string{"RuntimeError: Connection w", "as lost.\n"} {
		_, _ = w.Write([]byte(chunk))
	}
	if !lost {
		t.Fatal("marker split across writes was missed")
	}
	lost = false
	_, _ = w.Write([]byte("Downloading weights... connection fine\n"))
	if lost {
		t.Fatal("ordinary output was taken for a lost connection")
	}
}

// leaveWarm runs a job as owner that leaves its runtime warm and returns its name.
func leaveWarm(t *testing.T, owner, sessions string) string {
	t.Helper()
	tool, _, _ := fakeTool(t, owner)
	if err := tool.Run(context.Background(), trellisJob(t, "L4", false)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(sessions)
	name, _, _ := strings.Cut(strings.TrimSpace(string(raw)), "|")
	if ownerOf(name) != owner {
		t.Fatalf("runtime %q is not %s's", name, owner)
	}
	return name
}

// DEMO-159: a job from one task never runs on, or stops, a runtime another task
// started. It then starts its own beside it.
func TestOtherOwnersWarmRuntimeIsLeftAloneAndJobStartsItsOwn(t *testing.T) {
	for _, c := range []struct {
		name string
		gpu  string
	}{{"same GPU, --reuse", "L4"}, {"other GPU, --reuse", "A100"}} {
		t.Run(c.name, func(t *testing.T) {
			sessions := filepath.Join(t.TempDir(), "sessions")
			t.Setenv("FAKE_COLAB_SESSIONS", sessions)
			theirs := leaveWarm(t, "demo-159", sessions)

			tool, _, log := fakeTool(t, "demo-109")
			if err := tool.Run(context.Background(), trellisJob(t, c.gpu, true)); err != nil {
				t.Fatal(err)
			}
			for _, call := range callsTo(t, log, "exec") {
				if strings.HasPrefix(call, "exec -s "+theirs+" ") {
					t.Errorf("ran on the other owner's runtime: %q", call)
				}
			}
			for _, stopped := range stops(t, log) {
				if stopped == theirs {
					t.Errorf("stopped the other owner's runtime")
				}
			}
			news := callsTo(t, log, "new")
			if len(news) != 1 || !strings.HasPrefix(news[0], "new -s fmgpu-demo-109-") {
				t.Errorf("want one new runtime named for demo-109, got %q", news)
			}
			raw, _ := os.ReadFile(sessions)
			if !strings.Contains(string(raw), theirs+"|") {
				t.Errorf("the other owner's runtime is gone: %q", raw)
			}
		})
	}
}

// Reuse keeps working for the owner who started the runtime.
func TestOwnerReusesItsOwnWarmRuntime(t *testing.T) {
	sessions := filepath.Join(t.TempDir(), "sessions")
	t.Setenv("FAKE_COLAB_SESSIONS", sessions)
	mine := leaveWarm(t, "demo-159", sessions)

	tool, _, log := fakeTool(t, "DEMO-159")
	if err := tool.Run(context.Background(), trellisJob(t, "L4", true)); err != nil {
		t.Fatal(err)
	}
	if got := callsTo(t, log, "new"); len(got) != 0 {
		t.Errorf("started a new runtime instead of reusing: %q", got)
	}
	if got := callsTo(t, log, "exec"); len(got) != 1 || !strings.HasPrefix(got[0], "exec -s "+mine+" ") {
		t.Errorf("want one exec on %s, got %q", mine, got)
	}
}

func TestJobWithoutOwnerRentsNothing(t *testing.T) {
	tool, _, log := fakeTool(t, "")
	if err := tool.Run(context.Background(), trellisJob(t, "L4", false)); err == nil {
		t.Fatal("a job with no owner must refuse")
	}
	if raw, _ := os.ReadFile(log); len(raw) != 0 {
		t.Fatalf("the colab CLI was called: %q", raw)
	}
}
