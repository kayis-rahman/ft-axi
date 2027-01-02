package cleanup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// sessionID is how Claude Code names a conversation.
var sessionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// history deletes the conversations that have rested for HistoryAge. A
// conversation is its transcript, <id>.jsonl, and the folder <id> beside it, and
// the two stay or go together: resuming it writes only some of its files.
func (r *run) history() error {
	projects, err := os.ReadDir(r.History)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(r.History)
	if err != nil {
		return err
	}
	use, err := r.Use()
	if err != nil {
		return err
	}
	cutoff := r.Now.Add(-r.HistoryAge)
	var errs []error
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		project := filepath.Join(root, p.Name())
		entries, err := os.ReadDir(project)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		conversations := map[string][]string{}
		var ids []string
		for _, e := range entries {
			// Only what is named as a conversation is one: anything else, the
			// memory folder of Claude's notes among it, stays however old.
			id, transcript := strings.CutSuffix(e.Name(), ".jsonl")
			if transcript == e.IsDir() || !sessionID.MatchString(id) {
				continue
			}
			if conversations[id] == nil {
				ids = append(ids, id)
			}
			conversations[id] = append(conversations[id], filepath.Join(project, e.Name()))
		}
		for _, id := range ids {
			errs = append(errs, r.conversation(conversations[id], use, cutoff))
		}
	}
	return errors.Join(errs...)
}

func (r *run) conversation(paths []string, use Use, cutoff time.Time) error {
	trees := make([]tree, len(paths))
	for i, path := range paths {
		t, err := scan(path, cutoff)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			r.Kept = append(r.Kept, fmt.Sprintf("%s: %v", path, err))
			return nil
		}
		// A video is never deleted, and there is no drive's Archive for it here.
		if t.recent || use.Holds(path) || len(t.videos) > 0 {
			return nil
		}
		trees[i] = t
	}
	for i, path := range paths {
		if err := r.delete("", "", Item{Path: path, Name: filepath.Base(path), Why: History}, trees[i]); err != nil {
			return err
		}
	}
	return nil
}
