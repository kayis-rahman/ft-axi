package fmcache

import (
	"fmt"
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
	// As asked for the daily record copy, its copies are never trimmed, however
	// old or low the drive.
	copied := filepath.Join(root, "Backups/example/2026-01-01/firstmate.db")
	writeOld(t, copied, 500)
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
				// The record lists no task, so the folder is no open task's.
				Tasks: func() (map[string]bool, error) { return map[string]bool{}, nil },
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
	if _, err := os.Stat(copied); err != nil {
		t.Fatalf("a kept copy went: %v", err)
	}
	// Still under the floor an hour later, with nothing left: said once a day.
	call("trim")
	if len(told) != 1 || !strings.Contains(told[0], "deleted 1 build folders or caches early (500 B)") || !strings.Contains(told[0], "Still under the 1000 B floor") ||
		!strings.HasSuffix(told[0], " Deleted: BuildCache/aaaa1111.") {
		t.Fatalf("told %q", told)
	}
	call("notice", "deleted 1 build folders or caches early")
	call("notice", "0 new disk space notices")
}

// Intent (the task's goal): a Mac with no extra drive trims its caches early
// below the floor and tells the captain, and one that names a drive does not
// put that floor on its internal disk, even with the drive unplugged.
func TestFloorWithNoDriveIsForTheInternalDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("space is kept free only on a Mac")
	}
	for _, c := range []struct {
		name, settings string
		kept           bool
	}{
		{"no drive named", `{"cache":{"free_floor_gb":15}}`, false},
		{"named drive missing", `{"cache":{"free_floor_gb":15,"work_drive":"/Volumes/not-here"}}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			file := filepath.Join(home, ".config/ft-axi/settings.json")
			writeOld(t, file, 0)
			if err := os.WriteFile(file, []byte(c.settings), 0o600); err != nil {
				t.Fatal(err)
			}
			cached := filepath.Join(home, "Library/Caches/pip/wheel")
			writeOld(t, cached, 500)
			caches := []cachetrim.Cache{{Name: "pip", Path: filepath.Dir(cached), Strategy: cachetrim.Files, Cap: 1 << 30, Trim: 1}}

			e, err := systemExpiry(now, caches)
			if err != nil {
				t.Fatal(err)
			}
			// A full disk, whatever this Mac holds.
			e.options.Free = func(string) (int64, error) { return 5 << 30, nil }
			var told []string
			e.notify = func(text string) error { told = append(told, text); return nil }
			var out strings.Builder
			if err := runExpiry(&out, e, false, nil); err != nil {
				t.Fatal(err)
			}
			_, err = os.Stat(cached)
			if c.kept {
				if err != nil || len(told) != 0 {
					t.Errorf("trimmed or told: %v %q\n%s", err, told, out.String())
				}
			} else if !os.IsNotExist(err) || len(told) != 1 || !strings.Contains(told[0], "Still under the 15.0 GB floor") {
				t.Errorf("not trimmed and told: %v %q\n%s", err, told, out.String())
			}
		})
	}
}

// Intent (the task's goal): the hourly job reaches the Infinitary app's working
// copies on a Mac with no extra drive, and not on one that names a drive.
func TestWorkingCopiesAreReachedWithNoDrive(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("space is kept free only on a Mac")
	}
	for settings, reached := range map[string]bool{
		`{"cache":{"free_floor_gb":15}}`:                                   true,
		`{"cache":{"free_floor_gb":15,"tools_drive":"/Volumes/not-here"}}`: false,
	} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		file := filepath.Join(home, ".config/ft-axi/settings.json")
		writeOld(t, file, 0)
		if err := os.WriteFile(file, []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
		e, err := systemExpiry(now, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := ""
		if reached {
			want = filepath.Join(home, "Library/Application Support/infinitary/work/worktrees")
		}
		if e.options.Worktrees != want {
			t.Errorf("%s: working copies %q, want %q", settings, e.options.Worktrees, want)
		}
	}
}

// Intent (the task's goal): the work drive's top folder is the administrator's,
// so the hourly job archives that drive's videos under its offload folder.
func TestWorkDriveVideosMoveWithoutWritingItsTopFolder(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("temporary files are expired only on a Mac")
	}
	home, work := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	file := filepath.Join(home, ".config/ft-axi/settings.json")
	writeOld(t, file, 0)
	if err := os.WriteFile(file, fmt.Appendf(nil, `{"cache":{"temp_days":3,"work_drive":%q}}`, work), 0o600); err != nil {
		t.Fatal(err)
	}
	take := filepath.Join(work, "tmp/TestPicture1/take.mp4")
	writeOld(t, take, 7)
	if err := os.Mkdir(filepath.Join(work, "offload"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(work, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(work, 0o755) })

	e, err := systemExpiry(time.Now().Add(96*time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runExpiry(&out, e, false, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Dir(take)); !os.IsNotExist(err) {
		t.Errorf("the temporary folder stayed: %v\n%s", err, out.String())
	}
	if info, err := os.Stat(filepath.Join(work, "offload/Archive/temp-videos/TestPicture1/take.mp4")); err != nil || info.Size() != 7 {
		t.Errorf("the video was not archived: %v", err)
	}
}
