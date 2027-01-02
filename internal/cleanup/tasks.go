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

type taskRow struct{ ID, Key, Status string }

func queryTasks(db, query string) ([]taskRow, error) {
	// sqlite3 would name a missing file in a less useful way.
	if _, err := os.Stat(db); err != nil {
		return nil, fmt.Errorf("the task record cannot be read: %w", err)
	}
	cmd := exec.Command("/usr/bin/sqlite3", "-readonly", "-json", "-cmd", ".timeout 5000", db, query)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("the task record cannot be read: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if len(out) == 0 {
		return nil, nil
	}
	var rows []taskRow
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("the task record cannot be read: %w", err)
	}
	return rows, nil
}

// TaskKeys reads each task's key by its id.
func TaskKeys(db string) (map[string]string, error) {
	rows, err := queryTasks(db, "select id, key from tasks")
	if err != nil {
		return nil, err
	}
	keys := map[string]string{}
	for _, r := range rows {
		keys[r.ID] = r.Key
	}
	return keys, nil
}

// Tasks reads, for each task's id and key in lower case, whether it is done or
// dropped. It only reads.
func Tasks(db string) (map[string]bool, error) {
	rows, err := queryTasks(db, "select id, key, status from tasks")
	if err != nil {
		return nil, err
	}
	finished := map[string]bool{}
	for _, r := range rows {
		done := r.Status == "done" || r.Status == "dropped"
		finished[strings.ToLower(r.ID)] = done
		if r.Key != "" {
			finished[strings.ToLower(r.Key)] = done
		}
	}
	return finished, nil
}
