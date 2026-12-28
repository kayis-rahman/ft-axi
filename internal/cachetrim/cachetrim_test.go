package cachetrim

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func writeFile(t *testing.T, path string, size int, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(strings.Repeat("x", size)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Intent: the Go build cache keeps Go's own safety rules: only old -a and -d
// files in the 256 hex folders are trimmed, oldest first, and nothing recent
// or unrelated is touched.
func TestGoBuildTrimsOldEntriesOldestFirst(t *testing.T) {
	root := t.TempDir()
	old := func(name string, size int, age time.Duration) string {
		p := filepath.Join(root, name)
		writeFile(t, p, size, now.Add(-age))
		return p
	}
	a := old("00/aaaa-a", 100, 5*time.Hour)
	b := old("00/bbbb-a", 200, 4*time.Hour)
	c := old("00/cccc-a", 300, 3*time.Hour)
	recent := old("00/dddd-a", 100, 10*time.Minute)
	readme := old("README", 200, 48*time.Hour)
	trimtxt := old("trim.txt", 50, 48*time.Hour)
	old("00/keep.txt", 100, 48*time.Hour)
	odd := old("zz/eeee-a", 400, 48*time.Hour)
	deep := old("01/sub/ffff-a", 500, 48*time.Hour)

	root2 := t.TempDir()
	writeFile(t, filepath.Join(root2, "00/oldest-a"), 100, now.Add(-5*time.Hour))
	writeFile(t, filepath.Join(root2, "00/middle-a"), 200, now.Add(-4*time.Hour))
	writeFile(t, filepath.Join(root2, "00/newest-a"), 300, now.Add(-3*time.Hour))
	writeFile(t, filepath.Join(root2, "00/recent-a"), 100, now.Add(-10*time.Minute))
	r2 := Trim(Cache{Name: "go-build", Path: root2, Strategy: GoBuild, Cap: 650, Trim: 500, MinAge: time.Hour}, Options{Now: now})
	if r2.Error != "" {
		t.Fatalf("trim: %s", r2.Error)
	}
	if exists(filepath.Join(root2, "00/oldest-a")) || exists(filepath.Join(root2, "00/middle-a")) {
		t.Error("oldest entries should be gone")
	}
	if !exists(filepath.Join(root2, "00/newest-a")) || !exists(filepath.Join(root2, "00/recent-a")) {
		t.Error("newest old entry or recent entry was removed after reaching the trim target")
	}
	if r2.Freed != 300 || r2.Deleted != 2 || r2.After != 400 {
		t.Errorf("got freed=%d deleted=%d after=%d, want 300/2/400", r2.Freed, r2.Deleted, r2.After)
	}

	// In the first cache every old -a file is eligible, so all of a, b and c
	// go; every file the Go rule protects stays.
	Trim(Cache{Name: "go-build", Path: root, Strategy: GoBuild, Cap: 1, Trim: 0, MinAge: time.Hour}, Options{Now: now})
	for _, p := range []string{a, b, c} {
		if exists(p) {
			t.Errorf("%s should have been trimmed", strings.TrimPrefix(p, root+"/"))
		}
	}
	for _, p := range []string{filepath.Join(root, "00/keep.txt"), readme, trimtxt, odd, deep, recent} {
		if !exists(p) {
			t.Errorf("%s was removed; only hex-folder -a/-d entries may be removed", strings.TrimPrefix(p, root+"/"))
		}
	}
}

func TestGoBuildDryRunChangesNothing(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "00/old-a")
	writeFile(t, p, 500, now.Add(-5*time.Hour))
	r := Trim(Cache{Name: "go-build", Path: root, Strategy: GoBuild, Cap: 100, Trim: 0, MinAge: time.Hour}, Options{Now: now, DryRun: true})
	if !exists(p) || !r.WouldTrimNow || r.Freed != 500 || r.After != 0 {
		t.Fatalf("dry run removed or misreported: exists=%v result=%+v", exists(p), r)
	}
}

func TestGoBuildRemovesOldEntryDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "07/old-d")
	writeFile(t, filepath.Join(dir, "hash-a"), 300, now.Add(-5*time.Hour))
	if err := os.Chtimes(dir, now.Add(-5*time.Hour), now.Add(-5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	Trim(Cache{Name: "go-build", Path: root, Strategy: GoBuild, Cap: 100, Trim: 0, MinAge: time.Hour}, Options{Now: now})
	if exists(dir) {
		t.Error("an old executable cache entry directory should be removed whole")
	}
}

func TestEntriesRemovesOldestWholeFolder(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "npm-old")
	writeFile(t, filepath.Join(oldDir, "package/index.js"), 100, now.Add(-5*time.Hour))
	if err := os.Chtimes(oldDir, now.Add(-5*time.Hour), now.Add(-5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(root, "npm-new")
	writeFile(t, filepath.Join(newDir, "package/index.js"), 100, now.Add(-10*time.Minute))
	dotDir := filepath.Join(root, ".links")
	writeFile(t, filepath.Join(dotDir, "state"), 300, now.Add(-48*time.Hour))
	Trim(Cache{Name: "yarn", Path: root, Strategy: Entries, Cap: 150, Trim: 0, MinAge: time.Hour}, Options{Now: now})
	if exists(oldDir) {
		t.Error("old whole folder should be removed")
	}
	if !exists(newDir) {
		t.Error("folder with a recent file must stay")
	}
	if !exists(dotDir) {
		t.Error("dot-prefixed state folder must stay")
	}
}

func TestFilesRemovesOldFilesAndLeavesLinksAlone(t *testing.T) {
	root := t.TempDir()
	oldFile := filepath.Join(root, "sha/aa/blob")
	recent := filepath.Join(root, "sha/bb/blob")
	target := filepath.Join(t.TempDir(), "outside")
	link := filepath.Join(root, "sha/cc/link")
	writeFile(t, oldFile, 400, now.Add(-48*time.Hour))
	writeFile(t, recent, 100, now.Add(-5*time.Minute))
	writeFile(t, target, 900, now.Add(-48*time.Hour))
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	r := Trim(Cache{Name: "npm", Path: root, Strategy: Files, Cap: 300, Trim: 0, MinAge: time.Hour}, Options{Now: now})
	if r.Error != "" {
		t.Fatalf("trim: %s", r.Error)
	}
	if exists(oldFile) {
		t.Error("old file should be removed")
	}
	if !exists(recent) || !exists(target) || !exists(link) {
		t.Error("recent file, symlink or its target was removed")
	}
	if exists(filepath.Dir(oldFile)) {
		t.Error("empty parent folder should be cleaned up")
	}
	if r.Freed != 400 {
		t.Errorf("freed %d, want 400", r.Freed)
	}
}

func TestClearIdleWaitsForBusyAndRemovesReadOnlyFiles(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "pkg@v1")
	writeFile(t, filepath.Join(dir, "file.go"), 500, now.Add(-48*time.Hour))
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	c := Cache{Name: "go-mod", Path: root, Strategy: ClearIdle, Cap: 100, Busy: []string{"go"}}
	r := Trim(c, Options{Now: now, Busy: func(Cache) (bool, error) { return true, nil }})
	if !exists(dir) || r.Skipped == "" || r.Freed != 0 {
		t.Fatalf("busy cache was cleared or not marked skipped: %+v", r)
	}
	r = Trim(c, Options{Now: now, Busy: func(Cache) (bool, error) { return false, nil }})
	if exists(dir) || r.Freed != 500 || r.After != 0 {
		t.Fatalf("idle over-cap cache not cleared: %+v exists=%v", r, exists(dir))
	}
	if !exists(root) {
		t.Error("cache root folder itself must stay")
	}
}

func TestCatalogHasOneRulePerCache(t *testing.T) {
	seen := map[string]bool{}
	caches := For(Layout{Home: "/Users/example", WorkDrive: "/Volumes/work", ToolsDrive: "/Volumes/tools", UserTemp: "/var/folders/ab/T/"})
	names := map[string]bool{}
	for _, c := range caches {
		if c.Name == "" {
			t.Error("cache with no name")
		}
		if names[c.Name] {
			t.Errorf("duplicate cache name %q", c.Name)
		}
		names[c.Name] = true
		if c.Path == "" || seen[c.Path] {
			t.Errorf("%s: empty or duplicate path %q", c.Name, c.Path)
		}
		seen[c.Path] = true
		if c.Cap <= 0 {
			t.Errorf("%s: no size cap", c.Name)
		}
		switch c.Strategy {
		case GoBuild, Files, Entries:
			if c.Trim < 0 || c.Trim >= c.Cap {
				t.Errorf("%s: trim %d not below cap %d", c.Name, c.Trim, c.Cap)
			}
			if c.MinAge <= 0 {
				t.Errorf("%s: no minimum age", c.Name)
			}
		case ClearIdle:
			if len(c.Busy) == 0 {
				t.Errorf("%s: ClearIdle without a process to wait for", c.Name)
			}
		default:
			t.Errorf("%s: unknown strategy %q", c.Name, c.Strategy)
		}
	}
	for _, want := range []string{"go-build", "go-mod", "npm", "homebrew", "yarn", "clang", "node", "pnpm", "golangci-lint", "playwright", "remotion", "swiftpm", "cargo", "gradle", "m2", "nuget", "rod-browser", "rod-profiles", "rod-profiles-work"} {
		if !names[want] {
			t.Errorf("catalog is missing %s", want)
		}
	}
	if caches[0].Name != "go-build" || caches[0].Cap != 25*GiB || caches[0].Trim != 15*GiB {
		t.Errorf("go-build rule = %+v, want 25 GiB to 15 GiB", caches[0])
	}
}

// Intent: a Mac with no extra drives keeps its caches on the internal disk,
// each in its tool's standard per-user folder and under a cap.
func TestCatalogWithoutExtraDrivesUsesStandardFolders(t *testing.T) {
	got := map[string]string{}
	for _, c := range For(Layout{Home: "/Users/example", UserCache: "/var/folders/ab/C/", UserTemp: "/var/folders/ab/T/"}) {
		if strings.HasPrefix(c.Path, "/Volumes/") {
			t.Errorf("%s path %q is on a volume this Mac does not have", c.Name, c.Path)
		}
		if c.Cap <= 0 {
			t.Errorf("%s: no size cap", c.Name)
		}
		got[c.Name] = c.Path
	}
	for name, want := range map[string]string{
		"go-build":     "/Users/example/Library/Caches/go-build",
		"npm":          "/Users/example/.npm/_cacache",
		"clang":        "/var/folders/ab/C/clang/ModuleCache",
		"node":         "/var/folders/ab/T/node-compile-cache",
		"pnpm":         "/Users/example/Library/pnpm/store",
		"pip":          "/Users/example/Library/Caches/pip",
		"uv":           "/Users/example/.cache/uv",
		"cocoapods":    "/Users/example/Library/Caches/CocoaPods",
		"derived-data": "/Users/example/Library/Developer/Xcode/DerivedData",
		"rod-browser":  "/Users/example/.cache/rod/browser",
		"rod-profiles": "/var/folders/ab/T/rod/user-data",
	} {
		if got[name] != want {
			t.Errorf("%s is at %q, want %q", name, got[name], want)
		}
	}
}

// Intent: the internal disk has less room to spare than an extra drive, so only
// a Mac with neither drive gets the smaller Go build cache.
func TestCatalogGoBuildLimitsFollowExtraDrives(t *testing.T) {
	for _, tc := range []struct {
		name      string
		layout    Layout
		cap, trim int64
	}{
		{"no extra drive", Layout{Home: "/Users/example"}, 8 * GiB, 4 * GiB},
		{"work drive", Layout{Home: "/Users/example", WorkDrive: "/Volumes/work"}, 25 * GiB, 15 * GiB},
		{"tools drive", Layout{Home: "/Users/example", ToolsDrive: "/Volumes/tools"}, 25 * GiB, 15 * GiB},
	} {
		c := For(tc.layout)[0]
		if c.Name != "go-build" || c.Cap != tc.cap || c.Trim != tc.trim {
			t.Errorf("%s: %s cap %d trim %d, want go-build %d and %d", tc.name, c.Name, c.Cap, c.Trim, tc.cap, tc.trim)
		}
	}
}

func TestMeasureReadsZeroForMissing(t *testing.T) {
	root := t.TempDir()
	size, ok, err := Measure(Cache{Path: filepath.Join(root, "missing")})
	if ok || err != nil || size != 0 {
		t.Fatalf("missing measure = %d %v %v", size, ok, err)
	}
	f, err := os.Create(filepath.Join(root, "f"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "hello"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	size, ok, err = Measure(Cache{Path: root})
	if !ok || err != nil || size != 5 {
		t.Fatalf("measure = %d %v %v, want 5", size, ok, err)
	}
}

// Intent: emptying a cache never removes folders its tool expects to find: the
// cache root, what holds it, and Go's two-hex folders, which a running build
// writes into without creating them again.
func TestTrimKeepsTheFoldersACacheNeeds(t *testing.T) {
	files := filepath.Join(t.TempDir(), "offload", "npm")
	writeFile(t, filepath.Join(files, "sha/aa/blob"), 400, now.Add(-48*time.Hour))
	Trim(Cache{Name: "npm", Path: files, Strategy: Files, Cap: 100, MinAge: time.Hour}, Options{Now: now})
	if !exists(files) {
		t.Error("the cache root was removed")
	}
	if exists(filepath.Join(files, "sha")) {
		t.Error("empty folders inside the cache should be cleaned up")
	}

	build := t.TempDir()
	writeFile(t, filepath.Join(build, "0a/old-a"), 400, now.Add(-48*time.Hour))
	Trim(Cache{Name: "go-build", Path: build, Strategy: GoBuild, Cap: 100, MinAge: time.Hour}, Options{Now: now})
	if exists(filepath.Join(build, "0a/old-a")) || !exists(filepath.Join(build, "0a")) {
		t.Error("the old entry should go and its hex folder should stay")
	}
}

// Intent: when the running processes cannot be read, nothing that might be in
// use is removed, and the trim says why.
func TestSpareNamedRemovesNothingWhenProcessesCannotBeRead(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "old/data")
	writeFile(t, p, 500, now.Add(-48*time.Hour))
	if err := os.Chtimes(filepath.Dir(p), now.Add(-48*time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	r := Trim(Cache{Name: "rod-profiles", Path: root, Strategy: Entries, Cap: 100, MinAge: time.Hour, SpareNamed: true},
		Options{Now: now, Commands: func() ([]string, error) { return nil, errors.New("no ps") }})
	if !exists(p) || r.Deleted != 0 || !strings.Contains(r.Error, "no ps") {
		t.Fatalf("removed without knowing what is in use: exists=%v result=%+v", exists(p), r)
	}
}

// Intent: Gradle, Maven and NuGet keep their settings beside their downloads,
// and no trim may delete settings.
func TestOverCapDependencyCachesKeepSettingsFiles(t *testing.T) {
	home := t.TempDir()
	settings := []string{
		".gradle/gradle.properties", ".gradle/init.d/repo.gradle",
		".m2/settings.xml", ".m2/toolchains.xml",
		".nuget/NuGet/NuGet.Config",
	}
	downloads := []string{
		".gradle/caches/modules/a.jar", ".gradle/wrapper/dists/gradle-bin/a.zip",
		".m2/repository/group/a.jar", ".nuget/packages/name/a.nupkg",
		".gradle/jdks/temurin/release",
	}
	for _, p := range append(append([]string{}, settings...), downloads...) {
		writeFile(t, filepath.Join(home, p), 100, now.Add(-48*time.Hour))
	}
	idle := func(Cache) (bool, error) { return false, nil }
	for _, c := range For(Layout{Home: home}) {
		c.Cap, c.Trim = 1, 0
		if r := Trim(c, Options{Now: now, Busy: idle}); r.Error != "" {
			t.Fatalf("%s: %s", c.Name, r.Error)
		}
	}
	for _, p := range settings {
		if !exists(filepath.Join(home, p)) {
			t.Errorf("settings file %s was deleted", p)
		}
	}
	for _, p := range downloads {
		if exists(filepath.Join(home, p)) {
			t.Errorf("download %s was kept in an over-cap cache", p)
		}
	}
}
