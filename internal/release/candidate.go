package release

import (
	"path"
	"strconv"
	"strings"
)

// TextDir holds the public store text of each version, as a person approves it.
const TextDir = "store/release-notes"

// Commit resolves ref to a commit.
func (r Repo) Commit(ref string) (string, error) {
	return r.git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

// Origin is the origin remote's address.
func (r Repo) Origin() (string, error) { return r.git("remote", "get-url", "origin") }

// Holds reports whether the commit has a file at path, written from Dir.
func (r Repo) Holds(path string) (bool, error) {
	out, err := r.git("ls-tree", "--name-only", r.rev(), "--", path)
	return out != "", err
}

func (r Repo) span(since string) string {
	if since == "" {
		return r.rev()
	}
	return since + ".." + r.rev()
}

// Newest lists up to limit commits after since on the first-parent line, the
// newest first. Only those were ever the head of the branch, so only they have
// checks run on them as they stand.
func (r Repo) Newest(since string, limit int) ([]string, error) {
	out, err := r.git("rev-list", "--first-parent", "-n", strconv.Itoa(limit), "--end-of-options", r.span(since))
	return lines(out), err
}

// Change is one commit that added no note file of its own.
type Change struct{ Commit, Subject string }

// Unnoted lists the changes after since that touched the app and added no note
// file, newest first. Each commit but a merge counts as a change, so one note
// in a merged batch does not cover the rest. A commit of only store text is
// the release's own preparation and needs none.
func (r Repo) Unnoted(since string) ([]Change, error) {
	out, err := r.git("-c", "core.quotePath=false", "-c", "log.showRoot=true", "log", "--no-merges", "--no-renames",
		"--name-status", "--relative", "--format=%x00%h %s", "--end-of-options", r.span(since))
	if err != nil {
		return nil, err
	}
	var unnoted []Change
	for _, entry := range strings.Split(out, "\x00") {
		files := lines(strings.Trim(entry, "\n"))
		if len(files) == 0 {
			continue
		}
		touched, noted := false, false
		for _, line := range files[1:] {
			status, file, ok := strings.Cut(line, "\t")
			if !ok {
				continue
			}
			if status == "A" && path.Dir(file) == NotesDir && path.Ext(file) == ".json" {
				noted = true
			}
			touched = touched || !strings.HasPrefix(file, TextDir+"/")
		}
		if touched && !noted {
			commit, subject, _ := strings.Cut(files[0], " ")
			unnoted = append(unnoted, Change{commit, subject})
		}
	}
	return unnoted, nil
}
