package cachetrim

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Intent: the shared cache rule in AGENTS.md: where the settings name extra
// drives every cache has its one location on them, and a tool that finds its
// cache by itself reaches it from its default folder.
func TestCatalogWithExtraDrivesKeepsEveryCacheOnThem(t *testing.T) {
	got := map[string]Cache{}
	for _, c := range For(Layout{Home: "/Users/example", WorkDrive: "/Volumes/work", ToolsDrive: "/Volumes/tools"}) {
		if !strings.HasPrefix(c.Path, "/Volumes/") {
			t.Errorf("%s is kept at %q, on the internal disk", c.Name, c.Path)
		}
		got[c.Name] = c
	}
	for name, want := range map[string]struct{ path, used string }{
		"pip":          {"/Volumes/tools/offload/pip-cache", "/Users/example/Library/Caches/pip"},
		"uv":           {"/Volumes/work/offload/dot-cache/uv", "/Users/example/.cache/uv"},
		"cocoapods":    {"/Volumes/tools/offload/cocoapods-cache", "/Users/example/Library/Caches/CocoaPods"},
		"derived-data": {"/Volumes/work/Xcode/DerivedData", "/Users/example/Library/Developer/Xcode/DerivedData"},
	} {
		if got[name].Path != want.path || got[name].Default != want.used {
			t.Errorf("%s is kept at %q for %q, want %q for %q", name, got[name].Path, got[name].Default, want.path, want.used)
		}
	}
}

func idleTools(Cache) (bool, error) { return false, nil }

// scratchCache is a cache whose tool uses one folder while the catalog keeps it
// in another.
func scratchCache(t *testing.T) Cache {
	t.Helper()
	root := t.TempDir()
	return Cache{
		Name: "pip", Default: filepath.Join(root, "Library/Caches/pip"), Path: filepath.Join(root, "drive/pip-cache"),
		Strategy: Files, Cap: GiB, Busy: []string{"pip"},
	}
}

func linkOne(t *testing.T, c Cache, opt Options) LinkResult {
	t.Helper()
	results := LinkAll([]Cache{c}, opt)
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	return results[0]
}

// Intent: a cache found on the internal disk is moved to the drive, not deleted,
// and new downloads go there (docs/cache.md, link). The entries keep the times
// the trim rules age them by.
func TestLinkMovesTheFolderAndKeepsItsFiles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("link moves folders with macOS's ditto and lsof; a Linux computer uses setup")
	}
	c := scratchCache(t)
	fetched := now.Add(-48 * time.Hour)
	writeFile(t, filepath.Join(c.Default, "http-v2/a/body"), 300, fetched)

	if r := linkOne(t, c, Options{Busy: idleTools, DryRun: true}); r.Action != "would move and link" || Linked(c) || exists(c.Path) {
		t.Fatalf("dry run changed something or misreported: %+v", r)
	}
	if r := linkOne(t, c, Options{Busy: idleTools}); r.Error != "" || r.Action != "moved and linked" {
		t.Fatalf("link: %+v", r)
	}
	info, err := os.Stat(filepath.Join(c.Path, "http-v2/a/body"))
	if err != nil || info.Size() != 300 || !info.ModTime().Equal(fetched) {
		t.Fatalf("the moved file is %v (%v), want 300 bytes from %v", info, err, fetched)
	}
	if target, err := os.Readlink(c.Default); err != nil || target != c.Path {
		t.Fatalf("default folder is not a link to the location: %q %v", target, err)
	}
	if exists(c.Default + ".moved") {
		t.Error("the old copy was left on the internal disk")
	}
	writeFile(t, filepath.Join(c.Default, "new"), 10, now)
	if !exists(filepath.Join(c.Path, "new")) {
		t.Error("a new download did not land in the location")
	}
	if r := linkOne(t, c, Options{Busy: idleTools}); r.Action != "already linked" {
		t.Errorf("a second run did %q, want nothing", r.Action)
	}
}

// Intent: a tool that has not downloaded anything yet still writes to the drive
// the first time it does.
func TestLinkPreparesACacheNotMadeYet(t *testing.T) {
	c := scratchCache(t)
	if Linked(c) {
		t.Fatal("a missing default folder would be made on the internal disk")
	}
	if r := linkOne(t, c, Options{Busy: idleTools, DryRun: true}); r.Action != "would link" || exists(c.Path) {
		t.Fatalf("dry run changed something or misreported: %+v", r)
	}
	if r := linkOne(t, c, Options{Busy: idleTools}); r.Error != "" || !Linked(c) {
		t.Fatalf("link: %+v", r)
	}
}

