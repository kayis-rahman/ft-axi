// Package cleanup deletes what the size caps do not reach: tasks' build
// folders, old temporary files, old Claude conversations and, when a drive runs
// low, the oldest of the build folders and caches before their time, and on a
// computer with no extra drive the packages and build output of idle working
// copies. It also warns of a task whose temporary folder has grown large.
package cleanup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
)

// minIdle is how long a build folder rests before low space may take it.
const minIdle = time.Hour

// Why an item was removed.
const (
	Finished = "task finished"
	Unused   = "unused"
	LowSpace = "low space"
	Old      = "old temporary file"
	History  = "old Claude history"
)

var videoExtensions = []string{".mp4", ".mov", ".m4v", ".mkv", ".webm", ".avi"}

// Drive is one extra drive: its root, under which BuildCache sits.
type Drive struct {
	Root string
	// Archive is where the drive's videos move to, "" for Archive under Root. It
	// must be on the same volume: a video is renamed there, never copied.
	Archive string
	// Temp is the drive's temporary folder, "" where it has none.
	Temp string
	// Internal is the disk of a computer with no extra drive, Root a folder on
	// it. It has no BuildCache of tasks, and every cache on its volume is on it.
	Internal bool
}

// Options say what to clean and how to read the computer.
type Options struct {
	Now    time.Time
	DryRun bool
	Drives []Drive
	// BuildIdle, TempAge and Floor are zero where that rule is off.
	BuildIdle time.Duration
	TempAge   time.Duration
	Floor     int64
	// History is Claude Code's projects folder; it and HistoryAge are zero
	// where that rule is off.
	History    string
	HistoryAge time.Duration
	// TaskTemps is the folder that holds one folder per task, each with its
	// temp folder; one past TempWarn bytes is reported.
	TaskTemps string
	TempWarn  int64
	TaskKeys  func() (map[string]string, error)
	// Worktrees holds the app's working copies, "" where low space leaves them
	// alone.
	Worktrees string
	// Caches may be trimmed early when a drive is under Floor.
	Caches []cachetrim.Cache
	// Tasks says for each task's id and key, lower case, whether it is done or
	// dropped.
	Tasks func() (map[string]bool, error)
	Use   func() (Use, error)
	Free  func(folder string) (int64, error)
	// Busy is passed to the caches' trim; nil uses pgrep.
	Busy func(cachetrim.Cache) (bool, error)
}

// Item is one folder, file or cache that was removed, or on a dry run would be.
type Item struct {
	Path string
	// Name is what a notice calls it.
	Name string
	Why  string
	Size int64
	// Videos counts the videos moved to the drive's archive folder first.
	Videos int
}

// Report is what a run did.
type Report struct {
	Removed []Item
	// Kept names what was due but left, and why.
	Kept     []string
	Warnings []string
	// Low is set when a drive was under the floor at the start, and Short when
	// one still is at the end. Free is the least free space then.
	Low, Short bool
	Free       int64
	// Large is each task temporary folder past the warning size.
	Large []LargeTemp
}

// LargeTemp is one task's temporary folder past the warning size.
type LargeTemp struct {
	// Task is the task's key, or its folder's name where the key is unknown.
	Task, Path string
	Size       int64
}

// Freed is the bytes the removed items held.
func (r Report) Freed() (n int64) {
	for _, it := range r.Removed {
		n += it.Size
	}
	return n
}

