package ftrelease

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/ci"
	"github.com/kayis-rahman/ft-axi/internal/release"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	// searched bounds how far back a candidate is looked for, as each commit
	// costs reads of GitHub.
	searched = 100
	// listed bounds the changes without a note that one answer names: before the
	// first release that is the whole history.
	listed = 100
)

func candidate(ctx context.Context, hub *ci.Client, repo release.Repo, call *axi.Call, d *toon.Doc) error {
	checks, from, limit := call.Strings("check"), call.String("from"), call.Int("limit")
	switch {
	case len(checks) == 0:
		return axi.Usagef("name the checks a candidate must have passed, with --check")
	case strings.TrimSpace(from) == "":
		return axi.Usagef("--from is empty")
	case limit < 0:
		return axi.Usagef("--limit cannot be below 0")
	}
	for _, name := range checks {
		if strings.TrimSpace(name) == "" {
			return axi.Usagef("--check is empty")
		}
	}
	stores, err := stores(call)
	if err != nil {
		return err
	}
	if len(stores) == 0 {
		return axi.Usagef("a candidate is checked against the stores: give --stores and --app, or --ios-highest and --android-highest")
	}
	if err := repo.Whole(); err != nil {
		return err
	}
	if repo.Rev, err = repo.Commit(from); err != nil {
		return err
	}
	github := call.String("repo")
	if github == "" {
		address, err := repo.Origin()
		if github = ci.FromRemote(address); err != nil || github == "" {
			return axi.Usagef("the checkout has no GitHub origin").With("add --repo OWNER/NAME")
		}
	}
	if !ci.IsRepo(github) {
		return axi.Usagef("--repo %q is not OWNER/NAME", github)
	}

	since, err := repo.LastRelease()
	if err != nil {
		return err
	}
	commits, err := repo.Newest(since, searched)
	if err != nil {
		return err
	}
	chosen, newest := "", ""
	for i, commit := range commits {
		why, err := hub.NotPassed(ctx, github, commit, checks)
		if err != nil {
			return fmt.Errorf("the checks of %s on %s: %w", short(commit), github, err)
		}
		if why == "" {
			chosen = commit
			break
		}
		if i == 0 {
			newest = fmt.Sprintf("the newest, %s: %s", short(commit), why)
		}
	}
	if chosen == "" {
		reason := fmt.Sprintf("none of the last %d commits passed %s; %s", len(commits), strings.Join(checks, ", "), newest)
		if len(commits) == 0 {
			reason = "there is no commit since " + since + ", so nothing is new"
		}
		d.Field("candidate", "fail")
		d.List("reasons", reason)
		return errRefused
	}

	newestCommit := repo.Rev
	repo.Rev = chosen
	b, err := repo.Number()
	if err != nil {
		return err
	}
	// The reasons include every note file that is not one, so none stops the
	// answer below.
	reasons, err := repo.Check(b, "", stores)
	if err != nil {
		return err
	}
	files, err := repo.NotesSince(since)
	if err != nil {
		return err
	}
	text, state, count, err := draft(repo, b, files, limit)
	if err != nil {
		return err
	}
	unnoted, err := repo.Unnoted(since)
	if err != nil {
		return err
	}

	if len(reasons) == 0 {
		d.Field("candidate", "pass")
	} else {
		d.Field("candidate", "fail")
		d.List("reasons", reasons...)
	}
	d.Field("commit", chosen)
	if chosen != newestCommit {
		d.Field("newer_commits_not_passed", newest)
	}
	describe(d, b)
	if since == "" {
		d.Field("since", "the start: nothing is released")
	} else {
		d.Field("since", since)
	}
	d.Field("checks", strings.Join(checks, ", ")+" passed")
	var checked []string
	for _, s := range stores {
		checked = append(checked, s.Platform)
	}
	d.Field("stores_checked", strings.Join(checked, " and "))
	d.Field("noted_changes", count)
	d.Field("store_text", text)
	d.Field("store_text_state", state)
	var rows [][]any
	for _, c := range unnoted[:min(len(unnoted), listed)] {
		rows = append(rows, []any{c.Commit, c.Subject})
	}
	d.Field("changes_without_note", len(unnoted))
	d.Table("without_note", "none", []string{"commit", "subject"}, rows)
	if len(reasons) > 0 {
		return errRefused
	}
	return nil
}

func short(commit string) string { return commit[:min(len(commit), 7)] }

// draft writes the public text of the candidate's version for a person to
// approve, unless the commit already holds one or a person's own is in the way.
// It returns the file, what became of it and how many changes the notes name.
func draft(repo release.Repo, b release.Build, files []release.File, limit int) (file, state string, count int, err error) {
	file = path.Join(release.TextDir, b.Version.String()+".txt")
	text, count, gatherErr := release.Gather(files, limit)
	held, err := repo.Holds(file)
	switch {
	case err != nil:
		return "", "", 0, err
	case held:
		return file, "in the commit", count, nil
	case gatherErr != nil:
		return file, "not drafted: " + gatherErr.Error(), 0, nil
	}
	err = create(within(repo, file), text)
	if errors.Is(err, os.ErrExist) {
		old, err := os.ReadFile(within(repo, file))
		if err != nil {
			return "", "", 0, err
		}
		if string(old) != text {
			return file, "kept: the file there differs from the notes and is not in the commit", count, nil
		}
	} else if err != nil {
		return "", "", 0, err
	}
	return file, "drafted: not in the commit until it is approved and committed", count, nil
}