// Intent: moving a cache never pulls it from under a running tool, and never
// repoints a link somebody else set.
func TestLinkLeavesABusyOrForeignFolderAlone(t *testing.T) {
	busy := scratchCache(t)
	writeFile(t, filepath.Join(busy.Default, "body"), 10, now)
	r := linkOne(t, busy, Options{Busy: func(Cache) (bool, error) { return true, nil }})
	if r.Action != "skipped: in use by pip" || Linked(busy) || !exists(filepath.Join(busy.Default, "body")) {
		t.Fatalf("a busy cache was moved: %+v", r)
	}

	foreign := scratchCache(t)
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(foreign.Default), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, foreign.Default); err != nil {
		t.Fatal(err)
	}
	r = linkOne(t, foreign, Options{Busy: idleTools})
	if target, _ := os.Readlink(foreign.Default); r.Error == "" || target != other {
		t.Fatalf("a link set elsewhere was changed to %q: %+v", target, r)
	}
}

// Intent: a folder reached through a link higher up, as uv's is through
// ~/.cache, already is the one location: it is not moved onto itself, and after
// `uv cache clean` removes it, link makes it again.
func TestLinkedThroughAParentLink(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "drive/dot-cache/uv/body"), 10, now)
	if err := os.Symlink(filepath.Join(root, "drive/dot-cache"), filepath.Join(root, ".cache")); err != nil {
		t.Fatal(err)
	}
	c := Cache{Name: "uv", Default: filepath.Join(root, ".cache/uv"), Path: filepath.Join(root, "drive/dot-cache/uv")}
	if r := linkOne(t, c, Options{Busy: idleTools}); r.Action != "already linked" || !exists(filepath.Join(c.Path, "body")) {
		t.Fatalf("got %+v", r)
	}
	if err := os.RemoveAll(c.Path); err != nil {
		t.Fatal(err)
	}
	if r := linkOne(t, c, Options{Busy: idleTools}); r.Error != "" || !Linked(c) {
		t.Fatalf("link after the folder was removed: %+v", r)
	}
}

