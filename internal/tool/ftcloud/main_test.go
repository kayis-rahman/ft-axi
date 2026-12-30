// The intent under test, the task that asked for the command: a task's own crew
// sends its coding to a Claude Code cloud session with one command, the session
// pushes its own branch and the crew fetches it. Only the owning task sends or
// follows its work, at most two sessions are open at once, none starts once 20%
// of the weekly allowance is all that is left, and the work starts from the
// default branch as it is now and is compared with it again.
package ftcloud

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

type world struct {
	t                                   *testing.T
	home, origin, checkout, other, said string
}

// setUp makes a repository on a stand-in github.com, two checkouts of it (the
// task's and someone else's), and a claude that answers from a folder.
func setUp(t *testing.T) world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := world{t: t,
		home:     filepath.Join(root, "home"),
		origin:   filepath.Join(root, "github.com", "example", "alpha.git"),
		checkout: filepath.Join(root, "task"),
		other:    filepath.Join(root, "other"),
		said:     filepath.Join(root, "said"),
	}
	bin := filepath.Join(root, "bin")
	standIn, err := filepath.Abs("testdata/claude/main.go")
	if err != nil {
		t.Fatal(err)
	}
	w.run(root, "go", "build", "-o", filepath.Join(bin, "claude"), standIn)
	for _, name := range []string{"usage.txt", "created.txt"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		w.write(filepath.Join(w.said, name), string(data))
	}
	for k, v := range map[string]string{
		"HOME": w.home, "STANDIN": w.said, "PATH": bin + ":" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME": "Example", "GIT_AUTHOR_EMAIL": "a@example.com",
		"GIT_COMMITTER_NAME": "Example", "GIT_COMMITTER_EMAIL": "a@example.com",
		"GIT_CONFIG_NOSYSTEM": "1", "FM_CLOUD_OWNER": "",
	} {
		t.Setenv(k, v)
	}
	example := settingstest.Example()
	example.Cloud = &settings.Cloud{Repos: []string{"example/alpha"}, Model: "example-model"}
	settingstest.Write(t, w.home, example)
	invocation.Set(false, []string{"cloud"})
	t.Cleanup(func() { invocation.Set(false, nil) })

	w.git(root, "init", "--quiet", "--bare", "--initial-branch=main", w.origin)
	w.git(root, "clone", "--quiet", w.origin, w.other)
	w.commit(w.other, "code.txt", "one\n")
	w.git(w.other, "push", "--quiet", "origin", "HEAD:main")
	w.git(root, "clone", "--quiet", w.origin, w.checkout)
	return w
}

func (w world) run(dir, name string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("%s %v: %v: %s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w world) git(dir string, args ...string) string { return w.run(dir, "git", args...) }

func (w world) write(path, content string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w world) commit(dir, file, content string) string {
	w.t.Helper()
	w.write(filepath.Join(dir, file), content)
	w.git(dir, "add", file)
	w.git(dir, "commit", "--quiet", "-m", "change "+file)
	return w.git(dir, "rev-parse", "HEAD")
}

func (w world) cloud(wantCode int, args ...string) string {
	w.t.Helper()
	var out strings.Builder
	if code := command(context.Background(), args, &out); code != wantCode {
		w.t.Fatalf("%v exited %d, want %d; printed: %s", args, code, wantCode, out.String())
	}
	return out.String()
}

var reID = regexp.MustCompile(`(?m)^  "?([0-9a-f]{8})"?,`)

func (w world) start(owner string) string {
	w.t.Helper()
	out := w.cloud(0, "start", "--owner", owner, "--repo", w.checkout, "--task", "Fix the example.")
	m := reID.FindStringSubmatch(out)
	if m == nil {
		w.t.Fatalf("no session ID in: %s", out)
	}
	return m[1]
}

func (w world) asked() string {
	data, _ := os.ReadFile(filepath.Join(w.said, "asked"))
	return string(data)
}

func has(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("missing %q in:\n%s", p, out)
		}
	}
}

func TestStartsFromTheDefaultBranchAsItIsNow(t *testing.T) {
	w := setUp(t)
	newest := w.commit(w.other, "code.txt", "two\n")
	w.git(w.other, "push", "--quiet", "origin", "HEAD:main")

	out := w.cloud(0, "start", "--owner", "APP-1", "--repo", w.checkout, "--task", "Fix the example.")
	has(t, out, "https://claude.ai/code/session_01ExampleExampleExample", "from: main at "+newest)

	lines := strings.SplitN(w.asked(), "\n", 3)
	if len(lines) != 3 {
		t.Fatalf("claude was not asked: %q", w.asked())
	}
	from, sandboxed, args := lines[0], lines[1], lines[2]
	if got := w.git(from, "config", "remote.origin.url"); got != "https://github.com/example/alpha.git" {
		t.Errorf("the session would clone %q", got)
	}
	if got := w.git(from, "rev-parse", "--abbrev-ref", "HEAD") + " " + w.git(from, "rev-parse", "HEAD"); got != "main "+newest {
		t.Errorf("the session would start at %q", got)
	}
	// No file of the repository is on this computer for its hooks to run.
	if _, err := os.Stat(filepath.Join(from, "code.txt")); !os.IsNotExist(err) {
		t.Errorf("code.txt is checked out: %v", err)
	}
	if got := w.git(from, "status", "--porcelain"); got != "" {
		t.Errorf("the folder is not clean: %q", got)
	}
	id := reID.FindStringSubmatch(out)[1]
	has(t, args, "--no-chrome\n--model\nexample-model\n--cloud\nFix the example.", "push it to a new branch named exactly claude/ft-"+id, "Cloud-Done: "+id)
	if sandboxed != "1" {
		t.Error("claude would ask whether to trust the folder")
	}
}

