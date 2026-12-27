// Intent (the task's goal): a run takes the simulator lease only when its heavy
// run can start, so a queued run never leaves the simulator idle, with no way
// for two runs to wait on each other.
package simlease

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
)

// TestMain also is the two programs of the line's name. A file of that name is
// the line, here one with room for one run at a time; a link of that name that
// leads to the test program is fm-sim's stand-in, as in the built program.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) != LineProgram {
		os.Exit(m.Run())
	}
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err == nil && filepath.Base(self) == LineProgram {
		err = line(filepath.Dir(self), os.Args[1:])
	} else if err == nil {
		err = StandIn(self, os.Args[1:])
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	}
	if err != nil {
		os.Exit(axi.Fail(os.Stdout, err))
	}
	os.Exit(0)
}

// line waits for the one slot for `run -- program...`, as the real line waits
// for room, and writes any other call's words to the file "called".
func line(dir string, args []string) error {
	if !waitsInLine(args) {
		return os.WriteFile(filepath.Join(dir, "called"), []byte(strings.Join(args, " ")), 0o600)
	}
	if os.Getenv(HoldEnv) == "" {
		slot, err := os.OpenFile(filepath.Join(dir, "slot"), os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		defer slot.Close()
		if err := syscall.Flock(int(slot.Fd()), syscall.LOCK_EX); err != nil {
			return err
		}
	}
	program := args[slices.Index(args, "--")+1:]
	cmd := exec.Command(program[0], program[1:]...)
	cmd.Env = append(os.Environ(), HoldEnv+"=1")
	return cmd.Run()
}

// installLine puts the line first on PATH and returns its folder. It is a copy
// of the test program, so that the stand-in tells it from itself.
func installLine(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	from, err := os.Open(self(t))
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to, err := os.OpenFile(filepath.Join(dir, LineProgram), os.O_WRONLY|os.O_CREATE, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(to, from)
	if err := errors.Join(err, to.Close()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(HoldEnv, "")
	return dir
}

func self(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// The line has room for one run, and that run wants the simulator. A run that
// holds the simulator outside the line must not then wait for that room.
func TestARunHoldingTheSimulatorNeverWaitsForTheLine(t *testing.T) {
	for name, argv := range map[string][]string{
		"the command asks the line":       {LineProgram, "run", "--", "true"},
		"a script it runs asks the line":  {"sh", "-c", LineProgram + " run -- true"},
		"a script's env asks the line":    {"env", "A=1", LineProgram, "run", "--", "true"},
		"a nested fm-sim run asks it too": nil,
	} {
		t.Run(name, func(t *testing.T) {
			dir := installLine(t)
			slot, err := os.OpenFile(filepath.Join(dir, "slot"), os.O_RDWR|os.O_CREATE, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer slot.Close()
			if err := syscall.Flock(int(slot.Fd()), syscall.LOCK_EX); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			m := newMac(t)
			outside := Lease{Sys: m, Dir: t.TempDir(), Self: self(t), Log: &bytes.Buffer{}, Poll: time.Millisecond}
			if argv == nil {
				outside.Held = phone
				argv = []string{LineProgram, "run", "--", "true"}
			}

			err = outside.Run(ctx, phone, argv)
			if ctx.Err() != nil {
				t.Fatal("the run holding the simulator waited for the line: neither run can go on")
			}
			var exit *exec.ExitError
			var refusal *axi.Error
			if !(errors.As(err, &exit) && exit.ExitCode() == 2) && !(errors.As(err, &refusal) && refusal.Code == 2) {
				t.Fatalf("err = %v, want the turn in line refused", err)
			}

			admitted := outside
			admitted.Admitted, admitted.Held = true, ""
			started := filepath.Join(t.TempDir(), "started")
			if err := admitted.Run(ctx, phone, []string{"touch", started}); err != nil || !exists(started) {
				t.Fatalf("the run the line had room for did not get the simulator: %v", err)
			}
		})
	}
}

func TestARunInsideAnAdmittedRunMayNameTheLine(t *testing.T) {
	installLine(t)
	t.Setenv(HoldEnv, "1")
	m, started := newMac(t), filepath.Join(t.TempDir(), "started")
	l := Lease{Sys: m, Dir: t.TempDir(), Self: self(t), Admitted: true, Log: &bytes.Buffer{}}
	if err := l.Run(context.Background(), phone, []string{"sh", "-c", LineProgram + ` run -- touch "$0"`, started}); err != nil || !exists(started) {
		t.Fatalf("a nested line run, which never waits, did not start: %v", err)
	}
}

func TestAScriptStillReachesTheLineForEverythingButATurn(t *testing.T) {
	dir := installLine(t)
	l := Lease{Sys: newMac(t), Dir: t.TempDir(), Self: self(t), Log: &bytes.Buffer{}}
	if err := l.Run(context.Background(), phone, []string{"sh", "-c", LineProgram + " cancel 7"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "called"))
	if err != nil || string(got) != "cancel 7" {
		t.Fatalf("the line was called with %q, %v", got, err)
	}
}
