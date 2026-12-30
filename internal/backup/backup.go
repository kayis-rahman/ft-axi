// Package backup makes a day's checked copy of an app's record on another
// drive: its databases through SQLite, its attachment folders file by file.
package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// What a copy holds, as paths within the source folder. Only these are read:
// the folder also holds secrets and sign-ins, which stay where they are.
var (
	Databases = []string{"firstmate.db", "knowledge/knowledge.db"}
	Folders   = []string{"attachments", "saved-card-files"}
)

const (
	// sqlite is macOS's own, so ft-axi carries no database driver.
	sqlite      = "/usr/bin/sqlite3"
	tmpPrefix   = ".tmp-"
	manifest    = "manifest.json"
	busyTimeout = ".timeout 30000"
)

// dayName is a finished copy's folder; pruning touches no other name.
var dayName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Job is where the record is and where its copies go.
type Job struct {
	Source string
	// Drive is the mount point of the drive that takes the copies, and Folder
	// where they go within it.
	Drive, Folder string
	Keep          int
	// Mounted refuses a Drive that is not a drive of its own; nil means
	// OwnDrive.
	Mounted func(drive, source string) error
}

// Dest is the folder that holds one folder for each day.
func (j Job) Dest() string { return filepath.Join(j.Drive, j.Folder) }

// Copy is one finished day.
type Copy struct {
	Path string `json:"-"`
	// Rows counts each table's rows in each database, as read from the view of
	// the source the copy was made from.
	Rows   map[string]map[string]int64 `json:"rows"`
	Files  int                         `json:"files"`
	Bytes  int64                       `json:"bytes"`
	Pruned []string                    `json:"-"`
}

// OwnDrive reports why drive cannot take copies of source: an unmounted drive
// leaves at most a plain folder on the disk the record is already on.
func OwnDrive(drive, source string) error {
	at, err := device(drive)
	if err != nil {
		return fmt.Errorf("the backup drive %s is not there: %w", drive, err)
	}
	above, err := device(filepath.Dir(drive))
	if err != nil {
		return err
	}
	record, err := device(source)
	if err != nil {
		return err
	}
	if at == above || at == record {
		return fmt.Errorf("the backup drive %s is not mounted: it is not a drive apart from the record's", drive)
	}
	return nil
}

func device(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("%s: no device number", path)
	}
	return uint64(st.Dev), nil
}

// Run makes the copy for the day called date and then drops the days past
// Keep. On any error no day is added, replaced or dropped, except that an
// error while dropping leaves the new day in place.
func (j Job) Run(date string) (Copy, error) {
	mounted := j.Mounted
	if mounted == nil {
		mounted = OwnDrive
	}
	if err := mounted(j.Drive, j.Source); err != nil {
		return Copy{}, err
	}
	dest := j.Dest()
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return Copy{}, err
	}
	// A link inside the drive must not lead the copy off it.
	on, err := device(dest)
	if err != nil {
		return Copy{}, err
	}
	drive, err := device(j.Drive)
	if err != nil {
		return Copy{}, err
	}
	if on != drive {
		return Copy{}, fmt.Errorf("%s is not on the backup drive %s", dest, j.Drive)
	}
	if err := sweep(dest); err != nil {
		return Copy{}, err
	}
	tmp, err := os.MkdirTemp(dest, tmpPrefix)
	if err != nil {
		return Copy{}, err
	}
	// After the rename there is nothing left here.
	defer os.RemoveAll(tmp)

	c := Copy{Path: filepath.Join(dest, date), Rows: map[string]map[string]int64{}}
	for _, name := range Databases {
		to := filepath.Join(tmp, name)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return Copy{}, err
		}
		rows, err := snapshot(filepath.Join(j.Source, name), to)
		if err == nil {
			err = check(to, rows)
		}
		if err != nil {
			return Copy{}, fmt.Errorf("%s: %w", name, err)
		}
		c.Rows[name] = rows
	}
	for _, name := range Folders {
		files, bytes, err := copyTree(filepath.Join(j.Source, name), filepath.Join(tmp, name))
		if err != nil {
			return Copy{}, fmt.Errorf("%s: %w", name, err)
		}
		c.Files, c.Bytes = c.Files+files, c.Bytes+bytes
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return Copy{}, err
	}
	if err := os.WriteFile(filepath.Join(tmp, manifest), data, 0o600); err != nil {
		return Copy{}, err
	}
	if err := publish(tmp, c.Path); err != nil {
		return Copy{}, err
	}
	c.Pruned, err = prune(dest, j.Keep)
	return c, err
}

