package cleanup

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// TaskRecord is where the Infinitary app keeps its tasks on the computer that
// holds the record.
func TaskRecord(home string) string {
	return filepath.Join(home, "Library", "Application Support", "infinitary", "firstmate.db")
}

// FinishedTasks reads the ids and keys of tasks that are done or dropped, lower
// case. It only reads.
func FinishedTasks(db string) (map[string]bool, error) {
	// sqlite3 would name a missing file in a less useful way.
	if _, err := os.Stat(db); err != nil {
		return nil, fmt.Errorf("the task record cannot be read: %w", err)
	}
	cmd := exec.Command("/usr/bin/sqlite3", "-readonly", "-json", "-cmd", ".timeout 5000", db,
		"select id, key from tasks where status in ('done', 'dropped')")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("the task record cannot be read: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	done := map[string]bool{}
	if len(out) == 0 {
		return done, nil
	}
	var rows []struct{ ID, Key string }
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("the task record cannot be read: %w", err)
	}
	for _, r := range rows {
		done[strings.ToLower(r.ID)] = true
		if r.Key != "" {
			done[strings.ToLower(r.Key)] = true
		}
	}
	return done, nil
}
