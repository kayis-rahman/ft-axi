// The intent under test, from the approved release plan: one command picks the
// newest commit whose named checks passed, gathers the notes since the last
// release tag, drafts the public store text, lists the merged changes without
// their own note file, runs the store check and answers pass or fail with every
// reason, the same for the same commit and store figures. It uploads, tags and
// submits nothing. The check results are GitHub's own answers for this
// repository's commits on 29 December 2026; the store figures are the apps' own.
package ftrelease

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/ci"
	"github.com/kayis-rahman/ft-axi/internal/outside"
)

const (
	passed    = `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"success"}]}`
	cancelled = `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"cancelled"}]}`
	queued    = `{"total_count":1,"check_runs":[{"name":"test","status":"queued","conclusion":null}]}`
	noRuns    = `{"total_count":0,"check_runs":[]}`
	noStatus  = `{"state":"pending","statuses":[],"total_count":0}`
)

// hub answers gh's reads of each commit's checks; a commit it was not told of
// was never pushed, which GitHub answers as below.
type hub struct {
	runs     map[string]string
	statuses map[string]string
}

func (h hub) client() *ci.Client {
	return &ci.Client{Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "gh" || len(args) != 2 || args[0] != "api" {
			return nil, fmt.Errorf("ran %s %v", name, args)
		}
		path, ok := strings.CutPrefix(args[1], "repos/example/game/commits/")
		if !ok {
			return nil, fmt.Errorf("read %s", args[1])
		}
		sha, what, _ := strings.Cut(path, "/")
		if strings.HasPrefix(what, "status?") {
			if s, ok := h.statuses[sha]; ok {
				return []byte(s), nil
			}
			return []byte(noStatus), nil
		}
		if !strings.HasPrefix(what, "check-runs?check_name=test&") {
			return []byte(noRuns), nil
		}
		if r, ok := h.runs[sha]; ok {
			return []byte(r), nil
		}
		return nil, errors.New("gh: No commit found for SHA: " + sha + " (HTTP 422)")
	}}
}

