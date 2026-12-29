package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// Intent, from the captain's approved answer "Add the checks": a private-name
// check runs on their Macs before a crewmate pushes to the public repository,
// reads the list from a file on the Mac, cannot pass when that list is missing,
// and leaves outside contributors, who have no such setting, alone.

// publicClone is a clone of a repository the rules call public, with one pushed
// commit, and the rules whose list holds two names.
func publicClone(t *testing.T) (dir string, rules settings.Guard) {
	t.Helper()
	root := t.TempDir()
	// The developer's own git setup must not sign, hook or rename these commits.
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "A Contributor", "GIT_AUTHOR_EMAIL": "contributor@example.com",
		"GIT_COMMITTER_NAME": "A Contributor", "GIT_COMMITTER_EMAIL": "contributor@example.com",
	} {
		t.Setenv(k, v)
	}
	remote := filepath.Join(root, "example", "tool.git")
	dir = filepath.Join(root, "clone")
	run(t, root, "init", "-q", "--bare", "-b", "main", remote)
	run(t, root, "clone", "-q", remote, dir)
	commit(t, dir, "README.md", "a tool\n", "docs: start")
	run(t, dir, "push", "-q", "origin", "HEAD:main")
	list := filepath.Join(root, "private-names.txt")
	write(t, list, "# games\nMarigold\nKim's Studio Mac\n")
	return dir, settings.Guard{PrivateNames: &settings.PrivateNames{List: list, Repos: []string{"example/tool"}}}
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir, file, content, message string) {
	t.Helper()
	write(t, filepath.Join(dir, file), content)
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", message)
}

// remoteAddress is the address of the public repository publicClone cloned.
func remoteAddress(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// refused checks that the push is refused for the given place, and that the
// refusal does not repeat a listed name.
func refused(t *testing.T, dir, command string, rules settings.Guard, wants ...string) {
	t.Helper()
	got := Check(dir, command, false, rules)
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s: answer = %q, want a refusal naming %q", command, got, want)
		}
	}
	if low := strings.ToLower(got); strings.Contains(low, "marigold") || strings.Contains(low, "studio mac") {
		t.Errorf("%s: the refusal repeats a listed name: %q", command, got)
	}
}

func allowed(t *testing.T, dir, command string, rules settings.Guard) {
	t.Helper()
	if got := Check(dir, command, false, rules); got != "" {
		t.Errorf("%s: answer = %q, want it allowed", command, got)
	}
}

func TestRefusesAPushThatWouldPublishAName(t *testing.T) {
	for _, c := range []struct {
		name, file, content, message, want string
	}{
		{"added line", "notes.md", "one\nbuilt for marigold\n", "docs: notes", "notes.md:2 (list line 2)"},
		{"message", "notes.md", "one\n", "fix: what MARIGOLD needs", "message (list line 2)"},
		{"file name", "marigold-levels.json", "{}\n", "feat: levels", "***-levels.json (list line 2)"},
		{"typographic apostrophe", "notes.md", "runs on Kim’s Studio Mac\n", "docs: notes", "notes.md:1 (list line 3)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, rules := publicClone(t)
			commit(t, dir, c.file, c.content, c.message)
			refused(t, dir, "git push -u origin HEAD", rules, c.want)
		})
	}
}

// A name added and taken out again before the push is still in the history the
// push publishes.
func TestRefusesANameThatALaterCommitRemoves(t *testing.T) {
	dir, rules := publicClone(t)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	commit(t, dir, "notes.md", "a game\n", "docs: neutral")
	refused(t, dir, "git push", rules, "notes.md:1")
}

func TestReadsWhereAPushGoesAndWhatItSends(t *testing.T) {
	dir, rules := publicClone(t)
	run(t, dir, "switch", "-q", "-c", "work")
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "switch", "-q", "-c", "clean", "main")
	elsewhere := t.TempDir()
	for _, command := range []string{
		"git push origin work",
		"git push origin +work:topic 2>&1 | tail -3",
		"git push --all origin",
		"bash -c 'git push origin work'",
		"timeout 60 git push origin work",
		"git push origin clean:marigold-fix",
	} {
		refused(t, dir, command, rules, "list line 2")
	}
	refused(t, elsewhere, "git -C "+dir+" push origin work", rules, "list line 2")
	refused(t, elsewhere, "cd "+dir+" && git push origin work", rules, "list line 2")
	for _, command := range []string{
		"git push origin clean",
		"git push",
		"git push --dry-run origin work",
		"git push origin --delete marigold-fix",
		"git push origin :marigold-fix",
		"git log work",
	} {
		allowed(t, dir, command, rules)
	}
}

