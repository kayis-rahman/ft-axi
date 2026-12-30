// The intent under test, as asked for the daily record copy: a timer makes it
// once a day at the hour the settings name, and a failed copy, check or missing
// drive raises a notification and exits non-zero.
package ftbackuptimer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/backup/backuptest"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// mac is a Mac with a record, a drive that can be unplugged and the
// notifications it showed.
type mac struct {
	source, drive string
	unplugged     bool
	told          []string
}

func setup(t *testing.T) *mac {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := &mac{source: filepath.Join(home, "record"), drive: t.TempDir()}
	backuptest.Record(t, m.source)
	s := settingstest.Example()
	hour := 5
	s.Backup = &settings.Backup{Source: "~/record", Drive: m.drive, Folder: "Backups/example", KeepDays: 7, Hour: &hour, TimeZone: "Europe/Dublin"}
	settingstest.Write(t, home, s)
	return m
}

func (m *mac) run(t *testing.T, at string, args ...string) (string, int) {
	t.Helper()
	now, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	code := run(args, world{
		now:    func() time.Time { return now },
		notify: func(text string) error { m.told = append(m.told, text); return nil },
		mounted: func(string, string) error {
			if m.unplugged {
				return errors.New("the backup drive is not there")
			}
			return nil
		},
	}, &out)
	return out.String(), code
}

func (m *mac) tick(t *testing.T, at string, code int) string {
	t.Helper()
	out, got := m.run(t, at, "tick")
	if got != code {
		t.Fatalf("tick at %s exited %d, want %d: %s", at, got, code, out)
	}
	return out
}

func (m *mac) has(day string) bool {
	_, err := os.Stat(filepath.Join(m.drive, "Backups/example", day, "firstmate.db"))
	return err == nil
}

func TestCopiesOnceADayFromTheSetHour(t *testing.T) {
	m := setup(t)
	// 5:00 in Dublin is 4:00 UTC in summer.
	m.tick(t, "2026-06-01T03:59:00Z", 0)
	if m.has("2026-06-01") {
		t.Fatal("copied before 5:00")
	}
	if out := m.tick(t, "2026-06-01T04:00:00Z", 0); !m.has("2026-06-01") || !strings.Contains(out, "rows: ") {
		t.Fatalf("not copied at 5:00: %s", out)
	}
	if out := m.tick(t, "2026-06-01T20:00:00Z", 0); out != "" {
		t.Errorf("copied again the same day: %s", out)
	}
	// The drive's absence after the day's copy is nothing to report.
	m.unplugged = true
	m.tick(t, "2026-06-01T21:00:00Z", 0)
	m.unplugged = false
	m.tick(t, "2026-06-02T04:05:00Z", 0)
	if !m.has("2026-06-02") || len(m.told) != 0 {
		t.Errorf("the next day: %v, told %q", m.has("2026-06-02"), m.told)
	}
}

func TestAMissingDriveIsToldOnceADayAndTriedHourly(t *testing.T) {
	m := setup(t)
	m.unplugged = true
	if out := m.tick(t, "2026-12-01T05:00:00Z", 1); !strings.Contains(out, "the backup drive is not there") {
		t.Errorf("printed: %s", out)
	}
	m.tick(t, "2026-12-01T05:30:00Z", 0) // too soon to try
	m.tick(t, "2026-12-01T06:00:00Z", 1)
	if len(m.told) != 1 || !strings.Contains(m.told[0], "the backup drive is not there") {
		t.Fatalf("told %q, want once", m.told)
	}
	m.tick(t, "2026-12-02T05:00:00Z", 1)
	if len(m.told) != 2 {
		t.Errorf("the next day: told %q", m.told)
	}
	m.unplugged = false
	m.tick(t, "2026-12-02T06:00:00Z", 0)
	if !m.has("2026-12-02") {
		t.Error("not copied once the drive was back")
	}
}

func TestADamagedCopyIsToldAndExitsOne(t *testing.T) {
	m := setup(t)
	backuptest.Write(t, m.source, "knowledge/knowledge.db", "this is no database, only some words on a disk")
	m.tick(t, "2026-12-01T05:00:00Z", 1)
	if len(m.told) != 1 || !strings.Contains(m.told[0], "knowledge.db") || m.has("2026-12-01") {
		t.Errorf("told %q, day made %v", m.told, m.has("2026-12-01"))
	}
}

// A person's own run is told of each failure, and copies at any hour.
func TestRunCopiesNowAndTellsEveryFailure(t *testing.T) {
	m := setup(t)
	m.unplugged = true
	for range 2 {
		if out, code := m.run(t, "2026-12-01T01:00:00Z", "run"); code != 1 {
			t.Fatalf("exit %d: %s", code, out)
		}
	}
	if len(m.told) != 2 {
		t.Errorf("told %q", m.told)
	}
	m.unplugged = false
	if out, code := m.run(t, "2026-12-01T01:00:00Z", "run"); code != 0 || !m.has("2026-12-01") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestUnusableSettingsAreToldOnceADay(t *testing.T) {
	m := setup(t)
	settingstest.Write(t, os.Getenv("HOME"), settings.Settings{})
	m.tick(t, "2026-12-01T05:00:00Z", 1)
	m.tick(t, "2026-12-01T05:05:00Z", 1)
	if len(m.told) != 1 || !strings.Contains(m.told[0], `"backup"`) {
		t.Errorf("told %q", m.told)
	}
}

func TestADryRunWritesAndTellsNothing(t *testing.T) {
	m := setup(t)
	out, code := m.run(t, "2026-12-01T05:00:00Z", "tick", "--dry-run")
	if code != 0 || !strings.Contains(out, "would copy the record") {
		t.Fatalf("exit %d: %s", code, out)
	}
	for _, dir := range []string{filepath.Join(m.drive, "Backups"), filepath.Join(os.Getenv("HOME"), "Library")} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) || len(m.told) != 0 {
			t.Errorf("a dry run touched %s: %v, told %q", dir, err, m.told)
		}
	}
}
