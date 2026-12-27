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
		"chat --owner k --account 3",
		"up",
		"sweep",
		"usage extra",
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