// Intent (the task's goal): a cleanup that removes a cache's folder under a
// link cannot stop later runs, because the hourly trim makes the empty folder
// again behind every link that leads there.
func TestTrimRecreatesTheMissingFolderBehindCacheLinks(t *testing.T) {
	t.Run("default and also folders link straight to the cache", func(t *testing.T) {
		root := t.TempDir()
		c := Cache{
			Name:    "pnpm",
			Default: filepath.Join(root, "home/Library/pnpm/store"),
			Also:    []string{filepath.Join(root, "tools/.pnpm-store")},
			Path:    filepath.Join(root, "work/offload/.pnpm-store"),
		}
		for _, used := range append([]string{c.Default}, c.Also...) {
			if err := os.MkdirAll(filepath.Dir(used), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(c.Path, used); err != nil {
				t.Fatal(err)
			}
		}
		r := Trim(c, Options{Now: now, Busy: idleTools})
		if r.Error != "" {
			t.Fatalf("trim: %s", r.Error)
		}
		if !Linked(c) {
			t.Fatal("the default folders do not lead to the cache after trim")
		}
		if entries, err := os.ReadDir(c.Path); err != nil || len(entries) != 0 {
			t.Fatalf("the cache folder is %v (%v), want an empty folder", entries, err)
		}
	})

	t.Run("a parent link such as ~/.cache/rod points at the missing folder", func(t *testing.T) {
		root := t.TempDir()
		dotCache := filepath.Join(root, "drive/offload/dot-cache")
		if err := os.MkdirAll(filepath.Join(root, "home/.cache"), 0o755); err != nil {
			t.Fatal(err)
		}
		rod := filepath.Join(root, "home/.cache/rod")
		if err := os.Symlink(filepath.Join(dotCache, "rod"), rod); err != nil {
			t.Fatal(err)
		}
		c := Cache{
			Name:     "rod-browser",
			Default:  filepath.Join(rod, "browser"),
			Path:     filepath.Join(dotCache, "rod/browser"),
			Strategy: Entries, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour,
		}
		r := Trim(c, Options{Now: now})
		if r.Error != "" {
			t.Fatalf("trim: %s", r.Error)
		}
		if info, err := os.Stat(c.Path); err != nil || !info.IsDir() {
			t.Fatalf("the missing folder behind %s is %v (%v), want a folder", rod, info, err)
		}
		if !Linked(c) {
			t.Fatal("the default folder does not reach the cache through the parent link")
		}
	})
}

// Intent: trim changes no link, makes no folder for a tool that never linked
// its default folder, and a dry run makes nothing either.
func TestTrimLeavesUnlinkedAndForeignFoldersAlone(t *testing.T) {
	linked := func(t *testing.T, target string) Cache {
		t.Helper()
		root := t.TempDir()
		used := filepath.Join(root, "home/.cache/uv")
		if err := os.MkdirAll(filepath.Dir(used), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, used); err != nil {
			t.Fatal(err)
		}
		return Cache{Name: "uv", Default: used, Path: filepath.Join(root, "drive/uv")}
	}

	root := t.TempDir()
	c := linked(t, filepath.Join(root, "drive/uv"))
	if r := Trim(c, Options{Now: now, DryRun: true}); r.Error != "" || exists(c.Path) || Linked(c) {
		t.Fatalf("a dry run made the cache folder: %+v", r)
	}

	root = t.TempDir()
	elsewhere := filepath.Join(root, "elsewhere/uv")
	foreign := linked(t, elsewhere)
	if r := Trim(foreign, Options{Now: now}); r.Error != "" || exists(foreign.Path) || exists(elsewhere) {
		t.Fatalf("trim followed a link set elsewhere: %+v", r)
	}

	root = t.TempDir()
	unlinked := Cache{Name: "uv", Default: filepath.Join(root, "home/.cache/uv"), Path: filepath.Join(root, "drive/uv")}
	if r := Trim(unlinked, Options{Now: now}); r.Error != "" || exists(unlinked.Path) {
		t.Fatalf("trim made a cache folder with no link: %+v", r)
	}
}

// Intent (the task's goal): one pnpm store replaces the three, the internal one
// moved to the drive. Their indexes cannot be merged, so a second copy is
// dropped, and a store a program has open is left until it lets go.
func TestThreePnpmStoresBecomeOne(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("link moves folders with macOS's ditto and lsof; a Linux computer uses setup")
	}
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	home, work, tools := filepath.Join(root, "home"), filepath.Join(root, "work"), filepath.Join(root, "tools")
	internal, extra := filepath.Join(home, "Library/pnpm/store"), filepath.Join(tools, ".pnpm-store")
	one := filepath.Join(work, "offload/.pnpm-store")
	writeFile(t, filepath.Join(internal, "v11/index.db"), 10, time.Now().Add(-48*time.Hour))
	writeFile(t, filepath.Join(extra, "v11/index.db"), 20, time.Now().Add(-48*time.Hour))
	var pnpm []Cache
	for _, c := range For(Layout{Home: home, WorkDrive: work, ToolsDrive: tools}) {
		if c.Name == "pnpm" {
			pnpm = append(pnpm, c)
		}
	}
	held, err := os.Open(filepath.Join(extra, "v11/index.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range LinkAll(pnpm, Options{}) {
		if r.Error != "" {
			t.Fatal(r.Error)
		}
	}
	if Linked(pnpm[0]) {
		t.Error("a store with an open file was replaced")
	}
	held.Close()
	LinkAll(pnpm, Options{})
	if !Linked(pnpm[0]) {
		t.Fatal("not linked")
	}
	for _, folder := range []string{internal, extra, one} {
		// The internal store was moved first; the other copy did not overwrite it.
		if info, err := os.Stat(filepath.Join(folder, "v11/index.db")); err != nil || info.Size() != 10 {
			t.Errorf("%s: %v", folder, err)
		}
	}
}

// Intent (the daily record copy): cache trimming never touches the Backups
// folder of either drive, so no rule holds it or sits inside it.
func TestNoCacheRuleReachesBackups(t *testing.T) {
	for _, c := range For(Layout{Home: "/Users/example", WorkDrive: "/Volumes/work", ToolsDrive: "/Volumes/tools"}) {
		for _, path := range append([]string{c.Path, c.Default}, c.Also...) {
			for _, backups := range []string{"/Volumes/work/Backups", "/Volumes/tools/Backups"} {
				if path != "" && (strings.HasPrefix(path+"/", backups+"/") || strings.HasPrefix(backups+"/", path+"/")) {
					t.Errorf("%s reaches %s: %s", c.Name, backups, path)
				}
			}
		}
	}
}
