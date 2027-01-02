//go:build darwin

package cleanup

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
)

// Times are read from the files, so a test ages them by moving the clock.
var later = time.Now().Add(48 * time.Hour)

func write(t *testing.T, path string, size int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// touch dates a file as written while the moved clock runs.
func touch(t *testing.T, path string, ago time.Duration) {
	t.Helper()
	when := later.Add(-ago)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func there(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func drive(t *testing.T) Drive {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return Drive{Root: root, Temp: filepath.Join(root, "tmp")}
}

func options(d Drive) Options {
	return Options{Now: later, Drives: []Drive{d}, Use: ReadUse, Free: FreeBytes,
		Tasks: func() (map[string]bool, error) { return map[string]bool{}, nil }}
}

// record makes a task record with the columns the app's tasks table has that
// are read here.
func record(t *testing.T, rows string) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "firstmate.db")
	sql := "create table tasks (id text primary key, title text not null, status text not null, key text);" +
		"insert into tasks (id, title, status, key) values " + rows + ";"
	if out, err := exec.Command("/usr/bin/sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return db
}

func mustRun(t *testing.T, opt Options) Report {
	t.Helper()
	rep, err := Run(opt)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func start(t *testing.T, held, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	// A shell leaves its child running when only it is killed.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	// A program opens its files after it starts.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if use, err := ReadUse(); err == nil && use.Holds(held) {
			return
		}
	}
	t.Logf("%s does not show as using %s", name, held)
}

// Intent (the task's goal): a task's BuildCache folder is deleted when the task
// finishes, and after 24 hours unused even while the task is open. Never
// BuildCache/home.
func TestFinishedAndUnusedBuildFoldersGo(t *testing.T) {
	d := drive(t)
	cache := filepath.Join(d.Root, "BuildCache")
	paths := map[string]string{}
	for _, name := range []string{"aaaa1111", "IRON-9", "bbbb2222", "cccc3333", "dddd4444", "home"} {
		paths[name] = write(t, filepath.Join(cache, name, "dd/build.o"), 100)
	}
	// Both are open tasks' folders; one was written an hour ago.
	touch(t, paths["bbbb2222"], time.Hour)
	touch(t, paths["aaaa1111"], time.Hour)
	touch(t, paths["IRON-9"], time.Hour)
	db := record(t, "('aaaa1111','t','done','SCR-1'), ('e5','t','dropped','IRON-9'), ('bbbb2222','t','active','SCR-2'), ('cccc3333','t','open','SCR-3')")

	opt := options(d)
	opt.BuildIdle = 24 * time.Hour
	opt.Tasks = func() (map[string]bool, error) { return Tasks(db) }
	rep := mustRun(t, opt)

	for name, want := range map[string]bool{
		"aaaa1111": false, // done, though written an hour ago
		"IRON-9":   false, // dropped, named by its key
		"bbbb2222": true,  // open and used an hour ago
		"cccc3333": false, // open and unused for two days
		"dddd4444": false, // no task, unused for two days
		"home":     true,
	} {
		if got := there(paths[name]); got != want {
			t.Errorf("%s still there: %v, want %v (%+v)", name, got, want, rep)
		}
	}
	if rep.Freed() != 400 {
		t.Errorf("freed %d, want the four folders' 400", rep.Freed())
	}
}

// Intent: the same goal. With the record unreadable no task counts as
// finished, so a folder in use within the day stays.
func TestUnreadableTaskRecordOnlyExpiresUnused(t *testing.T) {
	d := drive(t)
	recent := write(t, filepath.Join(d.Root, "BuildCache/aaaa1111/a"), 1)
	touch(t, recent, time.Hour)
	old := write(t, filepath.Join(d.Root, "BuildCache/bbbb2222/a"), 1)
	opt := options(d)
	opt.BuildIdle = 24 * time.Hour
	opt.Tasks = func() (map[string]bool, error) { return Tasks(filepath.Join(d.Root, "none.db")) }
	rep := mustRun(t, opt)
	if !there(recent) || there(old) || len(rep.Warnings) != 1 {
		t.Errorf("recent there %v, old there %v, warnings %q", there(recent), there(old), rep.Warnings)
	}
}

// Intent (the task's goal): never a folder with an open program.
func TestFolderWithAProgramStays(t *testing.T) {
	d := drive(t)
	cache := filepath.Join(d.Root, "BuildCache")
	works := write(t, filepath.Join(cache, "works/a"), 1)
	reads := write(t, filepath.Join(cache, "reads/log"), 1)
	named := write(t, filepath.Join(cache, "named/a"), 1)
	// "name" is a prefix of "named" and is used by nothing.
	prefix := write(t, filepath.Join(cache, "name/a"), 1)
	inTemp := write(t, filepath.Join(d.Temp, "held/log"), 1)
	start(t, filepath.Dir(works), filepath.Dir(works), "/bin/sleep", "60")
	start(t, reads, d.Root, "/usr/bin/tail", "-f", reads)
	start(t, filepath.Dir(named), d.Root, "/bin/sh", "-c", "/bin/sleep 60; :", filepath.Dir(named))
	start(t, inTemp, d.Root, "/usr/bin/tail", "-f", inTemp)

	opt := options(d)
	opt.BuildIdle, opt.TempAge = 24*time.Hour, 24*time.Hour
	opt.Tasks = func() (map[string]bool, error) { return map[string]bool{"works": true}, nil }
	mustRun(t, opt)
	for _, path := range []string{works, reads, named, inTemp} {
		if !there(path) {
			t.Errorf("%s was deleted under a running program", path)
		}
	}
	if there(prefix) {
		t.Error("a folder no program uses stayed")
	}
}

// Intent: never delete from under a mounted volume or an attached disk image;
// their holders can run as another user, which lsof does not show.
func TestFolderWithADiskImageStays(t *testing.T) {
	d := drive(t)
	cache := filepath.Join(d.Root, "BuildCache")
	image := filepath.Join(cache, "backs/disk.dmg")
	mount := filepath.Join(cache, "mounts/volume")
	elsewhere := filepath.Join(d.Root, "elsewhere")
	for _, dir := range []string{filepath.Dir(image), mount, elsewhere} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(d.Root, "other.dmg")
	for file, at := range map[string]string{image: elsewhere, other: mount} {
		if out, err := exec.Command("hdiutil", "create", "-size", "2m", "-fs", "HFS+", "-volname", "ftaxitest", file).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if out, err := exec.Command("hdiutil", "attach", "-nobrowse", "-mountpoint", at, file).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		t.Cleanup(func() { _ = exec.Command("hdiutil", "detach", "-force", at).Run() })
	}
	marker := write(t, filepath.Join(mount, "keep"), 1)
	// lsof shows an image whose holder runs as this user, so the list of attached
	// images is checked by itself.
	if listed, err := attachedImages(); err != nil || !slices.Contains(listed, image) {
		t.Errorf("attached images %q, %v: want %s", listed, err, image)
	}

	opt := options(d)
	opt.BuildIdle = 24 * time.Hour
	mustRun(t, opt)
	if !there(image) || !there(marker) {
		t.Errorf("image there %v, file on the mounted volume there %v", there(image), there(marker))
	}
}

// Intent (the task's goal, and the standing rule to archive a video by moving
// and never delete one): temporary files on the work drive go after 3 days.
func TestOldTemporaryFilesGoAndVideosMove(t *testing.T) {
	d := drive(t)
	oldDir := write(t, filepath.Join(d.Temp, "go-build1/x"), 10)
	oldFile := write(t, filepath.Join(d.Temp, "p.txt"), 10)
	take := write(t, filepath.Join(d.Temp, "shoot/takes/one.MP4"), 7)
	loose := write(t, filepath.Join(d.Temp, "loose.mov"), 3)
	fresh := write(t, filepath.Join(d.Temp, "live/x"), 10)
	build := write(t, filepath.Join(d.Root, "BuildCache/aaaa1111/out/a.mov"), 5)
	// A folder of that name was archived before.
	write(t, filepath.Join(d.Root, "Archive/build-videos/aaaa1111/out/a.mov"), 1)

	opt := options(d)
	opt.Now = later.Add(48 * time.Hour) // four days
	touch(t, fresh, 0)                  // written 2 days before this clock
	opt.TempAge, opt.BuildIdle = 72*time.Hour, 24*time.Hour
	// A registered cache that lives in tmp is left to its own size cap.
	shared := filepath.Join(d.Temp, "node-compile-cache")
	touch(t, write(t, filepath.Join(shared, "v/entry"), 1), 90*time.Hour)
	opt.Caches = []cachetrim.Cache{{Name: "node", Path: shared}}
	mustRun(t, opt)

	for _, gone := range []string{oldDir, oldFile, take, loose, build} {
		if there(gone) {
			t.Errorf("%s stayed", gone)
		}
	}
	if !there(fresh) {
		t.Error("a file two days old went")
	}
	if !there(filepath.Join(shared, "v/entry")) {
		t.Error("a registered cache went with the temporary files")
	}
	for path, size := range map[string]int64{
		"Archive/temp-videos/shoot/takes/one.MP4":   7,
		"Archive/temp-videos/loose.mov":             3,
		"Archive/build-videos/aaaa1111/out/a.mov":   1,
		"Archive/build-videos/aaaa1111/out/a-2.mov": 5,
	} {
		if info, err := os.Stat(filepath.Join(d.Root, path)); err != nil || info.Size() != size {
			t.Errorf("%s: %v, want %d bytes", path, err, size)
		}
	}
}

// filled stands for a drive of the given size whose free space is what its
// files leave.
func filled(size int64) func(string) (int64, error) {
	return func(root string) (int64, error) {
		free := size
		err := filepath.WalkDir(root, func(_ string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			info, err := e.Info()
			if err == nil {
				free -= info.Size()
			}
			return err
		})
		return free, err
	}
}

// Intent (the task's goal): when under the floor is free, delete the oldest
// build folders and caches early, and no more than needed.
func TestLowSpaceTakesTheOldestFirst(t *testing.T) {
	d := drive(t)
	cache := filepath.Join(d.Root, "BuildCache")
	oldest := write(t, filepath.Join(cache, "a/f"), 100)
	newer := write(t, filepath.Join(cache, "b/f"), 100)
	now := write(t, filepath.Join(cache, "c/f"), 100)
	cached := write(t, filepath.Join(d.Root, "cache/npm/old"), 100)
	touch(t, oldest, 5*time.Hour)
	touch(t, newer, 3*time.Hour)
	touch(t, now, time.Minute)
	touch(t, cached, 2*time.Hour)
	// Folder times are older than their files'.
	for name, ago := range map[string]time.Duration{"a": 5 * time.Hour, "b": 3 * time.Hour, "c": time.Minute} {
		touch(t, filepath.Join(cache, name), ago)
	}
	opt := options(d)
	// Folder status times are the real clock's, two days before the test's.
	opt.BuildIdle = 100 * time.Hour
	opt.Free = filled(1000)
	opt.Floor = 700 // 600 free now
	opt.Caches = []cachetrim.Cache{{Name: "npm", Path: filepath.Dir(cached), Strategy: cachetrim.Files, Cap: 1000, Trim: 50, MinAge: time.Hour}}

	dry := opt
	dry.DryRun = true
	rep := mustRun(t, dry)
	if !there(oldest) || len(rep.Removed) != 1 || rep.Removed[0].Path != filepath.Dir(oldest) {
		t.Fatalf("dry run: there %v, would remove %+v", there(oldest), rep.Removed)
	}

	rep = mustRun(t, opt)
	if there(oldest) || !there(newer) || !there(cached) || !rep.Low || rep.Short {
		t.Fatalf("one folder was enough: oldest %v newer %v cache %v %+v", there(oldest), there(newer), there(cached), rep)
	}

	opt.Floor = 2000 // more than the drive holds
	rep = mustRun(t, opt)
	if there(newer) || there(cached) || !there(now) || !rep.Short {
		t.Fatalf("newer %v, cache under its ceiling %v, folder used a minute ago %v, short %v", there(newer), there(cached), there(now), rep.Short)
	}
}

// Intent (the task's goal): low space leaves an open task's build folder,
// however long it has rested, and takes a finished task's and an unowned one.
// The notice names what went.
func TestLowSpaceLeavesOpenTasks(t *testing.T) {
	d := drive(t)
	paths := map[string]string{}
	for name, ago := range map[string]time.Duration{"aaaa1111": 9 * time.Hour, "SCR-2": 8 * time.Hour, "cccc3333": 7 * time.Hour, "dddd4444": 3 * time.Hour} {
		paths[name] = write(t, filepath.Join(d.Root, "BuildCache", name, "f"), 100)
		touch(t, paths[name], ago)
		touch(t, filepath.Dir(paths[name]), ago)
	}
	db := record(t, "('aaaa1111','t','running','SCR-1'), ('e5','t','review','SCR-2'), ('cccc3333','t','done','SCR-3')")
	opt := options(d)
	opt.Tasks = func() (map[string]bool, error) { return Tasks(db) }
	opt.Free, opt.Floor = filled(1000), 2000

	// With the record unreadable any folder may be an open task's.
	blind := opt
	blind.Tasks = func() (map[string]bool, error) { return Tasks(filepath.Join(d.Root, "none.db")) }
	rep := mustRun(t, blind)
	if len(rep.Removed) != 0 || len(rep.Warnings) != 1 || !rep.Short {
		t.Fatalf("no record: %+v", rep)
	}

	rep = mustRun(t, opt)
	for name, want := range map[string]bool{"aaaa1111": true, "SCR-2": true, "cccc3333": false, "dddd4444": false} {
		if got := there(paths[name]); got != want {
			t.Errorf("%s still there: %v, want %v (%+v)", name, got, want, rep)
		}
	}
	text, err := Record(filepath.Join(t.TempDir(), "n.json"), rep, opt.Floor, later)
	if err != nil || !strings.HasSuffix(text, " Deleted: BuildCache/cccc3333, BuildCache/dddd4444.") {
		t.Errorf("notice %q, %v", text, err)
	}
}

func chtimes(t *testing.T, path string, when time.Time) {
	t.Helper()
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}
