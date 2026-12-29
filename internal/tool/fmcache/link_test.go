package fmcache

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
)

// Intent: status never calls a cache bounded while its tool still writes to its
// own folder, and link puts that right (AGENTS.md, shared cache rule: one
// location that every shell, runner and task uses). A mistyped dry run changes
// nothing.
func TestStatusNamesAnUnlinkedFolderUntilLinkFixesIt(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("link is for a Mac: it moves folders with ditto")
	}
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	used := filepath.Join(root, "Caches/pip")
	writeOld(t, filepath.Join(used, "body"), 500)
	caches := []cachetrim.Cache{{Name: "pip", Default: used, Path: filepath.Join(root, "drive/pip-cache"), Strategy: cachetrim.Files, Cap: 1000}}
	call := func(line string, wantCode int, wants ...string) {
		t.Helper()
		var out strings.Builder
		if code := run(strings.Fields(line), fixed(caches), now, nil, &out); code != wantCode {
			t.Fatalf("%q exited %d: %s", line, code, out.String())
		}
		for _, want := range wants {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%q output missing %q:\n%s", line, want, out.String())
			}
		}
	}

	call("status", 0, "default not linked")
	call("link --dryrun", 2, "error: ")
	call("link --dry-run=false", 2, "error: ")
	call("link --dry-run", 0, "dry_run: true", "would move and link")
	if info, err := os.Lstat(used); err != nil || !info.IsDir() {
		t.Fatalf("a dry run or a mistyped one changed the folder: %v %v", info, err)
	}
	call("link", 0, "dry_run: false", "moved and linked")
	call("status", 0, "500 B,1000 B,under cap")

	// docs/cache.md: on a Linux computer setup links the folders, so link says so.
	was := goos
	goos = "linux"
	t.Cleanup(func() { goos = was })
	call("link --dry-run", 1, "setup links the folders")
}