func TestRefusesANameInATag(t *testing.T) {
	dir, rules := publicClone(t)
	run(t, dir, "tag", "-a", "v1", "-m", "the Marigold release")
	for _, command := range []string{"git push origin v1", "git push --tags", "git push --follow-tags"} {
		refused(t, dir, command, rules, "tag message (list line 2)")
	}
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	refused(t, dir, "git push --follow-tags", rules, "notes.md:1")
}

// What a merge commit adds while resolving a conflict is in neither parent.
func TestRefusesANameAMergeAdds(t *testing.T) {
	dir, rules := publicClone(t)
	run(t, dir, "switch", "-q", "-c", "work")
	commit(t, dir, "README.md", "a small tool\n", "docs: small")
	run(t, dir, "switch", "-q", "-c", "other", "main")
	commit(t, dir, "README.md", "a quick tool\n", "docs: quick")
	if err := exec.Command("git", "-C", dir, "merge", "-q", "work").Run(); err == nil {
		t.Fatal("the merge was meant to conflict")
	}
	commit(t, dir, "README.md", "a tool for Marigold\n", "merge work")
	refused(t, dir, "git push origin HEAD", rules, "README.md:1")
}

// What the remote already has is public: it does not hold up later work.
func TestANameAlreadyOnTheRemoteIsNotReadAgain(t *testing.T) {
	dir, rules := publicClone(t)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", "origin", "HEAD:main")
	commit(t, dir, "more.md", "more\n", "docs: more")
	allowed(t, dir, "git push origin HEAD", rules)
}

// Intent, from the task "Allow ft-axi pushes that name the repository
// address": such a push is checked like one to the remote of that address,
// without weakening the check for any other destination.
func TestAPushByAddressSkipsOnlyWhatThatAddressHolds(t *testing.T) {
	dir, rules := publicClone(t)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", "origin", "HEAD:main")
	commit(t, dir, "more.md", "more\n", "docs: more")
	address := remoteAddress(t, dir)
	run(t, dir, "config", "url."+address+".insteadOf", "hub:example/tool")
	for _, to := range []string{address, strings.TrimSuffix(address, ".git"), "--repo=" + address} {
		allowed(t, dir, "git push "+to, rules)
	}
	allowed(t, dir, "git push "+address+" HEAD:main", rules)
	allowed(t, dir, "git push hub:example/tool HEAD", rules)

	// No remote fetches from this address, so nothing is known to be there.
	refused(t, dir, "git push "+filepath.Join(t.TempDir(), "example", "tool.git")+" HEAD", rules, "notes.md:1")

	commit(t, dir, "new.md", "Marigold\n", "docs: new")
	refused(t, dir, "git push "+address+" HEAD", rules, "new.md:1")
}

// git records a push in the remote's tracking branches wherever it went, so a
// remote that fetches from a public address and pushes to a private one holds
// private commits in them.
func TestARemoteThatPushesElsewhereVouchesForNoAddress(t *testing.T) {
	dir, rules := publicClone(t)
	public := remoteAddress(t, dir)
	private := filepath.Join(t.TempDir(), "owner", "private.git")
	run(t, dir, "init", "-q", "--bare", private)
	run(t, dir, "remote", "add", "both", public)
	run(t, dir, "remote", "set-url", "--push", "both", private)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", "both", "HEAD:main")
	refused(t, dir, "git push "+public+" HEAD", rules, "notes.md:1")
}

// Intent, from the task "Close two gaps in the private-name check on pushes": an
// address typed as a short url.insteadOf or pushInsteadOf alias is recognised
// as a listed repository.
func TestRefusesAPushByAShortAlias(t *testing.T) {
	for _, rewrite := range []string{"insteadOf", "pushInsteadOf"} {
		t.Run(rewrite, func(t *testing.T) {
			dir, rules := publicClone(t)
			public := remoteAddress(t, dir)
			run(t, dir, "config", "url."+public+"."+rewrite, "hub:t")
			commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
			refused(t, dir, "git push hub:t HEAD", rules, "notes.md:1")
			refused(t, dir, "git push --repo=hub:t", rules, "notes.md:1")
		})
	}
}

