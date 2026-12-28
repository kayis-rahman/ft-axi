// Intent: a temporary simulator is still deleted when its run is killed: inside
// a task, the run has the task's close sweep what is left.
package fmsim

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
)

// The test program stands in for infinitary-stops-axi when run under its name:
// it keeps the words it was given.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == stopsTool {
		if err := os.WriteFile(os.Getenv("STOPS_SAW"), []byte(strings.Join(os.Args[1:], "\n")), 0o600); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestATempRunRegistersItsSweepAsATaskCloseStop(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(self, filepath.Join(dir, stopsTool)); err != nil {
		t.Fatal(err)
	}
	saw := filepath.Join(dir, "saw")
	t.Setenv("PATH", dir)
	t.Setenv("STOPS_SAW", saw)
	invocation.Set(false, []string{"sim"})
	t.Cleanup(func() { invocation.Set(false, nil) })
	if err := registerSweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(saw)
	want := "add\n--label\ndelete leftover temporary simulators\n'" + self + "' sim sweep"
	if err != nil || string(got) != want {
		t.Errorf("stops got %q, %v; want %q", got, err, want)
	}
}

func TestOutsideATaskThereIsNoStopToRegister(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := registerSweep(context.Background()); err != nil {
		t.Error(err)
	}
}