// FreeBytes is the space an ordinary program can still write on the drive that
// holds folder.
func FreeBytes(folder string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(folder, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

type run struct {
	Options
	Report
	// planned is what a dry run would have freed from each drive.
	planned map[string]int64
	// finished is Tasks' reading, nil where it could not be read.
	finished map[string]bool
}

// Run applies the rules that are on. A failure to read what programs are doing
// stops all deleting.
func Run(opt Options) (Report, error) {
	r := &run{Options: opt, planned: map[string]int64{}}
	// lsof names real paths.
	r.Drives = slices.Clone(opt.Drives)
	for i := range r.Drives {
		d := &r.Drives[i]
		if real, err := filepath.EvalSymlinks(d.Root); err == nil {
			d.Root = real
		}
		if real, err := filepath.EvalSymlinks(d.Temp); d.Temp != "" && err == nil {
			d.Temp = real
		}
	}
	var errs []error
	// The warning deletes nothing, so it needs no reading of the programs.
	if r.TempWarn > 0 {
		errs = append(errs, r.largeTemps())
	}
	if _, err := r.Use(); err != nil {
		return r.Report, errors.Join(append(errs, fmt.Errorf("nothing deleted: what programs have open cannot be read: %w", err))...)
	}
	if r.BuildIdle > 0 || r.Floor > 0 {
		r.readTasks()
	}
	if r.BuildIdle > 0 {
		errs = append(errs, r.builds())
	}
	if r.TempAge > 0 {
		errs = append(errs, r.temp())
	}
	if r.HistoryAge > 0 {
		errs = append(errs, r.history())
	}
	if r.Floor > 0 {
		errs = append(errs, r.floor())
	}
	return r.Report, errors.Join(errs...)
}

type folder struct {
	drive, path, name string
}

// buildFolders lists the tasks' folders. BuildCache/home holds the shared
// caches and is never one of them.
func (r *run) buildFolders() (list []folder, err error) {
	for _, d := range r.Drives {
		if d.Internal {
			continue
		}
		root := filepath.Join(d.Root, "BuildCache")
		entries, readErr := os.ReadDir(root)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			err = errors.Join(err, readErr)
			continue
		}
		for _, e := range entries {
			// A link's target is not this folder's to delete.
			if !e.IsDir() || strings.EqualFold(e.Name(), "home") {
				continue
			}
			list = append(list, folder{d.Root, filepath.Join(root, e.Name()), e.Name()})
		}
	}
	return list, err
}

func (r *run) readTasks() {
	err := errors.New("no task record")
	if r.Tasks != nil {
		r.finished, err = r.Tasks()
	}
	if err != nil {
		r.finished = nil
		r.Warnings = append(r.Warnings, "which tasks are open is unknown, so low space takes no build folder and only unused ones go: "+err.Error())
	}
}

func (r *run) builds() error {
	list, err := r.buildFolders()
	cutoff := r.Now.Add(-r.BuildIdle)
	for _, f := range list {
		why, newer := Unused, cutoff
		if r.finished[strings.ToLower(f.name)] {
			why, newer = Finished, time.Time{}
		}
		t, scanErr := scan(f.path, newer)
		if scanErr != nil {
			r.Kept = append(r.Kept, fmt.Sprintf("%s: %v", f.path, scanErr))
			continue
		}
		if t.recent {
			continue
		}
		err = errors.Join(err, r.remove(f, t, why))
	}
	return err
}

// remove deletes a build folder that no program uses, after moving its videos.
func (r *run) remove(f folder, t tree, why string) error {
	// Read again for each folder: a build may have started since the last one.
	use, err := r.Use()
	if err != nil {
		return err
	}
	if use.Holds(f.path) {
		r.Kept = append(r.Kept, f.path+": a program is using it")
		return nil
	}
	item := Item{Path: f.path, Name: "BuildCache/" + f.name, Why: why}
	return r.delete(f.drive, filepath.Join("build-videos", f.name), item, t)
}

// delete removes item's path, a folder or a file. A video is never deleted: it
// moves to the folder kind of the drive's archive folder.
func (r *run) delete(drive, kind string, item Item, t tree) error {
	path := item.Path
	item.Size, item.Videos = t.size, len(t.videos)
	for _, v := range t.videos {
		item.Size -= v.size
	}
	if !r.DryRun {
		for _, v := range t.videos {
			rel, err := filepath.Rel(path, v.path)
			if err != nil {
				return err
			}
			if err := move(v.path, filepath.Join(r.archive(drive), kind, rel)); err != nil {
				r.Kept = append(r.Kept, fmt.Sprintf("%s: a video could not be moved out: %v", path, err))
				return err
			}
		}
		if err := cachetrim.RemoveTree(path); err != nil {
			return err
		}
	}
	r.planned[drive] += item.Size
	r.Removed = append(r.Removed, item)
	return nil
}

// archive is where the videos of the drive at root move to.
func (r *run) archive(root string) string {
	for _, d := range r.Drives {
		if d.Root == root && d.Archive != "" {
			return d.Archive
		}
	}
	return filepath.Join(root, "Archive")
}

// move renames from to to, or to a numbered name where to is taken.
func move(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	ext := filepath.Ext(to)
	base := strings.TrimSuffix(to, ext)
	for n := 2; ; n++ {
		if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			return os.Rename(from, to)
		} else if err != nil {
			return err
		}
		to = fmt.Sprintf("%s-%d%s", base, n, ext)
	}
}

