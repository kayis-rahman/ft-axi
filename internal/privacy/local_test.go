// The intent is the owner's ask for this job: the pull request's branch holds
// what the site's sync tool writes from the app's main, and the live check
// reads the app's text as of the commit the site published.
package privacy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// A made-up stand-in for a site's sync tool, with the real tool's flags.
const syncTool = `package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
)

func main() {
	site, app := flag.String("site", "", ""), flag.String("app", "", "")
	repo, commit := flag.String("repo", "", ""), flag.String("commit", "", "")
	flag.Parse()
	text, err := exec.Command("git", "-C", *repo, "show", *commit+":docs/privacy.md").Output()
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(*site, "src", *app+".md"), text, 0o644); err != nil {
		panic(err)
	}
}
`

// A made-up stand-in for the release kit: it refuses unless the text it is
// given is the first wording.
const checkTool = `package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	root := os.Args[len(os.Args)-1]
	text, err := os.ReadFile(filepath.Join(root, "docs", "privacy.md"))
	if err != nil || string(text) != "We keep nothing.\n" {
		fmt.Println("the page is not current:", string(text), err)
		os.Exit(1)
	}
}
`

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "add", "--all")
	git(t, dir, "commit", "--quiet", "-m", "change")
	return git(t, dir, "rev-parse", "HEAD")
}

func TestLocalSyncAndLive(t *testing.T) {
	origins := t.TempDir()
	repo := func(name string, files map[string]string) (string, string) {
		dir := filepath.Join(origins, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "init", "--quiet", "--initial-branch=main")
		return dir, commit(t, dir, files)
	}
	site, _ := repo("site", map[string]string{
		"src/sources.json": "{}\n",
		"sync/go.mod":      "module example.com/sync\n\ngo 1.22\n",
		"sync/main.go":     syncTool,
	})
	app, first := repo("game", map[string]string{
		"store/privacy.json": `{"page":{"text":"docs/privacy.md"}}`,
		"docs/privacy.md":    "We keep nothing.\n",
	})
	repo("tools", map[string]string{"kit/go.mod": "module example.com/kit\n\ngo 1.22\n", "kit/main.go": checkTool})
	second := commit(t, app, map[string]string{"docs/privacy.md": "We keep your scores.\n"})

	local := &Local{
		Config: &settings.Privacy{
			Site:       settings.PrivacySite{Repo: "site", Sources: "src/sources.json", Sync: "sync"},
			Check:      settings.PrivacyCheck{Repo: "tools", Dir: "kit"},
			CommitName: "Site Bot", CommitEmail: "bot@example.com",
		},
		Dir:    filepath.Join(t.TempDir(), "repos"),
		Remote: func(name string) string { return "file://" + filepath.Join(origins, name) },
	}
	ctx := context.Background()
	game := settings.PrivacyApp{Name: "Game", Page: "game", Repo: "game"}

	head, err := local.Sync(ctx, game, "docs(privacy): publish", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, site, "rev-parse", Branch("game")); got != head {
		t.Errorf("pushed %s, reported %s", got, head)
	}
	if got := git(t, site, "show", Branch("game")+":src/game.md"); got != "We keep your scores." {
		t.Errorf("the branch holds %q", got)
	}
	if got := git(t, site, "log", "-1", "--format=%an <%ae>|%s", Branch("game")); got != "Site Bot <bot@example.com>|docs(privacy): publish" {
		t.Errorf("the commit is %q", got)
	}
	// A lease naming no branch must not overwrite the one that is there.
	commit(t, app, map[string]string{"docs/privacy.md": "We keep more.\n"})
	if _, err := local.Sync(ctx, game, "again", ""); err == nil {
		t.Error("a branch the job did not expect was overwritten")
	}

	if err := local.Live(ctx, game, first); err != nil {
		t.Errorf("check of the first wording: %v", err)
	}
	if err := local.Live(ctx, game, second); err == nil || !strings.Contains(err.Error(), "We keep your scores.") {
		t.Errorf("check of the second wording: %v", err)
	}
}
