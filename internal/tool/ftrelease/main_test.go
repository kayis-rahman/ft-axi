// The intent under test, from the approved plan: the same commit gives the same
// version and build number on iOS and Android, the number being the commit's UTC
// time as YYMMDDHH; the version follows the kinds of change as Infinitary's
// does; an upload is refused for a number not above each store's highest, a
// released version reused or a change without a note; and the notes are
// gathered by epic for testers and, as a draft, for the public. The store
// figures are the apps' own on 27 December 2026. From the hotfix numbering
// fix: a commit never gets a version tagged on any branch, while a commit on an
// older release line keeps its own number.
package ftrelease

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/ci"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/outside"
)

type app struct {
	t   *testing.T
	dir string
}

// newApp is a repository whose first commit holds VERSION 1.0.0, made at 21:00
// UTC on 27 December 2026, written in a zone two hours ahead.
func newApp(t *testing.T) app {
	t.Helper()
	invocation.Set(false, []string{"release"})
	t.Cleanup(func() { invocation.Set(false, nil) })
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "Test")
		t.Setenv("GIT_"+who+"_EMAIL", "test@example.com")
	}
	a := app{t, t.TempDir()}
	a.git("init", "-q", "-b", "main")
	a.write("VERSION", "1.0.0\n")
	a.commit("2026-12-27T23:00:00+02:00", "feat: first build")
	return a
}

