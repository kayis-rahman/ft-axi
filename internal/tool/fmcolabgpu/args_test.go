package fmcolabgpu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Intent: a command line the GPU tool cannot act on exits 2 with a structured
// error before any work, so it rents nothing and writes nothing.
func TestRefusesAWrongLineBeforeAnyWork(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FM_COLAB_GPU_STATE", state)
	t.Setenv("FM_COLAB_BIN", "false")
	t.Setenv("FM_COLAB_OWNER", "")
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()

	for _, line := range []string{
		"mesh --owner k",
		"mesh --input a.png --out a.glb",
		"mesh --owner k --input a.png --out a.obj",
		"mesh --owner k --input a.png --out a.glb --gpu t4",
		"video --owner k --input a.png --out a.mp4",
		"video --owner k --input a.png --out a.mp4 --prompt x --frames 80",
		"video --owner k --input a.png --out a.mp4 --prompt x --size 100x100",
		"music --owner k --out d",
		"chat --owner k --until-up f",
		"chat --owner k --api 1 --a100",
		"chat --owner k --web 8475",
		"chat --owner k --account 3",
		"up",
		"sweep",
		"usage extra",
		"test --owner k",
		"test -- go test",
		"test warm",
	} {
		var out strings.Builder
		if code := command(context.Background(), strings.Fields(line), null, &out); code != 2 || !strings.HasPrefix(out.String(), "error: ") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("state was written: %v", err)
	}
}

// Intent: the chat asks a person at a terminal and never a program. The null
// device is a character device, as a terminal is.
func TestTheNullDeviceIsNotATerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if terminal(null) {
		t.Error("the null device read as a terminal")
	}
}

// Intent (record every Colab test run): a refusal the command makes itself,
// before any runtime is asked, is in the run record too.
func TestRefusalsBeforeARunAreRecorded(t *testing.T) {
	for name, tc := range map[string]struct{ hold, want string }{
		"inside the line": {"1", "inside the heavy-run line"},
		"no settings":     {"", "no usable colab_test settings"},
	} {
		t.Run(name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			t.Setenv("HOME", t.TempDir())
			t.Setenv("FM_COLAB_GPU_STATE", state)
			t.Setenv("FM_COLAB_BIN", "false")
			t.Setenv("INFINITARY_LOAD_HOLD", tc.hold)
			var out strings.Builder
			if code := command(context.Background(), strings.Fields("test --owner DEMO-1 -- go test"), nil, &out); code == 0 {
				t.Fatalf("passed: %s", out.String())
			}
			raw, err := os.ReadFile(filepath.Join(state, "test-runs.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if line := string(raw); strings.Count(line, "\n") != 1 || !strings.Contains(line, `"owner":"demo-1"`) || !strings.Contains(line, `"refused":"`+tc.want+`"`) {
				t.Errorf("recorded %s", line)
			}
		})
	}
}

// Intent (`colab test`): it runs outside the heavy-run line, so it refuses to
// hold a turn there while it waits for Colab.
func TestTestRunsRefuseATurnInTheLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FM_COLAB_GPU_STATE", filepath.Join(t.TempDir(), "state"))
	t.Setenv("FM_COLAB_BIN", "false")
	t.Setenv("INFINITARY_LOAD_HOLD", "1")
	for _, line := range []string{"test --owner k -- go test", "test warm --owner k"} {
		var out strings.Builder
		if code := command(context.Background(), strings.Fields(line), nil, &out); code != 2 || !strings.Contains(out.String(), "outside the heavy-run line") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
}
