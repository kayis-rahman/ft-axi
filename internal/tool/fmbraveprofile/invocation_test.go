package fmbraveprofile

import (
	"os"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
)

// Intent, from the approved plan: task-close stops that call fm-brave-profile
// keep working, so a tab opened through `ft-axi browser` registers a stop that
// reaches the browser area again.
func TestStopRegisteredThroughFtAxiNamesTheBrowserArea(t *testing.T) {
	invocation.Set(false, []string{"browser"})
	t.Cleanup(func() { invocation.Set(false, nil) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got, err := closeAllCommand("A")
	if want := "'" + exe + "' browser tab close-all --owner 'A'"; err != nil || got != want {
		t.Errorf("stop command = %q, %v; want %q", got, err, want)
	}
}
