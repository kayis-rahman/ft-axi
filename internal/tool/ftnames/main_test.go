package ftnames

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// Intent, from the captain's approved answer "Add the checks": the check cannot
// pass silently where the list is missing on their Macs, while an outside
// contributor, who has no list, is told it did not run and is not held up.

func TestCheckSaysWhetherItRan(t *testing.T) {
	root := t.TempDir()
	home, dir := filepath.Join(root, "home"), filepath.Join(root, "repo")
	t.Setenv("HOME", home)
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "A Contributor", "GIT_AUTHOR_EMAIL": "contributor@example.com",
		"GIT_COMMITTER_NAME": "A Contributor", "GIT_COMMITTER_EMAIL": "contributor@example.com",
	} {
		t.Setenv(k, v)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", dir},
		{"-C", dir, "commit", "-q", "--allow-empty", "-m", "feat: levels for Marigold"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	check := func(wantCode int, want string) {
		t.Helper()
		var out strings.Builder
		code := command(context.Background(), dir, []string{"check"}, &out)
		if code != wantCode || !strings.Contains(out.String(), want) || strings.Contains(out.String(), "Marigold") {
			t.Errorf("check exited %d with %q, want %d, %q and no listed name", code, out.String(), wantCode, want)
		}
	}

	check(0, `check: "not run: no guard.private_names section`)

	s := settingstest.Example()
	settingstest.Write(t, home, s)
	check(0, `check: "not run: no guard.private_names section`)

	s.Guard.PrivateNames = &settings.PrivateNames{List: "~/names.txt", Repos: []string{"example/alpha"}}
	settingstest.Write(t, home, s)
	check(1, "is missing")

	list := filepath.Join(home, "names.txt")
	if err := os.WriteFile(list, []byte("Marigold\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(1, "commits: 1\nfound[1]{commit,where,list_line}:\n")

	if err := os.WriteFile(list, []byte("Bluebell\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(0, "found: none")

	// A settings file that cannot be read may be the one asking for the check.
	if err := os.WriteFile(filepath.Join(home, ".config", "ft-axi", "settings.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(1, "error:")
}
