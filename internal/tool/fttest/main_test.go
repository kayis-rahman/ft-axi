package fttest

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
)

// Intent (the unit limits `test run` shares with `colab test`): a runtime it
// rents is stopped once idle, so the idle timer it starts must be a command.
func TestTheIdleTimerAQueuedRunStartsIsACommand(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "ft-axi")
	if out, err := exec.Command("go", "build", "-o", bin, "../../../cmd/ft-axi").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	invocation.Set(false, []string{"test"}) // as ft-axi starts this area
	tool, err := colabTool()
	if err != nil {
		t.Fatal(err)
	}
	args := slices.Concat(tool.SelfArgs, []string{"reap", "--help"})
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "idle timer") {
		t.Errorf("ft-axi %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