func (a app) head() string {
	a.t.Helper()
	out, err := exec.Command("git", "-C", a.dir, "rev-parse", "HEAD").Output()
	if err != nil {
		a.t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func (a app) candidate(h hub, code int, args ...string) string {
	a.t.Helper()
	var out strings.Builder
	all := append([]string{"candidate", "--check", "test", "--root", a.dir}, args...)
	if got := command(context.Background(), h.client(), all, &out); got != code {
		a.t.Fatalf("%v exited %d, want %d; printed: %s", args, got, code, out.String())
	}
	return out.String()
}

func (a app) status() string {
	a.t.Helper()
	out, err := exec.Command("git", "-C", a.dir, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		a.t.Fatal(err)
	}
	return string(out)
}

func lacks(t *testing.T, out string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(out, u) {
			t.Errorf("%q in:\n%s", u, out)
		}
	}
}

// released is an app at version 1.0.0 with a GitHub origin, since which came a
// noted change, one without a note, and then two commits still unproven.
func released(t *testing.T) (a app, h hub, chosen string) {
	a = newApp(t)
	a.git("remote", "add", "origin", "git@github.com:example/game.git")
	a.git("tag", "v1.0.0")
	note(a, "bridge", "fix", "Levels", "The bridge no longer drops you.")
	a.commit("2026-12-28T09:00:00Z", "fix: hold the bridge")
	a.write("map.txt", "fog\n")
	a.commit("2026-12-28T10:00:00Z", "feat: draw fog")
	a.write("release-notes/changes/ci.json", `{"none": "Only the build scripts changed."}`)
	a.commit("2026-12-28T11:00:00Z", "chore: build scripts")
	chosen = a.head()
	note(a, "lesson", "fix", "Lessons", "The lesson trap is gone.")
	a.commit("2026-12-28T12:00:00Z", "fix: lesson trap")
	stopped := a.head()
	a.write("sound.txt", "chime\n")
	a.commit("2026-12-28T13:00:00Z", "fix: chime")
	return a, hub{runs: map[string]string{chosen: passed, stopped: cancelled, a.head(): queued}}, chosen
}

var figures = []string{"--ios-highest", "103", "--android-highest", "233"}

func TestTheCandidateIsTheNewestCommitWhoseChecksPassed(t *testing.T) {
	a, h, chosen := released(t)
	head := a.head()
	out := a.candidate(h, 0, figures...)
	has(t, out, "candidate: pass\n", "commit: "+chosen+"\n", "version: 1.0.1\nbuild: 26122811\n",
		"since: v1.0.0\n", "newer_commits_not_passed: \"the newest, "+head[:7]+": test is queued\"",
		"stores_checked: ios and android\n", "noted_changes: 1\n",
		"store_text: store/release-notes/1.0.1.txt\n", "drafted:",
		"changes_without_note: 1\n", "feat: draw fog")
	lacks(t, out, "hold the bridge", "build scripts", "lesson trap", "chime")
	// The draft holds the chosen commit's notes and not a newer one's.
	if got, want := a.read("store/release-notes/1.0.1.txt"), "Levels\n- Fixed: The bridge no longer drops you.\n"; got != want {
		t.Errorf("drafted %q, want %q", got, want)
	}
	// The same commit and figures give the same answer, and nothing but the
	// draft is left behind: no tag, commit or checkout.
	if again := a.candidate(h, 0, figures...); again != out {
		t.Errorf("a second run answered\n%s\nafter\n%s", again, out)
	}
	if got := a.status(); got != "?? store/release-notes/1.0.1.txt\n" || a.head() != head {
		t.Errorf("status %q at %s", got, a.head())
	}
	a.git("describe", "--tags", "--exact-match", "v1.0.0")
	if tags, _ := exec.Command("git", "-C", a.dir, "tag").Output(); string(tags) != "v1.0.0\n" {
		t.Errorf("tags %q", tags)
	}
}

func TestAFailedCandidateGivesEveryReason(t *testing.T) {
	a, h, _ := released(t)
	a.write("release-notes/changes/broken.json", `{"kind": "bug"}`)
	a.commit("2026-12-28T14:00:00Z", "fix: broken note")
	h.runs[a.head()] = passed
	a.git("tag", "v1.0.1", "v1.0.0")
	path := snapshot(t, listing("Google Play", outside.Versions{State: "read",
		Production: &outside.Version{Version: "1.1.0", Build: "26122899"}}))
	out := a.candidate(h, 1, "--stores", path, "--app", "Orchard")
	has(t, out, "candidate: fail\n", "reasons[",
		"build 26122814 is not above the android store's highest, 26122899",
		"is not above 1.1.0, released on the android store",
		"release-notes/changes/broken.json: ",
		"not drafted: release-notes/changes/broken.json", "feat: draw fog")
	if got := a.status(); got != "" {
		t.Errorf("status %q", got)
	}
}

func TestStoreTextAPersonApprovedOrEditedIsKept(t *testing.T) {
	a, h, _ := released(t)
	a.write("store/release-notes/1.0.1.txt", "Words being edited.\n")
	has(t, a.candidate(h, 0, figures...), "kept:")
	if got := a.read("store/release-notes/1.0.1.txt"); got != "Words being edited.\n" {
		t.Errorf("the edit became %q", got)
	}
	// Committing the approved words makes that commit the candidate, and the
	// commit of them is no change that needs a note.
	a.commit("2026-12-28T15:00:00Z", "docs: store text")
	h.runs[a.head()] = passed
	out := a.candidate(h, 0, figures...)
	has(t, out, "commit: "+a.head(), "store_text_state: in the commit\n")
	lacks(t, out, "docs: store text", "newer_commits_not_passed")
}

func TestNoCandidateWithoutAPassedCommit(t *testing.T) {
	a, h, chosen := released(t)
	head := a.head()
	// Skipped, failed by a commit status, never run and never pushed all fail.
	h.runs[chosen] = `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"skipped"}]}`
	out := a.candidate(h, 1, figures...)
	has(t, out, "candidate: fail\n", "none of the last 5 commits passed test; the newest, "+head[:7]+": test is queued")
	lacks(t, out, "commit: ")

	h.runs[head] = passed
	h.statuses = map[string]string{head: `{"state":"failure","total_count":1,"statuses":[{"context":"test","state":"failure"}]}`}
	has(t, a.candidate(h, 1, figures...), "test is failure and success")
	h.statuses, h.runs[head] = nil, noRuns
	has(t, a.candidate(h, 1, figures...), "test did not run")
	h.runs[head] = `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"skipped"}]}`
	has(t, a.candidate(h, 1, figures...), "test is skipped")
	h.runs[head] = passed
	has(t, a.candidate(h, 1, append(figures, "--check", "nightly")...), "nightly did not run")
	h.runs[head] = noRuns
	delete(h.runs, head)
	has(t, a.candidate(h, 1, figures...), "not on GitHub")

	a.git("tag", "v1.0.1")
	has(t, a.candidate(h, 1, figures...), "there is no commit since v1.0.1, so nothing is new")
}

func TestACandidateNeedsItsChecksAndStoreFigures(t *testing.T) {
	a, h, _ := released(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"candidate"}, "with --check"},
		{[]string{"candidate", "--check", "test"}, "checked against the stores"},
	} {
		var out strings.Builder
		if got := command(context.Background(), h.client(), append(c.args, "--root", a.dir), &out); got != 2 {
			t.Errorf("%v exited %d: %s", c.args, got, out.String())
		}
		has(t, out.String(), c.want)
	}
}

// A batch merged as one must not let one change's note cover the others.
func TestEachChangeOfAMergedBatchNeedsItsOwnNote(t *testing.T) {
	a := newApp(t)
	a.git("remote", "add", "origin", "https://github.com/example/game.git")
	a.git("checkout", "-q", "-b", "batch")
	note(a, "bridge", "fix", "Levels", "The bridge no longer drops you.")
	a.commit("2026-12-28T09:00:00Z", "fix: hold the bridge")
	a.write("map.txt", "fog\n")
	a.commit("2026-12-28T10:00:00Z", "feat: draw fog")
	a.git("checkout", "-q", "main")
	t.Setenv("GIT_COMMITTER_DATE", "2026-12-28T11:00:00Z")
	a.git("merge", "-q", "--no-ff", "-m", "merge the batch", "batch")
	// Nothing is released, so the list starts with the first commit.
	out := a.candidate(hub{runs: map[string]string{a.head(): passed}}, 0, figures...)
	has(t, out, "since: \"the start: nothing is released\"\n", "version: 1.0.0\n",
		"changes_without_note: 2\n", "feat: draw fog", "feat: first build")
	lacks(t, out, "hold the bridge", "merge the batch")
}