func (a app) git(args ...string) {
	a.t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", a.dir}, args...)...).CombinedOutput(); err != nil {
		a.t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func (a app) write(path, text string) {
	a.t.Helper()
	full := filepath.Join(a.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a app) read(path string) string {
	a.t.Helper()
	data, err := os.ReadFile(filepath.Join(a.dir, path))
	if err != nil {
		a.t.Fatal(err)
	}
	return string(data)
}

func (a app) commit(when string, message ...string) {
	a.t.Helper()
	a.t.Setenv("GIT_COMMITTER_DATE", when)
	a.git("add", "-A")
	args := []string{"commit", "-q", "--allow-empty"}
	for _, m := range message {
		args = append(args, "-m", m)
	}
	a.git(args...)
}

func (a app) run(code int, args ...string) string {
	a.t.Helper()
	var out strings.Builder
	if got := command(context.Background(), ci.New(""), append(args, "--root", a.dir), &out); got != code {
		a.t.Fatalf("%v exited %d, want %d; printed: %s", args, got, code, out.String())
	}
	return out.String()
}

func has(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestTheBuildNumberIsTheCommitsUTCHourAndTheFirstVersionIsVERSION(t *testing.T) {
	a := newApp(t)
	has(t, a.run(0, "number"), "version: 1.0.0\nbuild: 26122721\n", `committed: "2026-12-27T21:00:00Z"`)
}

func TestTheVersionFollowsTheChangesSinceTheLastRelease(t *testing.T) {
	a := newApp(t)
	a.git("tag", "v1.0.0")
	has(t, a.run(0, "number"), "version: 1.0.0\n")

	a.commit("2026-12-28T09:00:00Z", "feat: a new world")
	// A tester tag names an upload, not a release.
	a.git("tag", "v1.0.1-alpha.3")
	has(t, a.run(0, "number"), "version: 1.0.1\nbuild: 26122809\n")

	a.commit("2026-12-29T09:00:00Z", "feat(save)!: new save format")
	a.commit("2026-12-29T10:00:00Z", "fix: a typo")
	has(t, a.run(0, "number"), "version: 1.1.0\n")

	a.git("tag", "v1.1.0")
	a.commit("2026-12-30T09:00:00Z", "chore: drop the old save", "BREAKING CHANGE: saves from 1.0 no longer load")
	has(t, a.run(0, "number"), "version: 1.2.0\n")

	a.write("VERSION", "2.0.0\n")
	a.commit("2026-12-30T10:00:00Z", "chore: version two")
	has(t, a.run(0, "number"), "version: 2.0.0\n")
}

func TestAShallowCheckoutIsRefusedAsItsVersionWouldBeWrong(t *testing.T) {
	a := newApp(t)
	a.git("tag", "v1.0.0")
	a.commit("2026-12-28T09:00:00Z", "fix: one")
	shallow := app{t, t.TempDir()}
	a.git("clone", "-q", "--depth", "1", "file://"+a.dir, shallow.dir)
	for _, action := range []string{"number", "notes"} {
		has(t, shallow.run(1, action), "shallow", "git fetch --unshallow --tags")
	}
}

// Both platforms of one commit, and every target and preset, get one pair.
func TestStampWritesOnePairIntoGodotAndXcodeFiles(t *testing.T) {
	a := newApp(t)
	const presets = `[preset.0.options]

application/short_version="0.9"
application/version="103"

[preset.1.options]

version/code=233
version/name="1.0.0-nightly"
`
	const project = `		buildSettings = {
				CURRENT_PROJECT_VERSION = 1;
				MARKETING_VERSION = 0.9;
				PRODUCT_NAME = Game;
		};
		buildSettings = {
				CURRENT_PROJECT_VERSION = 1;
				MARKETING_VERSION = 0.9;
				PRODUCT_NAME = Widget;
		};
`
	a.write("export_presets.cfg", presets)
	a.write("ios/Game.xcodeproj/project.pbxproj", project)
	a.write("env", "CI=true\n")
	has(t, a.run(0, "stamp", "export_presets.cfg", "ios/Game.xcodeproj/project.pbxproj", "--env", filepath.Join(a.dir, "env")),
		"version: 1.0.0\nbuild: 26122721\n")

	for path, want := range map[string]string{
		"export_presets.cfg": strings.NewReplacer(
			`short_version="0.9"`, `short_version="1.0.0"`, `application/version="103"`, `application/version="26122721"`,
			"version/code=233", "version/code=26122721", `"1.0.0-nightly"`, `"1.0.0"`).Replace(presets),
		"ios/Game.xcodeproj/project.pbxproj": strings.NewReplacer(
			"VERSION = 1;", "VERSION = 26122721;", "VERSION = 0.9;", "VERSION = 1.0.0;").Replace(project),
		"env": "CI=true\nRELEASE_VERSION=1.0.0\nRELEASE_BUILD=26122721\n",
	} {
		if got := a.read(path); got != want {
			t.Errorf("%s is:\n%swant:\n%s", path, got, want)
		}
	}
}

func TestStampChangesNothingWhenAFileCannotBeStampedWhole(t *testing.T) {
	a := newApp(t)
	const good = "version/code=233\nversion/name=\"1.0\"\n"
	a.write("export_presets.cfg", good)
	a.write("half/export_presets.cfg", "version/code=233\n")
	a.write("Info.plist", "")
	has(t, a.run(1, "stamp", "export_presets.cfg", "half/export_presets.cfg"), "no version/name")
	has(t, a.run(2, "stamp", "export_presets.cfg", "Info.plist"), "only export_presets.cfg and project.pbxproj")
	if got := a.read("export_presets.cfg"); got != good {
		t.Errorf("a refused stamp wrote:\n%s", got)
	}
}

func TestCheckRefusesANumberNotAboveEachStoresHighest(t *testing.T) {
	a := newApp(t)
	has(t, a.run(0, "check", "--ios-highest", "103", "--android-highest", "233"), "stores: ios and android checked", "check: passed")
	out := a.run(1, "check", "--ios-highest", "26122721", "--android-highest", "26122722")
	has(t, out, "build 26122721 is not above the ios store's highest, 26122721",
		"build 26122721 is not above the android store's highest, 26122722")
	// A figure a script failed to read must not count as not asked for.
	a.run(2, "check", "--android-highest", "")
}

// snapshot writes what the stores timer saves for Orchard.
func snapshot(t *testing.T, listings ...outside.Listing) string {
	t.Helper()
	data, err := json.Marshal(outside.Snapshot{SavedAt: "2026-12-27T21:34:00Z", Stores: listings})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func listing(store string, v outside.Versions) outside.Listing {
	l := outside.Listing{Versions: &v}
	l.App, l.Store = "Orchard", store
	return l
}

func TestCheckReadsTheStoresSnapshotAndRefusesWhatItCannotTell(t *testing.T) {
	a := newApp(t)
	appStore := listing("App Store", outside.Versions{State: "read",
		Nightly: &outside.Version{Version: "1.0.0", Build: "103"}, Production: &outside.Version{Version: "1.0", Build: "90"}})
	play := listing("Google Play", outside.Versions{State: "pending"})
	path := snapshot(t, appStore, play)
	// Version 1.0.0 is the store's released 1.0.
	out := a.run(1, "check", "--stores", path, "--app", "Orchard")
	has(t, out, "version 1.0.0 is not above 1.0, released on the ios store",
		"the highest android build is unknown, as its versions are pending; give --android-highest")

	a.write("VERSION", "1.0.1\n")
	a.commit("2026-12-27T22:00:00Z", "chore: version")
	has(t, a.run(0, "check", "--stores", path, "--app", "Orchard", "--android-highest", "233"), "stores: ios and android checked")

	appStore.Versions.Nightly.Build = "26122722"
	// A figure given by hand never lowers the saved one.
	has(t, a.run(1, "check", "--stores", snapshot(t, appStore), "--app", "Orchard", "--ios-highest", "103"),
		"not above the ios store's highest, 26122722")
	a.run(1, "check", "--stores", path, "--app", "Lantern")
}

func TestCheckRefusesAReleasedVersionReused(t *testing.T) {
	a := newApp(t)
	// A commit that carries a release tag is that version, so building it again reuses it.
	a.git("tag", "v1.0.0")
	has(t, a.run(1, "check"), "version 1.0.0 is already released, as tag v1.0.0")
}

// hotfix releases each version from its own commit of a branch that main never
// merges, leaving main checked out.
func (a app) hotfix(branch string, versions ...string) {
	a.t.Helper()
	a.git("switch", "-q", "-c", branch)
	for _, v := range versions {
		a.commit("2026-12-28T12:00:00Z", "fix: hot")
		a.git("tag", "v"+v)
	}
	a.git("switch", "-q", "main")
}

func TestMainStepsPastTheVersionsHotfixesUsed(t *testing.T) {
	a := newApp(t)
	a.git("tag", "v1.0.0")
	a.hotfix("release/1.0", "1.0.1", "1.0.2")
	a.commit("2026-12-28T13:00:00Z", "fix: on main")
	has(t, a.run(0, "number"), "version: 1.0.3\n")
	has(t, a.run(0, "check"), "check: passed")
}

func TestABreakingChangeStepsToAMinorNoOtherBranchReleased(t *testing.T) {
	a := newApp(t)
	a.git("tag", "v1.0.0")
	a.hotfix("release/1.1", "1.1.0")
	a.commit("2026-12-28T13:00:00Z", "feat!: new save format")
	has(t, a.run(0, "number"), "version: 1.2.0\n")
}

func TestAVERSIONAnotherBranchReleasedIsSteppedPast(t *testing.T) {
	a := newApp(t)
	a.hotfix("other", "1.0.0")
	has(t, a.run(0, "number"), "version: 1.0.1\n")

	a.git("tag", "v1.0.1")
	a.hotfix("next-major", "2.0.0")
	a.write("VERSION", "2.0.0\n")
	a.commit("2026-12-28T13:00:00Z", "chore: version two")
	has(t, a.run(0, "number"), "version: 2.0.1\n")
}

func TestAnOlderReleaseLineKeepsItsOwnNumber(t *testing.T) {
	a := newApp(t)
	a.git("tag", "v1.0.0")
	a.git("branch", "release/1.0")
	a.commit("2026-12-28T09:00:00Z", "feat!: new save format")
	a.git("tag", "v1.1.0")
	a.git("switch", "-q", "release/1.0")
	a.commit("2026-12-28T13:00:00Z", "fix: hot")
	has(t, a.run(0, "number"), "version: 1.0.1\n")
}

func TestCheckRefusesAChangeWithoutANote(t *testing.T) {
	a := newApp(t)
	a.git("switch", "-q", "-c", "change")
	has(t, a.run(0, "check", "--base", "main"), "check: passed")
	a.write("game.gd", "extends Node\n")
	a.commit("2026-12-28T09:00:00Z", "fix: the bridge")
	has(t, a.run(1, "check", "--base", "main"), "adds no note file under release-notes/changes/")

	a.write("release-notes/changes/bridge.json", `{"kind": "bug", "epic": "Levels", "note": "The bridge holds."}`)
	a.commit("2026-12-28T10:00:00Z", "docs: note")
	has(t, a.run(1, "check", "--base", "main"), "release-notes/changes/bridge.json", `must be one of feature, improvement, fix, removal`)

	a.write("release-notes/changes/bridge.json", `{"none": "Only the tests changed."}`)
	a.commit("2026-12-28T11:00:00Z", "docs: note")
	has(t, a.run(0, "check", "--base", "main"), "check: passed")
}

func note(a app, name, kind, epic, text string) {
	a.write("release-notes/changes/"+name+".json", `{"kind": "`+kind+`", "epic": "`+epic+`", "note": "`+text+`"}`)
}

func TestANoteFileWithAChangeNoteIsAcceptedAndGatheredForPlayers(t *testing.T) {
	a := newApp(t)
	a.git("switch", "-q", "-c", "change")
	a.write("release-notes/changes/bridge.json", `{"kind": "fix", "epic": "Levels", "note": "The bridge holds.", "change": "Stop the bridge dropping players."}`)
	a.write("release-notes/changes/ci.json", `{"none": "Only the build scripts changed.", "change": "Build from one script."}`)
	a.commit("2026-12-28T09:00:00Z", "fix: the bridge")

	has(t, a.run(0, "check", "--base", "main"), "check: passed")
	a.run(0, "notes", "--out", "notes.txt")
	if got, want := a.read("notes.txt"), "Levels\n- Fixed: The bridge holds.\n"; got != want {
		t.Errorf("notes:\n%swant:\n%s", got, want)
	}
}

func TestNotesAreGatheredByEpicSinceTheLastUploadOrRelease(t *testing.T) {
	a := newApp(t)
	note(a, "first", "feature", "Levels", "Three worlds.")
	a.commit("2026-12-27T21:10:00Z", "feat: worlds")
	a.git("tag", "v1.0.0")
	note(a, "bridge", "fix", "Levels", "The bridge holds.")
	note(a, "music", "feature", "Sound", "Each world has music.")
	a.commit("2026-12-28T09:00:00Z", "feat: music")
	a.git("tag", "v1.0.1-alpha.1")
	note(a, "jump", "feature", "Levels", "A double jump.")
	a.write("release-notes/changes/ci.json", `{"none": "Build scripts."}`)
	a.commit("2026-12-29T09:00:00Z", "feat: jump")

	a.run(0, "notes", "--out", "ios/TestFlight/WhatToTest.en-US.txt")
	if got, want := a.read("ios/TestFlight/WhatToTest.en-US.txt"),
		"Levels\n- New: A double jump.\n- Fixed: The bridge holds.\n\nSound\n- New: Each world has music.\n"; got != want {
		t.Errorf("since the release:\n%swant:\n%s", got, want)
	}
	a.run(0, "notes", "--since", "v1.0.1-alpha.1", "--out", "tester.txt")
	if got, want := a.read("tester.txt"), "Levels\n- New: A double jump.\n"; got != want {
		t.Errorf("since the upload:\n%swant:\n%s", got, want)
	}
	// 50 characters hold the first change and the count of the other two.
	a.run(0, "notes", "--limit", "50", "--out", "play.txt")
	if got, want := a.read("play.txt"), "Levels\n- New: A double jump.\nAnd 2 more changes.\n"; got != want {
		t.Errorf("limited:\n%swant:\n%s", got, want)
	}

	has(t, a.run(0, "notes", "--public"), `written: store/release-notes/1.0.1.txt`)
	a.write("store/release-notes/1.0.1.txt", "Approved words.\n")
	has(t, a.run(1, "notes", "--public"), "is already there")
	if got := a.read("store/release-notes/1.0.1.txt"); got != "Approved words.\n" {
		t.Errorf("the approved text became %q", got)
	}
}

// Stated need: `check --stores` reads a Google Play released version written as
// a release name, and still refuses a version not above it. The names and their
// version codes are two apps' own production releases on 28 December 2026.
func TestCheckReadsAGooglePlayReleaseNameAsItsVersion(t *testing.T) {
	for _, name := range []struct{ version, build string }{
		{"72 (1.0.0-nightly.7e92be92d2ce)", "72"},
		{"1028 (1.0.0-alpha.7)", "1028"},
	} {
		a := newApp(t)
		path := snapshot(t, listing("Google Play", outside.Versions{State: "read",
			Production: &outside.Version{Version: name.version, Build: name.build}}))
		has(t, a.run(1, "check", "--stores", path, "--app", "Orchard"),
			"version 1.0.0 is not above "+name.version+", released on the android store")

		a.write("VERSION", "1.0.1\n")
		a.commit("2026-12-27T22:00:00Z", "chore: version")
		has(t, a.run(0, "check", "--stores", path, "--app", "Orchard"), "stores: android checked", "check: passed")
	}
}
