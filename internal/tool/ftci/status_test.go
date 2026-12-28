// Intent (the captain's chosen option in the OpenRunner switch plan): one ft-axi
// command says whether a CI job is running. Which processes are jobs is owned by
// internal/cijob's tests; these own what the command prints.
package ftci

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/cijob"
)

func statusOf(t *testing.T, procs []cijob.Proc, readErr error) (string, int) {
	t.Helper()
	saved := readProcs
	t.Cleanup(func() { readProcs = saved })
	readProcs = func() ([]cijob.Proc, error) { return procs, readErr }
	var out strings.Builder
	code := command(context.Background(), nil, []string{"status"}, &out)
	return out.String(), code
}

// The command line is the one recorded from a job on the Mac mini, its folder
// renamed.
func TestStatusSaysWhetherAJobRuns(t *testing.T) {
	worker := cijob.Proc{PID: 10605, PPID: 9491, Command: "/Users/example/ci-pool/runner/bin/Runner.Worker spawnclient 151 154"}
	out, code := statusOf(t, []cijob.Proc{worker}, nil)
	if want := "running: true\njobs[1]{pid,runner}:\n  10605,github\n"; code != 0 || out != want {
		t.Errorf("exit %d with %q, want %q", code, out, want)
	}
	out, code = statusOf(t, []cijob.Proc{{PID: 1, Command: "/sbin/launchd"}}, nil)
	if want := "running: false\njobs: 0 running\n"; code != 0 || out != want {
		t.Errorf("exit %d with %q, want %q", code, out, want)
	}
}

func TestAnUnreadProcessTableNeverSaysIdle(t *testing.T) {
	out, code := statusOf(t, nil, errors.New("ps: exit status 1"))
	if code != 1 || !strings.HasPrefix(out, "error: ") || strings.Contains(out, "running:") {
		t.Errorf("exit %d with %q, want a failure with no running line", code, out)
	}
}
