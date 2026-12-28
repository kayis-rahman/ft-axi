// Intent: `ft-axi test run` waits 30 minutes before Colab (the owner's choice),
// and refuses, before anything is queued, a line it cannot declare.
package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTestRunRefusesWhatItCannotQueue(t *testing.T) {
	dir := build(t)
	if help, code := run(t, dir, "ft-axi", "", "test", "run", "--help"); code != 0 || !strings.Contains(help, "(default 30m0s)") {
		t.Errorf("exit %d:\n%s", code, help)
	}
	out, code := run(t, dir, "ft-axi", "", "test", "run", "--owner", "TASK-1", "--processors", "2", "--", "true")
	if code != 2 || !strings.Contains(out, "needs --processors and --memory-mib") {
		t.Errorf("no memory: exit %d:\n%s", code, out)
	}
	cmd := exec.Command(filepath.Join(dir, "ft-axi"), "test", "run", "--owner", "TASK-1", "--processors", "2", "--memory-mib", "100", "--", "true")
	cmd.Env = []string{"HOME=" + dir, "PATH=", "INFINITARY_LOAD_HOLD=1"}
	held, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(string(held), "takes its own turn") {
		t.Errorf("inside a hold: exit %d:\n%s", code, held)
	}
}
