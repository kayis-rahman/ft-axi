package colabgpu

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// TestMain lets the test binary stand in for the colab CLI: with FAKE_COLAB_LOG
// set it appends its arguments to that file and answers like the real CLI.
func TestMain(m *testing.M) {
	standIns()
	queuedStandIns()
	if logPath := os.Getenv("FAKE_COLAB_LOG"); logPath != "" {
		f, _ := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		_, _ = f.WriteString(strings.Join(os.Args[1:], " ") + "\n")
		_ = f.Close()
		fakeColab(os.Args[1:])
		return
	}
	os.Exit(m.Run())
}

// fakeTool returns a tool for caller owner whose colab CLI is this test binary.
func fakeTool(t *testing.T, owner string) (*Tool, *bytes.Buffer, string) {
	t.Helper()
	log := t.TempDir() + "/calls"
	t.Setenv("FAKE_COLAB_LOG", log)
	var stderr, stdout bytes.Buffer
	return &Tool{Colab: os.Args[0], StateDir: t.TempDir(), Self: os.Args[0], Owner: owner, Model: settingstest.Example().Chat, Log: &stderr, Stdout: &stdout}, &stdout, log
}

// stops returns the runtimes the logged calls stopped.
func stops(t *testing.T, log string) []string {
	t.Helper()
	raw, _ := os.ReadFile(log)
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if name, ok := strings.CutPrefix(line, "stop -s "); ok {
			out = append(out, name)
		}
	}
	return out
}

// Sweep stops only the caller's own runtimes (docs: "sweep stops only runtimes
// whose names start with fmgpu-"; DEMO-159: never another task's).
func TestSweepStopsOnlyTheCallersRuntimes(t *testing.T) {
	tool, _, log := fakeTool(t, "DEMO-159")
	if err := tool.Sweep(context.Background(), false, false); err != nil {
		t.Fatal(err)
	}
	got := stops(t, log)
	if len(got) != 1 || got[0] != "fmgpu-demo-159-l4-1700000000" {
		t.Fatalf("want one stop of the demo-159 runtime, got %q", got)
	}
}

// Recovery after a crash must still be able to clear every runtime this tool
// started, including ones from before owners existed, but never a notebook the
// a person started by hand.
func TestSweepAllStopsEveryRuntimeThisToolStarted(t *testing.T) {
	tool, _, log := fakeTool(t, "")
	if err := tool.Sweep(context.Background(), false, true); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(stops(t, log), " ")
	want := "fmgpu-demo-159-l4-1700000000 fmgpu-app-89-l4-1700000001 fmgpu-l4-1700000002"
	if got != want {
		t.Fatalf("stopped %q, want %q", got, want)
	}
}

func TestSweepWithoutOwnerStopsNothing(t *testing.T) {
	tool, _, log := fakeTool(t, "")
	if err := tool.Sweep(context.Background(), false, false); err == nil {
		t.Fatal("sweep with no owner and no --all must refuse")
	}
	if got := stops(t, log); len(got) != 0 {
		t.Fatalf("stopped %q", got)
	}
}

// Usage must only read: it may never start or stop a runtime.
func TestUsagePrintsBalanceAndRentsNothing(t *testing.T) {
	tool, stdout, log := fakeTool(t, "")
	if err := tool.Usage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "  \"1\",145.47,0,0\n") {
		t.Fatalf("balance missing from %q", stdout.String())
	}
	raw, _ := os.ReadFile(log)
	if strings.TrimSpace(string(raw)) != "usage" {
		t.Fatalf("usage ran more than the usage command: %q", raw)
	}
}