func (r *run) temp() error {
	var errs []error
	for _, d := range r.Drives {
		if d.Temp == "" {
			continue
		}
		entries, err := os.ReadDir(d.Temp)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		// One reading for the whole folder: it can hold thousands of entries.
		use, err := r.Use()
		if err != nil {
			return err
		}
		cutoff := r.Now.Add(-r.TempAge)
		for _, e := range entries {
			path := filepath.Join(d.Temp, e.Name())
			t, err := scan(path, cutoff)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				r.Kept = append(r.Kept, fmt.Sprintf("%s: %v", path, err))
				continue
			}
			if t.recent || use.Holds(path) || r.holdsCache(path) {
				continue
			}
			errs = append(errs, r.delete(d.Root, filepath.Join("temp-videos", e.Name()), Item{Path: path, Name: e.Name(), Why: Old}, t))
		}
	}
	return errors.Join(errs...)
}

// holdsCache reports whether a registered cache is path or lives inside it.
// The cache's own size cap looks after it, and its root folder stays.
func (r *run) holdsCache(path string) bool {
	for _, c := range r.Caches {
		if real, err := filepath.EvalSymlinks(c.Path); err == nil && (real == path || within(path, real)) {
			return true
		}
	}
	return false
}

// low lists the drives under the floor. A dry run counts what it would free.
func (r *run) low() (map[string]bool, error) {
	low := map[string]bool{}
	least := int64(-1)
	for _, d := range r.Drives {
		free, err := r.Options.Free(d.Root)
		if err != nil {
			return nil, err
		}
		if r.DryRun {
			free += r.planned[d.Root]
		}
		if least < 0 || free < least {
			least = free
		}
		if free < r.Floor {
			low[d.Root] = true
		}
	}
	r.Report.Free = max(least, 0)
	return low, nil
}

