// Package fleetstats computes the fleet's token and review figures from the
// app's record views and the session logs on this computer. It reads
// only, and nothing it prints comes from a message or a log line's text.
package fleetstats

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

// Query is one read of the record. Name identifies it in errors.
type Query struct {
	Name string
	SQL  string
}

// Row is one row of an answer, keyed by column name.
type Row map[string]any

// Str gives a text column; a null is "".
func (r Row) Str(col string) string {
	s, _ := r[col].(string)
	return s
}

// Num gives a number column; a null is 0.
func (r Row) Num(col string) float64 {
	n, _ := r[col].(float64)
	return n
}

// Record answers queries over the record views.
type Record func(q Query, params ...string) ([]Row, error)

// AppRecord asks the app's own task command, the supported way to read the
// record; its database layout is private. The command writes the rows only
// to a file inside the working copy or the task's temporary folder, so
// scratch must be one of those. The file is removed again.
func AppRecord(command, scratch string) Record {
	return func(q Query, params ...string) ([]Row, error) {
		dir, err := os.MkdirTemp(scratch, "fm-stats-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		// The command refuses a relative path that leaves its working folder.
		out, err := filepath.Abs(filepath.Join(dir, "rows.jsonl"))
		if err != nil {
			return nil, err
		}
		args := []string{"sql", "--query", q.SQL, "--out", out}
		for _, p := range params {
			args = append(args, "--param", p)
		}
		said, err := exec.Command(command, args...).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("query %s: %s: %w: %s", q.Name, command, err, bytes.TrimSpace(said))
		}
		// A cut answer would give figures that look whole and are not.
		if bytes.Contains(said, []byte("engine_cut: true")) {
			return nil, fmt.Errorf("query %s: the record cut the answer short; use a shorter window", q.Name)
		}
		f, err := os.Open(out)
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("query %s: the record wrote no rows file", q.Name)
		}
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return ParseRows(bufio.NewScanner(f))
	}
}

// ParseRows reads one JSON object per line.
func ParseRows(sc *bufio.Scanner) ([]Row, error) {
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var rows []Row
	for n := 1; sc.Scan(); n++ {
		var r Row
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, errors.New("row " + strconv.Itoa(n) + " of the answer is not JSON")
		}
		rows = append(rows, r)
	}
	return rows, sc.Err()
}
