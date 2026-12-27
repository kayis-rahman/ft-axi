package fmbraveprofile

// Intent (kunchenguid/axi principles 5, 6 and 9, asked of this tool): nothing
// found is said, an unknown flag or profile is refused with exit 2 before
// anything is done, and errors are on stdout.

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefusesWhatItDoesNotKnowBeforeAnyWork(t *testing.T) {
	home, _ := testHome(t)
	for args, want := range map[string]string{
		"tab list --owner A --dryrun":   "error: unknown flag --dryrun for `fm-brave-profile tab list`\n",
		"tab close x --owner A --pid 1": "error: unknown flag --pid for `fm-brave-profile tab close`\n",
		"tab open nobody --owner A":     "error: \"unknown profile \\\"nobody\\\"\"\n",
		"start work extra":              "error: \"unexpected argument \\\"extra\\\" for `fm-brave-profile start`\"\n",
		"label work nobody":             "error: \"unknown profile \\\"nobody\\\"\"\n",
	} {
		var out, warn bytes.Buffer
		code := run(context.Background(), strings.Fields(args), &out, &warn)
		first, _, _ := bytes.Cut(out.Bytes(), []byte("\n"))
		if code != 2 || string(first)+"\n" != want {
			t.Errorf("%s exited %d with %q, want 2 and %q", args, code, out.String(), want)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "state", "fm-brave-profile")); !os.IsNotExist(err) {
		t.Errorf("the tab list was opened: %v", err)
	}
}
