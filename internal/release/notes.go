package release

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// NotesDir holds one note file for each change.
const NotesDir = "release-notes/changes"

// Note is what one change's file says: what people will notice (or why they
// will notice nothing), and the line for the developer changelog.
type Note struct {
	Kind   string `json:"kind,omitempty"`
	Epic   string `json:"epic,omitempty"`
	Note   string `json:"note,omitempty"`
	Change string `json:"change,omitempty"`
	None   string `json:"none,omitempty"`
}

// kinds are the kinds of note, in the order a gathered text lists them.
var kinds = []struct{ name, label string }{
	{"feature", "New"}, {"improvement", "Better"}, {"fix", "Fixed"}, {"removal", "Removed"},
}

func kindNames() []string {
	var names []string
	for _, k := range kinds {
		names = append(names, k.name)
	}
	return names
}

func kindRank(name string) int { return slices.Index(kindNames(), name) }

func parseNote(data []byte) (Note, error) {
	var n Note
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&n); err != nil {
		return n, fmt.Errorf("not a note: %w", err)
	}
	if d.More() {
		return n, fmt.Errorf("more than one note")
	}
	n.Kind, n.Epic = strings.TrimSpace(n.Kind), strings.TrimSpace(n.Epic)
	n.Note, n.Change = strings.TrimSpace(n.Note), strings.TrimSpace(n.Change)
	n.None = strings.TrimSpace(n.None)
	switch {
	case n.None != "":
		if n.Kind != "" || n.Epic != "" || n.Note != "" {
			return n, fmt.Errorf(`"none" gives the reason for no player note, so it takes no "kind", "epic" or "note"`)
		}
	case kindRank(n.Kind) < 0:
		return n, fmt.Errorf(`"kind" must be one of %s, got %q`, strings.Join(kindNames(), ", "), n.Kind)
	case n.Epic == "" || n.Note == "":
		return n, fmt.Errorf(`a note needs "epic" and "note", or "none" with the reason for no note`)
	case strings.ContainsAny(n.Epic+n.Note, "\r\n"):
		return n, fmt.Errorf("a note is one line")
	}
	if strings.ContainsAny(n.Change, "\r\n") {
		return n, fmt.Errorf("a change note is one line")
	}
	return n, nil
}

// File is one note file as the commit holds it.
type File struct {
	Path string
	Note Note
	Err  error // why the file is not a note
}

func (r Repo) noteFiles(args ...string) ([]string, error) {
	out, err := r.git(append(args, "--", NotesDir)...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range lines(out) {
		if path.Ext(f) == ".json" {
			files = append(files, f)
		}
	}
	return files, nil
}

func (r Repo) read(paths []string) ([]File, error) {
	var files []File
	for _, p := range paths {
		data, err := r.git("show", r.rev()+":./"+p)
		if err != nil {
			return nil, err
		}
		n, err := parseNote([]byte(data))
		files = append(files, File{p, n, err})
	}
	return files, nil
}

// AllNotes reads every note file the commit holds.
func (r Repo) AllNotes() ([]File, error) {
	paths, err := r.noteFiles("-c", "core.quotePath=false", "ls-tree", "-r", "--name-only", r.rev())
	if err != nil {
		return nil, err
	}
	return r.read(paths)
}

// NotesSince reads the note files the commit has that since did not, or
// every note file when since is "".
func (r Repo) NotesSince(since string) ([]File, error) {
	if since == "" {
		return r.AllNotes()
	}
	paths, err := r.noteFiles("-c", "core.quotePath=false", "diff", "--name-only", "--no-renames", "--diff-filter=A", "--relative", since, r.rev())
	if err != nil {
		return nil, err
	}
	return r.read(paths)
}

// Change is what the commit's branch did since it left base: whether it changed
// anything, and whether it added a note file.
func (r Repo) Change(base string) (changed, noted bool, err error) {
	out, err := r.git("diff", "--name-only", "--relative", base+"..."+r.rev())
	if err != nil {
		return false, false, err
	}
	added, err := r.noteFiles("-c", "core.quotePath=false", "diff", "--name-only", "--no-renames", "--diff-filter=A", "--relative", base+"..."+r.rev())
	return out != "", len(added) > 0, err
}

// Gather writes the notes as one text, by epic, and counts the changes it
// names. A limit above 0 keeps whole lines and says how many changes it left
// out.
func Gather(files []File, limit int) (text string, count int, err error) {
	var notes []Note
	for _, f := range files {
		if f.Err != nil {
			return "", 0, fmt.Errorf("%s: %w", f.Path, f.Err)
		}
		if f.Note.None == "" {
			notes = append(notes, f.Note)
		}
	}
	if len(notes) == 0 {
		text = "No changes you would notice.\n"
		if limit > 0 && utf8.RuneCountInString(text) > limit {
			return "", 0, tooSmall(limit)
		}
		return text, 0, nil
	}
	slices.SortStableFunc(notes, func(a, b Note) int {
		return cmp.Or(cmp.Compare(a.Epic, b.Epic), cmp.Compare(kindRank(a.Kind), kindRank(b.Kind)))
	})
	var all []string
	// named[i] is how many changes the first i lines name.
	named := []int{0}
	epic, written := "", 0
	for _, n := range notes {
		if n.Epic != epic {
			if epic != "" {
				all, named = append(all, ""), append(named, written)
			}
			epic = n.Epic
			all, named = append(all, epic), append(named, written)
		}
		written++
		all, named = append(all, "- "+kinds[kindRank(n.Kind)].label+": "+n.Note), append(named, written)
	}
	text = strings.Join(all, "\n") + "\n"
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text, len(notes), nil
	}
	for i := len(all) - 1; i >= 0; i-- {
		// A heading or gap with no change under it says nothing.
		if i > 0 && named[i] == named[i-1] {
			continue
		}
		cut := strings.Join(append(slices.Clone(all[:i]), more(len(notes)-named[i])), "\n") + "\n"
		if utf8.RuneCountInString(cut) <= limit {
			return cut, len(notes), nil
		}
	}
	return "", 0, tooSmall(limit)
}

func more(n int) string {
	if n == 1 {
		return "And 1 more change."
	}
	return fmt.Sprintf("And %d more changes.", n)
}

func tooSmall(limit int) error {
	return fmt.Errorf("%d characters cannot hold the notes or even their count", limit)
}