func TestFetchesTheBranchTheSessionPushed(t *testing.T) {
	w := setUp(t)
	id := w.start("APP-1")
	has(t, w.cloud(0, "fetch", id, "--owner", "APP-1", "--repo", w.checkout), `state: no branch yet`, "main_commits_since_start: 0")

	// The session: a branch from main, pushed to origin.
	session := filepath.Join(filepath.Dir(w.checkout), "session")
	w.git(w.home, "clone", "--quiet", w.origin, session)
	w.commit(session, "code.txt", "the session's\n")
	w.git(session, "push", "--quiet", "origin", "HEAD:claude/ft-"+id)
	has(t, w.cloud(0, "fetch", id, "--owner", "APP-1", "--repo", w.checkout), "state: working", "commits: 1", "conflicts_with_main: []")

	// main moves under it, in the same line.
	w.commit(w.other, "code.txt", "someone else's\n")
	w.git(w.other, "push", "--quiet", "origin", "HEAD:main")
	w.git(session, "commit", "--quiet", "--allow-empty", "-m",
		"cloud: report\n\nFixed it. go test passed.\n\n"+
			"Co-Authored-By: Claude Sonnet 5.6 <noreply@anthropic.com>\nClaude-Session: https://claude.ai/code/session_01ExampleExampleExample\n\nCloud-Done: "+id)
	w.git(session, "push", "--quiet", "origin", "HEAD:claude/ft-"+id)

	out := w.cloud(0, "fetch", id, "--owner", "APP-1", "--repo", w.checkout)
	has(t, out, "state: done", "main_commits_since_start: 1", "commits: 2", "conflicts_with_main[1]: code.txt", "report: Fixed it. go test passed.\n")
	if got, want := w.git(w.checkout, "rev-parse", "origin/claude/ft-"+id), w.git(session, "rev-parse", "HEAD"); got != want {
		t.Errorf("fetched %s, the session pushed %s", got, want)
	}
}

func TestOnlyTheOwningTaskFollowsItsSession(t *testing.T) {
	w := setUp(t)
	id := w.start("APP-1")
	has(t, w.cloud(1, "fetch", id, "--owner", "APP-2", "--repo", w.checkout), "belongs to APP-1")
	has(t, w.cloud(1, "drop", id, "--owner", "APP-2"), "belongs to APP-1")
	has(t, w.cloud(2, "start", "--repo", w.checkout, "--task", "x"), "--owner is required")
}

func TestAtMostTwoSessionsAreOpen(t *testing.T) {
	w := setUp(t)
	first := w.start("APP-1")
	w.start("APP-2")
	if err := os.Remove(filepath.Join(w.said, "asked")); err != nil {
		t.Fatal(err)
	}
	has(t, w.cloud(1, "start", "--owner", "APP-3", "--repo", w.checkout, "--task", "x"), "2 cloud sessions are open")
	if w.asked() != "" {
		t.Error("a third session was asked for")
	}
	w.cloud(0, "drop", first, "--owner", "APP-1")
	w.start("APP-3")
}

func TestNothingStartsAtTheAllowanceFloor(t *testing.T) {
	w := setUp(t)
	usage, err := os.ReadFile("testdata/usage.txt")
	if err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.said, "usage.txt"), strings.Replace(string(usage), "66% used", "80% used", 1))
	has(t, w.cloud(1, "start", "--owner", "APP-1", "--repo", w.checkout, "--task", "x"), "20% of the weekly Claude allowance is left")
	// An answer without the week's figure must not read as room to spare.
	w.write(filepath.Join(w.said, "usage.txt"), "You are currently using your subscription to power your Claude Code usage\n")
	has(t, w.cloud(1, "start", "--owner", "APP-1", "--repo", w.checkout, "--task", "x"), "did not say how much")
	if w.asked() != "" {
		t.Error("a session was asked for")
	}
}

func TestSendsNothingFromARepositoryNotListed(t *testing.T) {
	w := setUp(t)
	example := settingstest.Example()
	example.Cloud = &settings.Cloud{Repos: []string{"example/beta"}}
	settingstest.Write(t, w.home, example)
	has(t, w.cloud(1, "start", "--owner", "APP-1", "--repo", w.checkout, "--task", "x"), "example/alpha is not in cloud.repos")
	if w.asked() != "" {
		t.Error("a session was asked for")
	}
}

func TestASessionThatWasNotCreatedHoldsNoSlot(t *testing.T) {
	w := setUp(t)
	w.write(filepath.Join(w.said, "created.txt"), "Error: Unable to create cloud session\n")
	has(t, w.cloud(1, "start", "--owner", "APP-1", "--repo", w.checkout, "--task", "x"), "claude created no session", "Unable to create cloud session")
	has(t, w.cloud(0), "sessions: 0 started")
}