// What the public repository holds is still skipped by alias, and a
// pushInsteadOf that sends the alias elsewhere is followed there.
func TestAPushByAliasIsCheckedAgainstWhereItGoes(t *testing.T) {
	dir, rules := publicClone(t)
	public := remoteAddress(t, dir)
	run(t, dir, "config", "url."+public+".insteadOf", "hub:t")
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", "origin", "HEAD:main")
	commit(t, dir, "more.md", "more\n", "docs: more")
	allowed(t, dir, "git push hub:t HEAD", rules)

	private := filepath.Join(t.TempDir(), "owner", "private.git")
	run(t, dir, "config", "url."+private+".pushInsteadOf", "hub:t")
	allowed(t, dir, "git push hub:t HEAD", rules)
}

// Intent, from the same task: a push by name to a remote that fetches from one
// repository and pushes to a public one checks commits the fetch side already
// holds.
func TestAPushByNameReadsWhatOnlyItsFetchSideHolds(t *testing.T) {
	dir, rules := publicClone(t)
	public := remoteAddress(t, dir)
	private := filepath.Join(t.TempDir(), "owner", "private.git")
	run(t, dir, "init", "-q", "--bare", private)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", private, "HEAD:main")
	run(t, dir, "remote", "add", "both", private)
	run(t, dir, "remote", "set-url", "--push", "both", public)
	run(t, dir, "fetch", "-q", "both")
	refused(t, dir, "git push both HEAD", rules, "notes.md:1")
}

// Another remote of the address pushed to still vouches for what it holds, so a
// fetch-from-elsewhere remote does not re-read the public history.
func TestAPushByNameSkipsWhatItsPushAddressHolds(t *testing.T) {
	dir, rules := publicClone(t)
	public := remoteAddress(t, dir)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", "origin", "HEAD:main")
	run(t, dir, "remote", "add", "both", filepath.Join(t.TempDir(), "owner", "upstream.git"))
	run(t, dir, "remote", "set-url", "--push", "both", strings.TrimSuffix(public, ".git"))
	commit(t, dir, "more.md", "more\n", "docs: more")
	allowed(t, dir, "git push both HEAD", rules)
}

// What one of a remote's push addresses holds, another may not.
func TestAPushToSeveralAddressesSkipsNothing(t *testing.T) {
	dir, rules := publicClone(t)
	public := remoteAddress(t, dir)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", "origin", "HEAD:main")
	run(t, dir, "remote", "set-url", "--add", "--push", "origin", public)
	run(t, dir, "remote", "set-url", "--add", "--push", "origin", filepath.Join(t.TempDir(), "example", "tool.git"))
	refused(t, dir, "git push origin HEAD", rules, "notes.md:1")
}

// A commit only another remote holds, such as a private one, is not public.
func TestANameOnlyAnotherRemoteHoldsIsRead(t *testing.T) {
	dir, rules := publicClone(t)
	private := filepath.Join(t.TempDir(), "owner", "private.git")
	run(t, dir, "init", "-q", "--bare", private)
	run(t, dir, "remote", "add", "private", private)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	run(t, dir, "push", "-q", "private", "HEAD:main")
	refused(t, dir, "git push origin HEAD", rules, "notes.md:1")
	allowed(t, dir, "git push private HEAD", rules)
}

func TestRefusesAPublicPushItCannotCheck(t *testing.T) {
	dir, rules := publicClone(t)
	commit(t, dir, "notes.md", "a game\n", "docs: notes")
	allowed(t, dir, "git push origin HEAD", rules)
	refused(t, dir, `git push origin "$branch"`, rules, "plain words")
	refused(t, dir, "git commit -am more && git push", rules, "on its own")
	refused(t, dir, "git rebase main; git push", rules, "on its own")

	list := rules.PrivateNames.List
	write(t, list, "# none yet\n\n")
	refused(t, dir, "git push origin HEAD", rules, "holds no name")
	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	refused(t, dir, "git push origin HEAD", rules, "is missing")
}

// Outside contributors have no private_names section, and other repositories
// are none of the check's business, list or no list.
func TestLeavesOtherPushesAlone(t *testing.T) {
	dir, rules := publicClone(t)
	commit(t, dir, "notes.md", "Marigold\n", "docs: notes")
	allowed(t, dir, "git push origin HEAD", settings.Guard{})
	rules.PrivateNames.Repos = []string{"example/other"}
	rules.PrivateNames.List = filepath.Join(dir, "no-such-list")
	allowed(t, dir, "git push origin HEAD", rules)
}
