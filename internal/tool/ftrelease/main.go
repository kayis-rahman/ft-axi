// Package ftrelease is `ft-axi release`, which gives an app's builds their
// version and build number, checks them before an upload, gathers the notes and
// prepares a candidate. It reads the app's checkout and the files it is given;
// candidate also reads GitHub's checks through gh, and only set-xcode-number
// reaches Apple, through asc.
package ftrelease

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/ci"
	"github.com/kayis-rahman/ft-axi/internal/release"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

var root = axi.Flag{Name: "root", Value: "<folder>", Def: ".", Help: "the app's checkout, where VERSION is"}

// The store figures check and candidate take.
var (
	iosHighest     = axi.Flag{Name: "ios-highest", Value: "<n>", Def: "", Help: "highest build number App Store Connect holds, 0 for none"}
	androidHighest = axi.Flag{Name: "android-highest", Value: "<n>", Def: "", Help: "highest version code Google Play holds, 0 for none"}
	snapshotFile   = axi.Flag{Name: "stores", Value: "<snapshot.json>", Def: "", Help: "read the stores' builds and released versions from the stores\n                       timer's snapshot"}
	appName        = axi.Flag{Name: "app", Value: "<name>", Def: "", Help: "the app's name in that snapshot"}
)

// Spec is the tool's command table. It has no old name.
var Spec = axi.Tool{
	Description: "Give an app's builds one version and build number on iOS and Android, check them before an upload, gather release notes and prepare a release candidate. Only set-xcode-number reaches a store.",
	Commands: []*axi.Command{
		{Name: "number", Summary: "print the version and build number of the commit checked out",
			Flags:    []axi.Flag{root},
			Examples: []string{"{} number"}},
		{Name: "stamp", Args: "[file...]", Max: -1,
			Summary: "write the version and number into export_presets.cfg and project.pbxproj files",
			Flags: []axi.Flag{root,
				{Name: "env", Value: "<file>", Def: "", Help: "also add RELEASE_VERSION and RELEASE_BUILD lines to this file,\n                       such as $GITHUB_ENV"}},
			Examples: []string{"{} stamp export_presets.cfg ios/Game.xcodeproj/project.pbxproj", `{} stamp --env "$GITHUB_ENV"`}},
		{Name: "check",
			Summary: "refuse a build number not above each store's highest, a released version and a\nchange without a note",
			Flags: []axi.Flag{root,
				{Name: "base", Value: "<ref>", Def: "", Help: "the branch a change is merged into: the change since it must add\n                       a note file"},
				iosHighest, androidHighest, snapshotFile, appName,
			},
			Examples: []string{"{} check --base origin/main", "{} check --ios-highest 103 --android-highest 233"}},
		{Name: "candidate",
			Summary: "pick the newest commit whose named checks passed, gather its notes, draft the\nstore text, list changes without a note and run the store check: pass or fail",
			Flags: []axi.Flag{root,
				{Name: "check", Value: "<name>", Def: []string(nil), Help: "a GitHub check the commit must have passed; give each its own\n                       --check"},
				{Name: "from", Value: "<ref>", Def: "HEAD", Help: "look from this commit back to the last release tag"},
				{Name: "repo", Value: "OWNER/NAME", Def: "", Help: "the GitHub repository (default: the origin of the checkout)"},
				iosHighest, androidHighest, snapshotFile, appName,
				{Name: "limit", Value: "<chars>", Def: 0, Help: "keep the drafted text within this many characters; Google Play\n                       takes 500"},
			},
			Examples: []string{"{} candidate --check test --stores snapshot.json --app Game", "{} candidate --check test --check nightly --ios-highest 103 --android-highest 233 --limit 500"}},
		{Name: "set-xcode-number",
			Summary: "set an Xcode Cloud product's next build number to the commit's, before its build\nis started",
			Flags: []axi.Flag{root,
				{Name: "product-id", Value: "<id>", Def: "", Help: "the Xcode Cloud product's ID"}},
			Examples: []string{"{} set-xcode-number --product-id <id>"}},
		{Name: "notes", Summary: "gather the change notes by epic",
			Flags: []axi.Flag{root,
				{Name: "since", Value: "<ref>", Def: "", Help: "the commit of the last upload or release: only notes added after\n                       it (default: the last release tag, or every note)"},
				{Name: "limit", Value: "<chars>", Def: 0, Help: "keep whole lines within this many characters; Google Play takes 500"},
				{Name: "out", Value: "<file>", Def: "", Help: "write the text to this file, replacing it"},
				{Name: "public", Def: false, Help: "write a draft of the public text to store/release-notes/<version>.txt\n                       for approval; a file already there is kept"},
			},
			Examples: []string{"{} notes --since v1.0.0-alpha.3 --out ios/TestFlight/WhatToTest.en-US.txt", "{} notes --limit 500", "{} notes --public"}},
	},
	Notes: `The build number is the commit's UTC time as YYMMDDHH. The version is the next patch after the
last vX.Y.Z tag, the next minor after a breaking change, or VERSION when that is higher or nothing
is released; a version tagged on any branch is stepped past. A change's note is a file release-notes/changes/<name>.json. docs/release.md has both.
candidate reads checks through the gh sign-in; it uploads, tags and submits nothing and signs in nowhere.
set-xcode-number needs asc and a web session its account's owner signed in; it never signs in.
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(command(context.Background(), ci.New(""), args, os.Stdout))
}

// errRefused is a candidate that failed: its answer is written all the same.
var errRefused = errors.New("refused")

func command(ctx context.Context, hub *ci.Client, args []string, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	repo := release.Repo{Dir: call.String("root")}
	actions := map[string]func(release.Repo, *axi.Call, *toon.Doc) error{
		"number": number, "stamp": stamp, "check": check, "notes": notes,
		"set-xcode-number": setXcodeNumber,
		"candidate":        func(r release.Repo, c *axi.Call, d *toon.Doc) error { return candidate(ctx, hub, r, c, d) },
	}
	var d toon.Doc
	exit := 0
	if err := actions[call.Command.Name](repo, call, &d); errors.Is(err, errRefused) {
		exit = 1
	} else if err != nil {
		if errors.Is(err, release.ErrShallow) {
			err = &axi.Error{Code: 1, Message: err.Error(), Help: []string{"Run `git fetch --unshallow --tags` in the checkout first"}}
		}
		return axi.Fail(out, err)
	}
	if _, err := io.WriteString(out, d.String()); err != nil {
		return 1
	}
	return exit
}

func describe(d *toon.Doc, b release.Build) {
	d.Field("version", b.Version.String())
	d.Field("build", b.Number)
}

func number(repo release.Repo, _ *axi.Call, d *toon.Doc) error {
	b, err := repo.Number()
	if err != nil {
		return err
	}
	describe(d, b)
	d.Field("commit", b.Commit)
	d.Field("committed", b.Committed.Format(time.RFC3339))
	d.Field("from", b.From)
	return nil
}

func setXcodeNumber(repo release.Repo, call *axi.Call, d *toon.Doc) error {
	product := call.String("product-id")
	if product == "" {
		return axi.Usagef("--product-id is required")
	}
	b, err := repo.Number()
	if err != nil {
		return err
	}
	previous, err := release.SetXcodeNumber(context.Background(), product, b.Number)
	if errors.Is(err, release.ErrCounterAbove) {
		return &axi.Error{Code: 1, Message: err.Error(), Help: []string{
			"A build may already have this commit's number. Build a newer commit: the counter cannot be lowered"}}
	}
	if err != nil {
		return err
	}
	describe(d, b)
	d.Field("commit", b.Commit)
	d.Field("previous_next_build", previous)
	d.Field("next_build", b.Number)
	d.Field("changed", previous != b.Number)
	return nil
}

// within is path as written from the app's checkout.
func within(repo release.Repo, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(repo.Dir, path)
}

func stamp(repo release.Repo, call *axi.Call, d *toon.Doc) error {
	env := call.String("env")
	if len(call.Args) == 0 && env == "" {
		return axi.Usagef("name the files to stamp, or --env")
	}
	b, err := repo.Number()
	if err != nil {
		return err
	}
	// Every file is read before any is written, so a refusal changes nothing.
	var files []release.Stamped
	for _, path := range call.Args {
		s, err := release.Stamp(within(repo, path), b)
		if errors.Is(err, release.ErrUnknownFile) {
			return axi.Usagef("%v", err)
		}
		if err != nil {
			return err
		}
		files = append(files, s)
	}
	var rows [][]any
	for i, s := range files {
		if err := s.Write(); err != nil {
			return err
		}
		rows = append(rows, []any{call.Args[i], s.Lines})
	}
	if env != "" {
		f, err := os.OpenFile(env, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(f, "RELEASE_VERSION=%s\nRELEASE_BUILD=%d\n", b.Version, b.Number)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
		rows = append(rows, []any{env, 2})
	}
	describe(d, b)
	d.Table("stamped", "", []string{"file", "lines"}, rows)
	return nil
}

func stores(call *axi.Call) ([]release.Store, error) {
	snapshot, app := call.String("stores"), call.String("app")
	var stores []release.Store
	if call.Given("stores") || call.Given("app") {
		if snapshot == "" || app == "" {
			return nil, axi.Usagef("--stores and --app go together, neither empty")
		}
		var err error
		if stores, err = release.Saved(snapshot, app); err != nil {
			return nil, err
		}
	}
	for _, platform := range []string{"ios", "android"} {
		name := platform + "-highest"
		// An empty value is a figure a script failed to read, not one to skip.
		if !call.Given(name) {
			continue
		}
		n, err := strconv.Atoi(call.String(name))
		if err != nil || n < 0 {
			return nil, axi.Usagef("--%s %q is not a build number", name, call.String(name))
		}
		found := false
		for i := range stores {
			if s := &stores[i]; s.Platform == platform {
				// A figure read just now may be newer than the saved one, never lower.
				s.Highest, s.Unknown, found = max(s.Highest, n), "", true
			}
		}
		if !found {
			stores = append(stores, release.Store{Platform: platform, Highest: n})
		}
	}
	return stores, nil
}

func check(repo release.Repo, call *axi.Call, d *toon.Doc) error {
	stores, err := stores(call)
	if err != nil {
		return err
	}
	if call.Given("base") && call.String("base") == "" {
		return axi.Usagef("--base is empty")
	}
	b, err := repo.Number()
	if err != nil {
		return err
	}
	problems, err := repo.Check(b, call.String("base"), stores)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return &axi.Error{Code: 1, Message: fmt.Sprintf("version %s build %d is refused", b.Version, b.Number), Help: problems}
	}
	describe(d, b)
	var checked []string
	for _, s := range stores {
		checked = append(checked, s.Platform)
	}
	if len(checked) == 0 {
		d.Field("stores", "not checked: no store figures given")
	} else {
		d.Field("stores", strings.Join(checked, " and ")+" checked")
	}
	if call.String("base") == "" {
		d.Field("change_note", "not checked: no --base")
	} else {
		d.Field("change_note", "present or nothing changed")
	}
	d.Field("check", "passed")
	return nil
}

func notes(repo release.Repo, call *axi.Call, d *toon.Doc) error {
	public, out, limit := call.Bool("public"), call.String("out"), call.Int("limit")
	switch {
	case public && out != "":
		return axi.Usagef("--public and --out name two files; give one")
	case limit < 0:
		return axi.Usagef("--limit cannot be below 0")
	case call.Given("since") && call.String("since") == "":
		return axi.Usagef("--since is empty")
	case call.Given("out") && out == "":
		return axi.Usagef("--out is empty")
	}
	if err := repo.Whole(); err != nil {
		return err
	}
	since := call.String("since")
	if since == "" {
		var err error
		if since, err = repo.LastRelease(); err != nil {
			return err
		}
	}
	files, err := repo.NotesSince(since)
	if err != nil {
		return err
	}
	text, count, err := release.Gather(files, limit)
	if err != nil {
		return err
	}
	if since == "" {
		d.Field("since", "the start: nothing is released")
	} else {
		d.Field("since", since)
	}
	d.Field("changes", count)
	switch {
	case public:
		b, err := repo.Number()
		if err != nil {
			return err
		}
		path := filepath.Join(release.TextDir, b.Version.String()+".txt")
		if err := create(within(repo, path), text); errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s is already there; it may be the approved text, so it is kept", path)
		} else if err != nil {
			return err
		}
		d.Field("written", path)
	case out != "":
		path := within(repo, out)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return err
		}
		d.Field("written", out)
	default:
		d.List("text", strings.Split(strings.TrimSuffix(text, "\n"), "\n")...)
	}
	return nil
}

func create(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}
