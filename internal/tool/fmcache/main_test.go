package fmcache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
)

var now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func writeOld(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", size)), 0o644); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-5 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// fixed is a catalog of scratch caches.
func fixed(caches []cachetrim.Cache) func() ([]cachetrim.Cache, error) {
	return func() ([]cachetrim.Cache, error) { return caches, nil }
}

func goBuildCache(root string) cachetrim.Cache {
	return cachetrim.Cache{Name: "go-build", Path: root, Strategy: cachetrim.GoBuild, Cap: 100, Trim: 0, MinAge: time.Hour}
}

// Intent: a dry run reports what would happen and deletes nothing, while a live
// trim removes the old entry.
func TestTrimDryRunThenLive(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "00/old-a")
	writeOld(t, p, 500)
	caches := []cachetrim.Cache{goBuildCache(root)}
	var out strings.Builder
	if code := run([]string{"trim", "--dry-run"}, fixed(caches), now, nil, &out); code != 0 {
		t.Fatalf("dry run exited %d: %s", code, out.String())
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("dry run deleted the file")
	}
	for _, want := range []string{"dry_run: true", "would trim 1 cache", "go-build,500 B,0 B,500 B,1,would trim"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if code := run([]string{"trim"}, fixed(caches), now, nil, &out); code != 0 {
		t.Fatalf("trim exited %d: %s", code, out.String())
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("live trim kept the old entry")
	}
	for _, want := range []string{"dry_run: false", "trimmed", "trimmed 1 cache"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("trim output missing %q:\n%s", want, out.String())
		}
	}
}

// Intent: a mistyped dry-run flag never trims live.
func TestAMistypedDryRunDeletesNothing(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "00/old-a")
	writeOld(t, p, 500)
	caches := []cachetrim.Cache{goBuildCache(root)}
	for _, line := range []string{
		"trim --dryrun", "trim -dry-run", "trim --dry-run=true", "trim --dry-run=false",
		"trim dry-run", "--dry-run trim", "trim --dry-run --dry-run",
	} {
		var out strings.Builder
		if code := run(strings.Fields(line), fixed(caches), now, nil, &out); code != 2 || !strings.HasPrefix(out.String(), "error: ") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%q deleted the file", line)
		}
	}
}

func TestStatusShowsOverCapAndMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeOld(t, filepath.Join(root, "00/old-a"), 500)
	caches := []cachetrim.Cache{
		goBuildCache(root),
		{Name: "absent", Path: filepath.Join(root, "nope"), Strategy: cachetrim.Files, Cap: 100, Trim: 0, MinAge: time.Hour},
	}
	var out strings.Builder
	if code := run([]string{"status"}, fixed(caches), now, nil, &out); code != 0 {
		t.Fatalf("status exited %d: %s", code, out.String())
	}
	for _, want := range []string{"go-build", "over cap", "absent", "missing", "500 B"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status output missing %q:\n%s", want, out.String())
		}
	}
}

// Intent: the Mac's launch job runs trim every hour.
func TestPlistRunsTrimHourly(t *testing.T) {
	defer func(was string) { goos = was }(goos)
	goos = "darwin"
	t.Setenv("HOME", t.TempDir())
	var out strings.Builder
	if code := run([]string{"plist"}, nil, now, nil, &out); code != 0 {
		t.Fatalf("plist exited %d: %s", code, out.String())
	}
	for _, want := range []string{
		"<string>com.fleet-tools.cache-trim</string>",
		"<string>trim</string>",
		"<integer>3600</integer>",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("plist missing %q:\n%s", want, out.String())
		}
	}
}

// Intent: a dry run counts a cache it would clear the same way the real run
// counts the cache it cleared.
func TestDryRunReportsACacheItWouldClear(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "pkg/file")
	writeOld(t, p, 500)
	caches := []cachetrim.Cache{{Name: "m2", Path: root, Strategy: cachetrim.ClearIdle, Cap: 100, Busy: []string{"java"}}}
	idle := func(cachetrim.Cache) (bool, error) { return false, nil }
	var out strings.Builder
	if code := run([]string{"trim", "--dry-run"}, fixed(caches), now, idle, &out); code != 0 {
		t.Fatalf("dry run exited %d: %s", code, out.String())
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("dry run deleted the file")
	}
	for _, want := range []string{"m2,500 B,0 B,500 B,1,would trim", "would trim 1 cache, freeing 500 B"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output missing %q:\n%s", want, out.String())
		}
	}
}

// Intent: a timer with no settings fails loudly, never runs nothing in silence.
func TestNoSettingsFailsLoudly(t *testing.T) {
	// A Mac's rule: a Linux computer needs no settings.
	defer func(was string) { goos = was }(goos)
	goos = "darwin"
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	for _, line := range []string{"status", "trim", "trim --dry-run", "link", "link --dry-run", "install"} {
		var out strings.Builder
		if code := run(strings.Fields(line), system, now, nil, &out); code != 1 || !strings.Contains(out.String(), "no settings file") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
}

// Intent: on Linux a mistyped dry-run flag never moves caches or trims live, and
// --home trims that account's own folders only.
func TestLinuxSetupAndHomeTrim(t *testing.T) {
	defer func(was string) { goos = was }(goos)
	goos = "linux"
	for _, line := range []string{"setup --users root --dryrun", "setup --users root -dry-run", "setup --users root --dry-run=false", "setup --dry-run"} {
		var out strings.Builder
		if code := run(strings.Fields(line), fixed(nil), now, nil, &out); code != 2 || !strings.HasPrefix(out.String(), "error: ") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}

	shared := t.TempDir()
	writeOld(t, filepath.Join(shared, "00/old-a"), 500)
	home := t.TempDir()
	mine := filepath.Join(home, ".cache/pip/wheel")
	writeOld(t, mine, 100)
	var out strings.Builder
	if code := run([]string{"trim", "--home", home, "--dry-run"}, fixed([]cachetrim.Cache{goBuildCache(shared)}), now, nil, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "checked: 1 existing caches") || strings.Contains(out.String(), "go-build") {
		t.Errorf("--home looked past the account:\n%s", out.String())
	}
}
