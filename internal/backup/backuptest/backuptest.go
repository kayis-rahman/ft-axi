// Package backuptest makes an app record for a test: made-up tasks in
// databases a running app holds open, attachments, and secrets beside them.
package backuptest

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// SQL runs statements on a database with the sqlite3 macOS ships.
func SQL(t testing.TB, db, statements string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/sqlite3", "-batch", "-bail", "-init", os.DevNull, db)
	cmd.Stdin = strings.NewReader(statements)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", db, err, out)
	}
	return string(out)
}

// Write puts a file at name under dir.
func Write(t testing.TB, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Record writes a record under source. Its task database is left held open by
// another process, as a running app holds it, with three of its four messages
// only in the write-ahead log: firstmate.db holds tasks 2 and messages 4,
// knowledge.db holds notes 1, and there are 2 files of 9 bytes.
func Record(t testing.TB, source string) {
	t.Helper()
	Write(t, source, "attachments/card-1/picture.png", "picture")
	Write(t, source, "saved-card-files/notes.txt", "hi")
	Write(t, source, "secrets/key", "not to be copied")
	Write(t, source, "accounts/sign-in.json", "not to be copied")
	Write(t, source, "run.log", "not to be copied")
	if err := os.Symlink(filepath.Join(source, "secrets", "key"), filepath.Join(source, "attachments", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(source, "knowledge"), 0o700); err != nil {
		t.Fatal(err)
	}
	SQL(t, filepath.Join(source, "knowledge", "knowledge.db"),
		"PRAGMA journal_mode=WAL; CREATE TABLE notes(body TEXT); INSERT INTO notes VALUES('a note');")
	db := filepath.Join(source, "firstmate.db")
	SQL(t, db, `PRAGMA journal_mode=WAL;
CREATE TABLE tasks(id INTEGER PRIMARY KEY, title TEXT);
CREATE TABLE messages(id INTEGER PRIMARY KEY, body TEXT);
CREATE VIRTUAL TABLE search USING fts5(body);
INSERT INTO tasks(title) VALUES('Fix the footer'), ('Add a timer');
INSERT INTO messages(body) VALUES('Start it');`)
	hold(t, db, "INSERT INTO messages(body) VALUES('one'), ('two'), ('three');")
}

// hold runs statements on db in a process that stays until the test ends and
// never checkpoints.
func hold(t testing.TB, db, statements string) {
	t.Helper()
	cmd := exec.Command("/usr/bin/sqlite3", "-batch", "-bail", "-init", os.DevNull, db)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Wait()
	})
	if _, err := io.WriteString(in, "PRAGMA wal_autocheckpoint=0;\n"+statements+"\nSELECT 'held';\n"); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if lines.Text() == "held" {
			return
		}
	}
	t.Fatalf("%s: the holding process ended early: %v", db, lines.Err())
}