// floor takes the oldest resting build folders of no open task, then idle
// working copies' packages and build output, then trims the caches, until no
// drive is under the floor.
func (r *run) floor() error {
	low, err := r.low()
	if err != nil || len(low) == 0 {
		return err
	}
	r.Low = true

	type candidate struct {
		folder
		tree
	}
	var list []folder
	if r.finished != nil {
		list, err = r.buildFolders()
	}
	var candidates []candidate
	for _, f := range list {
		// A dry run has not deleted what an earlier rule listed.
		if !low[f.drive] || slices.ContainsFunc(r.Removed, func(it Item) bool { return it.Path == f.path }) {
			continue
		}
		// An open task may be waiting for days with no program in its folder.
		if finished, known := r.finished[strings.ToLower(f.name)]; known && !finished {
			r.Kept = append(r.Kept, f.path+": its task is still open")
			continue
		}
		t, scanErr := scan(f.path, time.Time{})
		if scanErr != nil {
			r.Kept = append(r.Kept, fmt.Sprintf("%s: %v", f.path, scanErr))
			continue
		}
		if t.newest.Before(r.Now.Add(-minIdle)) {
			candidates = append(candidates, candidate{f, t})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].newest.Before(candidates[j].newest) })
	for _, c := range candidates {
		if low[c.drive] {
			err = errors.Join(err, r.remove(c.folder, c.tree, LowSpace))
			var lowErr error
			if low, lowErr = r.low(); lowErr != nil {
				return errors.Join(err, lowErr)
			}
		}
	}

	low, worktreeErr := r.clearWorktrees(low)
	err = errors.Join(err, worktreeErr)

	for _, c := range r.Caches {
		if len(low) == 0 {
			break
		}
		drive := ""
		for _, d := range r.Drives {
			if low[d.Root] && d.holds(c.Path) {
				drive = d.Root
			}
		}
		if drive == "" {
			continue
		}
		use, useErr := r.Use()
		if useErr != nil {
			return errors.Join(err, useErr)
		}
		real, pathErr := filepath.EvalSymlinks(c.Path)
		if pathErr != nil {
			continue
		}
		if use.Holds(real) {
			r.Kept = append(r.Kept, c.Path+": a program is using it")
			continue
		}
		// A ceiling at the trim level makes the usual rule run now. A cache
		// that is cleared whole has no trim level.
		c.Cap = max(c.Trim, 1)
		res := cachetrim.Trim(c, cachetrim.Options{Now: r.Now, DryRun: r.DryRun, Busy: r.Busy})
		if res.Error != "" {
			err = errors.Join(err, errors.New(res.Error))
		}
		if res.Freed > 0 {
			r.planned[drive] += res.Freed
			r.Removed = append(r.Removed, Item{Path: c.Path, Name: c.Name + " cache", Why: LowSpace, Size: res.Freed})
		}
		var lowErr error
		if low, lowErr = r.low(); lowErr != nil {
			return errors.Join(err, lowErr)
		}
	}
	r.Short = len(low) > 0
	return err
}

// holds reports whether path is on this drive.
func (d Drive) holds(path string) bool {
	if !d.Internal {
		return within(d.Root, path)
	}
	// The per-user cache and temporary folders are on the home folder's volume
	// but not inside it.
	root, rootErr := os.Stat(d.Root)
	info, err := os.Stat(path)
	if rootErr != nil || err != nil {
		return false
	}
	a, aok := root.Sys().(*syscall.Stat_t)
	b, bok := info.Sys().(*syscall.Stat_t)
	return aok && bok && a.Dev == b.Dev
}

func within(root, path string) bool {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}

type video struct {
	path string
	size int64
}

type tree struct {
	size   int64
	newest time.Time
	videos []video
	// checkout is set when a .git is below the root.
	checkout bool
	// recent is set, and the rest left unfinished, when something changed
	// after the given time.
	recent bool
}

// scan reads a folder or file without following links. A change is the later of
// the modification and status times: a copied or unpacked file keeps an old
// modification time but is new here. A zero newer reads the whole tree. A
// folder with another volume mounted inside is an error: deleting it would
// delete from that volume.
func scan(root string, newer time.Time) (tree, error) {
	var t tree
	var device uint64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Something that went away while being read is no obstacle.
			if errors.Is(err, fs.ErrNotExist) && path != root {
				return nil
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path != root {
				return nil
			}
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("no file times for %s", path)
		}
		if path == root {
			device = uint64(st.Dev)
		} else if uint64(st.Dev) != device {
			return fmt.Errorf("a volume is mounted at %s", path)
		}
		if d.Name() == ".git" && path != root {
			t.checkout = true
		}
		changed := info.ModTime()
		if c := changeTime(st); c.After(changed) {
			changed = c
		}
		if changed.After(t.newest) {
			t.newest = changed
		}
		if !newer.IsZero() && changed.After(newer) {
			t.recent = true
			return fs.SkipAll
		}
		if info.Mode().IsRegular() {
			t.size += info.Size()
			if slices.Contains(videoExtensions, strings.ToLower(filepath.Ext(path))) {
				t.videos = append(t.videos, video{path, info.Size()})
			}
		}
		return nil
	})
	return t, err
}
