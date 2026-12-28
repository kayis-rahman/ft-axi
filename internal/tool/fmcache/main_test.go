package fmcache

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// TestHoldPath is not a test: it is the process that stands for a running
// browser, with a cache folder on its command line.
func TestHoldPath(t *testing.T) {
	if os.Getenv("FM_CACHE_TEST_HOLD") == "1" {
		fmt.Println("holding")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
}

// hold starts a process whose command line carries arg until the test ends.
func hold(t *testing.T, arg string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldPath$", "--", arg)
	cmd.Env = append(os.Environ(), "FM_CACHE_TEST_HOLD=1")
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
		in.Close()
		_ = cmd.Wait()
	})
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
}

// Intent: status lists go-rod's browsers and test profiles, and a trim keeps
// each under its cap without removing what a running browser uses, however old.
func TestRodFoldersAreListedAndTrimmedAroundRunningBrowsers(t *testing.T) {
	root := t.TempDir()
	caches := cachetrim.For(cachetrim.Layout{Home: filepath.Join(root, "home"), UserTemp: filepath.Join(root, "temp")})
	browsers := filepath.Join(root, "home/.cache/rod/browser")
	profiles := filepath.Join(root, "temp/rod/user-data")
	// Sparse files, so the real caps apply without filling the disk.
	entry := func(dir string, size int64, age time.Duration) string {
		t.Helper()
		file := filepath.Join(dir, "data")
		writeOld(t, file, 0)
		if err := os.Truncate(file, size); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-age)
		for _, p := range []string{file, dir} {
			if err := os.Chtimes(p, at, at); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	gib := cachetrim.GiB
	heldBrowser := entry(filepath.Join(browsers, "chromium-1"), gib, 72*time.Hour)
	oldBrowser := entry(filepath.Join(browsers, "chromium-2"), gib, 48*time.Hour)
	newBrowser := entry(filepath.Join(browsers, "chromium-3"), gib/2, 24*time.Hour)
	heldProfile := entry(filepath.Join(profiles, "held0000"), gib/4, 72*time.Hour)
	abandoned := entry(filepath.Join(profiles, "gone0000"), gib, 48*time.Hour)
	fresh := entry(filepath.Join(profiles, "new00000"), gib/8, 10*time.Minute)
	hold(t, filepath.Join(heldBrowser, "Chromium.app/Contents/MacOS/Chromium"))
	hold(t, "--user-data-dir="+heldProfile)
	all := []string{heldBrowser, oldBrowser, newBrowser, heldProfile, abandoned, fresh}

	call := func(args []string, wants ...string) {
		t.Helper()
		var out strings.Builder
		if code := run(args, fixed(caches), now, nil, &out); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, out.String())
		}
		for _, want := range wants {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v output missing %q:\n%s", args, want, out.String())
			}
		}
		t.Logf("%v:\n%s", args, out.String())
	}
	present := func(want ...string) {
		t.Helper()
		for _, p := range all {
			_, err := os.Stat(p)
			if (err == nil) != slices.Contains(want, p) {
				t.Errorf("%s: present %v, want %v", p, err == nil, slices.Contains(want, p))
			}
		}
	}

	call([]string{"status"}, "rod-browser", browsers, "2.5 GB", "rod-profiles", profiles, "1.4 GB")
	call([]string{"trim", "--dry-run"}, "rod-browser", "rod-profiles")
	present(all...)
	call([]string{"trim"})
	present(heldBrowser, heldProfile, fresh)
}
