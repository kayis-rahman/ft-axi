// Intent (the task's goal): no way for two runs to wait on each other, so the
// built fm-sim, holding the simulator outside the heavy-run line, refuses a
// turn in that line, in its command or in a script it runs.
package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSimRunRefusesATurnInTheLine(t *testing.T) {
	dir := build(t)
	if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "xcrun"), "./testdata/xcrun").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	list, err := os.ReadFile("../../internal/simlease/testdata/devices.json")
	if err != nil {
		t.Fatal(err)
	}
	devices := filepath.Join(dir, "devices.json")
	// Nothing booted, so the run has no simulator to shut down.
	if err := os.WriteFile(devices, bytes.ReplaceAll(list, []byte(`"Booted"`), []byte(`"Shutdown"`)), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, command := range map[string][]string{
		"named":         {"infinitary-load-axi", "run", "--", "true"},
		"from a script": {"/bin/sh", "-c", "infinitary-load-axi run -- true"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(filepath.Join(dir, "fm-sim"), append([]string{"run", "--"}, command...)...)
			cmd.Env = []string{"HOME=" + dir, "PATH=" + dir + ":/bin:/usr/bin", "DEVICES=" + devices}
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			var exit *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 2 {
				t.Fatalf("err = %v, want exit 2: %s", err, out.String())
			}
			if !strings.Contains(out.String(), "would wait in line while fm-sim run holds the simulator") {
				t.Fatalf("said: %s", out.String())
			}
		})
	}
	// A line that admits at once, and notes its ask.
	t.Run("given its ask, it joins the line and then runs", func(t *testing.T) {
		bin, asked := t.TempDir(), filepath.Join(dir, "asked")
		line := "#!/bin/sh\necho \"$1 $2 $3 $4 $5\" > " + asked + "\nshift 6\nINFINITARY_LOAD_HOLD=1 exec \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "infinitary-load-axi"), []byte(line), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(filepath.Join(dir, "fm-sim"), "run", "--processors", "3", "--memory-mib", "9000", "--", "/bin/sh", "-c", "echo held=$FM_SIM_HELD; exit 7")
		cmd.Env = []string{"HOME=" + dir, "PATH=" + bin + ":" + dir + ":/bin:/usr/bin", "DEVICES=" + devices}
		var exit *exec.ExitError
		out, err := cmd.CombinedOutput()
		if !errors.As(err, &exit) || exit.ExitCode() != 7 || !regexp.MustCompile(`held=\S`).Match(out) {
			t.Fatalf("err = %v, want the command's own status from under the lease: %s", err, out)
		}
		if got, err := os.ReadFile(asked); err != nil || string(got) != "run --processors 3 --memory-mib 9000\n" {
			t.Fatalf("the line was asked %q, %v", got, err)
		}
	})
	// Inside an admitted run nothing stands in for the line: this PATH has none,
	// so the shell finds no such command.
	t.Run("inside an admitted run", func(t *testing.T) {
		cmd := exec.Command(filepath.Join(dir, "fm-sim"), "run", "--", "/bin/sh", "-c", "infinitary-load-axi run -- true")
		cmd.Env = []string{"HOME=" + dir, "PATH=" + dir + ":/bin:/usr/bin", "DEVICES=" + devices, "INFINITARY_LOAD_HOLD=1"}
		var exit *exec.ExitError
		if out, err := cmd.CombinedOutput(); !errors.As(err, &exit) || exit.ExitCode() != 127 {
			t.Fatalf("err = %v, want the shell to find no line program: %s", err, out)
		}
	})
}
