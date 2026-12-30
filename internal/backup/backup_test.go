// The intent under test, as asked for the daily record copy: the databases are
// copied through SQLite while the app writes them, with attachments and saved
// card files and no secrets; each day is built aside, checked for integrity and
// row counts, then given its name; old days go only after a new one passes; a
// missing drive fails and nothing lands on the record's own disk; keep 7 days.
package backup

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/backup/backuptest"
)

// job copies a fresh record to a folder that stands for the drive.
func job(t *testing.T) Job {
	t.Helper()
	source := t.TempDir()
	backuptest.Record(t, source)
	return Job{Source: source, Drive: t.TempDir(), Folder: "Backups/example", Keep: 7,
		Mounted: func(string, string) error { return nil }}
}

// under lists the files in dir.
func under(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files = append(files, rel)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestADayHoldsTheRecordAndNoSecrets(t *testing.T) {
	j := job(t)
	c, err := j.Run("2026-03-04")
	if err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(j.Drive, "Backups/example/2026-03-04")
	want := []string{"attachments/card-1/picture.png", "firstmate.db", "knowledge/knowledge.db", "manifest.json", "saved-card-files/notes.txt"}
	if got := under(t, day); !slices.Equal(got, want) {
		t.Errorf("the day holds %q, want %q", got, want)
	}
	got := backuptest.SQL(t, filepath.Join(day, "firstmate.db"), "SELECT count(*) FROM tasks; SELECT count(*) FROM messages;")
	if got != "2\n4\n" {
		t.Errorf("stored tasks and messages: %q, want 2 and 4", got)
	}
	var m Copy
	data, err := os.ReadFile(filepath.Join(day, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Rows["firstmate.db"]["messages"] != 4 || m.Rows["knowledge/knowledge.db"]["notes"] != 1 || m.Files != 2 || m.Bytes != 9 || c.Path != day {
		t.Errorf("manifest %+v at %s", m, c.Path)
	}
	if left, _ := filepath.Glob(filepath.Join(j.Dest(), ".*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// A clean close can leave a write-ahead database without its side files, which
// is what a copy made while the app is shut reads.
func TestAShutAppsRecordIsCopied(t *testing.T) {
	j := job(t)
	db := filepath.Join(j.Source, "knowledge", "knowledge.db")
	for _, side := range []string{db + "-wal", db + "-shm"} {
		if err := os.Remove(side); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if _, err := j.Run("2026-03-04"); err != nil {
		t.Fatal(err)
	}
}

func days(t *testing.T, j Job) []string {
	t.Helper()
	got, err := Days(j.Dest())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestOnlyTheNewestSevenDaysStay(t *testing.T) {
	j := job(t)
	for _, name := range []string{"2026-02-01", "2026-02-02", "2026-02-03", "2026-02-04", "2026-02-05", "2026-02-06", "2026-02-07", "2026-02-08"} {
		backuptest.Write(t, j.Dest(), name+"/firstmate.db", "an older copy")
	}
	backuptest.Write(t, j.Dest(), "keep-me/file", "not a day")
	backuptest.Write(t, j.Dest(), ".tmp-killed/firstmate.db", "half made")
	if _, err := j.Run("2026-03-04"); err != nil {
		t.Fatal(err)
	}
	want := []string{"2026-02-03", "2026-02-04", "2026-02-05", "2026-02-06", "2026-02-07", "2026-02-08", "2026-03-04"}
	if got := days(t, j); !slices.Equal(got, want) {
		t.Errorf("days %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(j.Dest(), "keep-me/file")); err != nil {
		t.Errorf("a folder that is no day went: %v", err)
	}
	if _, err := os.Stat(filepath.Join(j.Dest(), ".tmp-killed")); !os.IsNotExist(err) {
		t.Errorf("a killed run's folder stayed: %v", err)
	}
}

// A second copy on one day takes the first one's place.
func TestACopyMadeAgainReplacesTheDay(t *testing.T) {
	j := job(t)
	backuptest.Write(t, j.Dest(), "2026-03-04/stale", "the first copy")
	if _, err := j.Run("2026-03-04"); err != nil {
		t.Fatal(err)
	}
	if got := under(t, j.Dest()); slices.Contains(got, "2026-03-04/stale") || !slices.Contains(got, "2026-03-04/firstmate.db") {
		t.Errorf("holds %q", got)
	}
}

// Each failure leaves the days as they were, none added and none dropped.
func TestAFailedCopyChangesNoDay(t *testing.T) {
	for name, c := range map[string]struct {
		break_ func(t *testing.T, j Job)
		says   string
	}{
		"damaged": {func(t *testing.T, j Job) {
			backuptest.SQL(t, filepath.Join(j.Source, "knowledge/knowledge.db"),
				"CREATE TABLE ages(n INTEGER CHECK (n > 0)); PRAGMA ignore_check_constraints=ON; INSERT INTO ages VALUES(-1);")
		}, "knowledge/knowledge.db: integrity check failed: CHECK constraint failed in ages"},
		"no database": {func(t *testing.T, j Job) {
			if err := os.Remove(filepath.Join(j.Source, "firstmate.db")); err != nil {
				t.Fatal(err)
			}
		}, "firstmate.db"},
		"not a database": {func(t *testing.T, j Job) {
			backuptest.Write(t, j.Source, "knowledge/knowledge.db", "this is no database, only some words on a disk")
		}, "file is not a database"},
	} {
		t.Run(name, func(t *testing.T) {
			j := job(t)
			j.Keep = 1
			backuptest.Write(t, j.Dest(), "2026-03-03/firstmate.db", "yesterday")
			backuptest.Write(t, j.Dest(), "2026-03-02/firstmate.db", "the day before")
			c.break_(t, j)
			_, err := j.Run("2026-03-04")
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("error %v, want %q", err, c.says)
			}
			want := []string{"2026-03-02/firstmate.db", "2026-03-03/firstmate.db"}
			if got := under(t, j.Dest()); !slices.Equal(got, want) {
				t.Errorf("holds %q, want %q", got, want)
			}
		})
	}
}

func TestACopyWithOtherRowsIsRefused(t *testing.T) {
	db := filepath.Join(t.TempDir(), "copy.db")
	backuptest.SQL(t, db, "CREATE TABLE tasks(title TEXT); INSERT INTO tasks VALUES('Fix the footer');")
	err := check(db, map[string]int64{"tasks": 2})
	if err == nil || !strings.Contains(err.Error(), "row counts differ") {
		t.Fatalf("a copy that lost a row: %v", err)
	}
}

// An unmounted drive leaves at most a plain folder, here one on the disk the
// record is on.
func TestADriveThatIsNotMountedTakesNothing(t *testing.T) {
	for name, drive := range map[string]string{"a plain folder": t.TempDir(), "nothing there": filepath.Join(t.TempDir(), "Extra")} {
		t.Run(name, func(t *testing.T) {
			j := job(t)
			j.Drive, j.Mounted = drive, nil
			_, err := j.Run("2026-03-04")
			if err == nil || !strings.Contains(err.Error(), "backup drive") {
				t.Fatalf("error %v", err)
			}
			if _, err := os.Stat(j.Dest()); !os.IsNotExist(err) {
				t.Errorf("made %s: %v", j.Dest(), err)
			}
		})
	}
}

// /dev is a mount of its own on every Mac and Linux computer.
func TestAMountedDriveIsAccepted(t *testing.T) {
	if err := OwnDrive("/dev", t.TempDir()); err != nil {
		t.Error(err)
	}
}

// A link in the drive's folder must not lead the copy back onto the record's
// disk.
func TestAFolderThatLeavesTheDriveTakesNothing(t *testing.T) {
	j := job(t)
	elsewhere := t.TempDir()
	j.Drive = "/dev"
	rel, err := filepath.Rel("/dev", elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	j.Folder = rel
	if _, err := j.Run("2026-03-04"); err == nil || !strings.Contains(err.Error(), "is not on the backup drive") {
		t.Fatalf("error %v", err)
	}
	if left := under(t, elsewhere); len(left) != 0 {
		t.Errorf("wrote %q", left)
	}
}