// sweep removes what a killed run left half made.
func sweep(dest string) error {
	entries, err := os.ReadDir(dest)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tmpPrefix) {
			if err := os.RemoveAll(filepath.Join(dest, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// publish renames tmp to day, keeping a copy already there until the new one
// has its name.
func publish(tmp, day string) error {
	old := filepath.Join(filepath.Dir(day), tmpPrefix+"replaced")
	switch err := os.Rename(day, old); {
	case errors.Is(err, fs.ErrNotExist):
		return os.Rename(tmp, day)
	case err != nil:
		return err
	}
	if err := os.Rename(tmp, day); err != nil {
		return errors.Join(err, os.Rename(old, day))
	}
	return os.RemoveAll(old)
}

// Days are the finished copies in dest, oldest first.
func Days(dest string) ([]string, error) {
	entries, err := os.ReadDir(dest)
	if err != nil {
		return nil, err
	}
	var days []string
	for _, e := range entries {
		if e.IsDir() && dayName.MatchString(e.Name()) {
			days = append(days, e.Name())
		}
	}
	slices.Sort(days)
	return days, nil
}

// prune keeps the newest keep copies, counting copies rather than dates so that
// a run of failed days never leaves fewer.
func prune(dest string, keep int) ([]string, error) {
	days, err := Days(dest)
	if err != nil || len(days) <= keep {
		return nil, err
	}
	var pruned []string
	for _, day := range days[:len(days)-keep] {
		if err := os.RemoveAll(filepath.Join(dest, day)); err != nil {
			return pruned, err
		}
		pruned = append(pruned, day)
	}
	return pruned, nil
}

// quote makes s one argument of a sqlite3 dot command.
func quote(s string) (string, error) {
	if strings.ContainsAny(s, "\"\n\\") {
		return "", fmt.Errorf("a path with a quote, backslash or new line cannot be given to sqlite3: %q", s)
	}
	return `"` + s + `"`, nil
}

// snapshot copies the database from, which its app may be writing, and returns
// each table's row count. One read transaction covers the counts and SQLite's
// backup, so both see the same moment; a file copy would miss or tear what is
// still in the write-ahead log.
func snapshot(from, to string) (map[string]int64, error) {
	// sqlite3 would create a missing database and copy that.
	if _, err := os.Stat(from); err != nil {
		return nil, err
	}
	list := to + ".counts.sql"
	quotedList, err := quote(list)
	if err != nil {
		return nil, err
	}
	quotedTo, err := quote(to)
	if err != nil {
		return nil, err
	}
	// Not -readonly: that cannot open a write-ahead database whose app has
	// closed it and removed the shared memory file. query_only refuses writes.
	out, err := run(from, busyTimeout, "PRAGMA query_only=ON;", "BEGIN;",
		".once "+quotedList, countsQuery, ".read "+quotedList,
		".backup "+quotedTo, "COMMIT;")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(list); err != nil {
		return nil, err
	}
	return counts(out)
}

// countsQuery writes a count statement for each table. A virtual table holds no
// rows of its own; its shadow tables are counted.
const countsQuery = `SELECT 'SELECT ' || quote(name) || ', count(*) FROM "' || replace(name, '"', '""') || '";' FROM sqlite_schema WHERE type = 'table' AND sql NOT LIKE 'CREATE VIRTUAL%' ORDER BY name;`

// check refuses a stored copy that is damaged or holds other rows than the
// snapshot read.
func check(db string, want map[string]int64) error {
	// The copy comes out in write-ahead mode; one file restores more simply.
	if _, err := run(db, "PRAGMA journal_mode=DELETE;"); err != nil {
		return err
	}
	out, err := run(db, "PRAGMA integrity_check;")
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(out); got != "ok" {
		first, _, _ := strings.Cut(got, "\n")
		return fmt.Errorf("integrity check failed: %s", first)
	}
	list := db + ".counts.sql"
	quotedList, err := quote(list)
	if err != nil {
		return err
	}
	out, err = run(db, ".once "+quotedList, countsQuery, ".read "+quotedList)
	if err != nil {
		return err
	}
	if err := os.Remove(list); err != nil {
		return err
	}
	// macOS's sqlite3 leaves the shared memory file of the mode the copy came in.
	if err := os.Remove(db + "-shm"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	got, err := counts(out)
	if err != nil {
		return err
	}
	if !maps.Equal(got, want) {
		return fmt.Errorf("row counts differ from the snapshot's: copy %v, snapshot %v", got, want)
	}
	return nil
}

// run gives sqlite3 the lines on its input and returns what it prints. -bail
// makes the first failing line end it, so nothing after a failure runs.
func run(db string, lines ...string) (string, error) {
	cmd := exec.Command(sqlite, "-batch", "-bail", "-init", os.DevNull, db)
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("sqlite3: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// counts reads "table|rows" lines. A table's name may hold the separator, so
// the count is what follows the last one.
func counts(out string) (map[string]int64, error) {
	rows := map[string]int64{}
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		i := strings.LastIndexByte(line, '|')
		if i < 0 {
			return nil, fmt.Errorf("sqlite3 printed %q for a row count", line)
		}
		n, err := strconv.ParseInt(line[i+1:], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("sqlite3 printed %q for a row count", line)
		}
		rows[line[:i]] = n
	}
	return rows, nil
}

// copyTree copies the regular files under from. Links are left out, since one
// could lead to anything, a secret included. A folder or file that is not
// there, or goes while being read, is the app's doing and not a failure.
func copyTree(from, to string) (files int, bytes int64, err error) {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return 0, 0, err
	}
	err = filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		n, err := copyFile(path, target)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		files, bytes = files+1, bytes+n
		return nil
	})
	return files, bytes, err
}

func copyFile(from, to string) (int64, error) {
	in, err := os.Open(from)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	return n, errors.Join(err, out.Close())
}

// Date is now as a copy's folder name in zone.
func Date(now time.Time, zone *time.Location) string { return now.In(zone).Format(time.DateOnly) }
