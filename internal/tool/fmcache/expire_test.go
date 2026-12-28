package fmcache

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
	"github.com/kayis-rahman/ft-axi/internal/cleanup"
)

// Intent (the task's goal): when under the floor is free, the hourly job deletes
// the oldest build folders early and then tells the captain: once by a
// notification, and in `cache notice` until it has been read there.
func TestTrimDeletesEarlyAndTellsOnce(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("build folders are expired only on a Mac")
	}
	t.Setenv("HOME", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	build := filepath.Join(root, "BuildCache/aaaa1111/out")
	writeOld(t, build, 500)
	file, err := cleanup.NoticeFile()
	if err != nil {
		t.Fatal(err)
	}
	var told []string
	// Later than the folder's status time, which is the real clock's.
	later := time.Now().Add(2 * time.Hour)
	was := expire
	t.Cleanup(func() { expire = was })
	expire = func(time.Time, []cachetrim.Cache) (*expiry, error) {
		return &expiry{
			options: cleanup.Options{
				Now: later, Drives: []cleanup.Drive{{Root: root}}, Floor: 1000, Use: cleanup.ReadUse,
				// A drive 1200 bytes large: what the folder holds is not free.
				Free: func(string) (int64, error) {
					if _, err := os.Stat(build); err == nil {
						return 700, nil
					}
					return 900, nil
				},
			},
			notices: file,
			notify:  func(text string) error { told = append(told, text); return nil },
		}, nil
	}
	call := func(line string, wants ...string) string {
		t.Helper()
		var out strings.Builder
		if code := run(strings.Fields(line), fixed(nil), later, nil, &out); code != 0 {
			t.Fatalf("%q exited %d: %s", line, code, out.String())
		}
		for _, want := range wants {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%q output missing %q:\n%s", line, want, out.String())
			}
		}
		return out.String()
	}

	call("trim --dry-run", "would_expire", "low space")
	if _, err := os.Stat(build); err != nil || len(told) != 0 {
		t.Fatalf("a dry run deleted or told: %v %q", err, told)
	}
	call("trim", "expired", "low space")
	if _, err := os.Stat(build); !os.IsNotExist(err) {
		t.Fatalf("the folder stayed: %v", err)
	}
	// Still under the floor an hour later, with nothing left: said once a day.
	call("trim")
	if len(told) != 1 || !strings.Contains(told[0], "deleted 1 build folders or caches early (500 B)") || !strings.Contains(told[0], "Still under the 1000 B floor") {
		t.Fatalf("told %q", told)
	}
	call("notice", "deleted 1 build folders or caches early")
	call("notice", "0 new low-space notices")
}
