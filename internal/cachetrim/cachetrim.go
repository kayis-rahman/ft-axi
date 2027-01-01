// Package cachetrim keeps the shared build caches at one location each and
// under their size caps. Go's build cache is trimmed by the same age rule the
// Go command uses; other caches lose their oldest whole entries first.
package cachetrim

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// GiB is the unit the caches' sizes and caps are written in, matching du -sh.
const GiB int64 = 1 << 30

// Strategy says how a cache's entries are recognised and removed.
type Strategy string

const (
	// GoBuild touches only -a and -d entries inside the 256 two-hex folders,
	// as the Go command's own trim does. Other files there are never touched.
	GoBuild Strategy = "go-build"
	// Files removes regular files, oldest first.
	Files Strategy = "files"
	// Entries removes whole immediate children of the cache folder, oldest
	// first, and leaves dot-prefixed state folders alone.
	Entries Strategy = "entries"
	// ClearIdle clears the whole cache, and only when no process named in
	// Busy is running. It is for caches whose tool has no safe per-entry age
	// rule.
	ClearIdle Strategy = "clear-when-idle"
	// DockerBuild is the Docker daemon's build cache, measured and pruned by
	// the docker command. It never touches images, containers or volumes.
	DockerBuild Strategy = "docker-build"
)

// Cache is one shared cache and the rule that bounds it.
type Cache struct {
	Name string
	Path string
	// Default is the folder the tool uses when nothing tells it otherwise.
	// Where it differs from Path it has to be a link to Path, which LinkAll
	// makes. Empty when something else already points the tool at Path.
	Default string
	// Also lists further folders the tool uses by itself, linked like Default.
	Also []string
	// Replace means what a default folder holds cannot be merged into Path, so
	// where Path already has its own, linking drops that copy. It also waits
	// while a program has a file there open.
	Replace  bool
	Strategy Strategy
	Cap      int64 // ceiling in bytes
	Trim     int64 // target after a trim; zero for ClearIdle
	MinAge   time.Duration
	// Busy names the processes that use the cache: ClearIdle and linking wait
	// for them.
	Busy []string
	// SpareNamed keeps a unit that a running process names on its command line,
	// however old: a process can read a folder for hours without writing to it,
	// so MinAge alone does not show that it is in use.
	SpareNamed bool
	// Home lists the folders under an account's home where the tool keeps this
	// cache by default. Setup links each to Path on a Linux computer.
	Home []string
	// Docker runs the docker command for DockerBuild; nil runs it on this
	// computer.
	Docker func(args ...string) (string, error)
}

// Result is what one trim or measure found for a cache.
type Result struct {
	Cache        Cache
	Exists       bool
	Before       int64
	After        int64
	Freed        int64
	Deleted      int
	Skipped      string
	Error        string
	OverCap      bool
	WouldTrimNow bool // dry run: a trim would remove entries
}

// Options control a trim run.
type Options struct {
	Now    time.Time
	DryRun bool
	// Busy reports whether a process is using the cache; nil uses pgrep.
	Busy func(Cache) (bool, error)
	// Commands returns the command line of every running process; nil uses ps.
	Commands func() ([]string, error)
}

// Measure returns the bytes held under a cache folder, not following links.
func Measure(c Cache) (int64, bool, error) {
	if c.Strategy == DockerBuild {
		return measureDocker(c)
	}
	info, err := os.Stat(c.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if !info.IsDir() {
		return 0, true, fmt.Errorf("%s is not a folder", c.Path)
	}
	total, err := treeSize(c.Path)
	if err != nil {
		return total, true, err
	}
	return total, true, nil
}

// TrimAll measures and trims each cache in order. A failure on one cache does
// not stop the others; every failure is returned.
func TrimAll(caches []Cache, opt Options) ([]Result, []error) {
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	if opt.Busy == nil {
		opt.Busy = processRunning
	}
	results := make([]Result, 0, len(caches))
	var errs []error
	for _, c := range caches {
		r := Trim(c, opt)
		results = append(results, r)
		if r.Error != "" {
			errs = append(errs, errors.New(r.Error))
		}
	}
	return results, errs
}

// Trim applies one cache's rule.
func Trim(c Cache, opt Options) Result {
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	if opt.Busy == nil {
		opt.Busy = processRunning
	}
	r := Result{Cache: c}
	if err := restoreMissingTarget(c, opt.DryRun); err != nil {
		r.Error = fmt.Sprintf("%s: %v", c.Name, err)
		return r
	}
	before, exists, err := Measure(c)
	r.Before, r.After, r.Exists = before, before, exists
	if err != nil {
		r.Error = fmt.Sprintf("%s: %v", c.Name, err)
		return r
	}
	if !exists || c.Cap <= 0 || before <= c.Cap {
		return r
	}
	r.OverCap = true
	switch c.Strategy {
	case GoBuild:
		r = trimGoBuild(c, opt, r)
	case Files:
		r = trimUnits(c, opt, r, c.Path)
	case Entries:
		r = trimUnits(c, opt, r, c.Path)
	case ClearIdle:
		r = clearIdle(c, opt, r)
	case DockerBuild:
		r = trimDocker(c, opt, r)
	default:
		r.Error = fmt.Sprintf("%s: unknown strategy %q", c.Name, c.Strategy)
	}
	return r
}

// unit is a whole removable piece of a cache.
type unit struct {
	path    string
	size    int64
	lastUse time.Time
	dir     bool
}

func trimGoBuild(c Cache, opt Options, r Result) Result {
	cutoff := opt.Now.Add(-c.MinAge)
	var units []unit
	for i := 0; i < 256; i++ {
		subdir := filepath.Join(c.Path, fmt.Sprintf("%02x", i))
		entries, err := os.ReadDir(subdir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			// The Go command removes only action (-a) and data (-d) entries;
			// README, trim.txt and other tools' folders live beside them.
			if !strings.HasSuffix(name, "-a") && !strings.HasSuffix(name, "-d") {
				continue
			}
			path := filepath.Join(subdir, name)
			info, err := os.Lstat(path)
			if err != nil || !info.ModTime().Before(cutoff) {
				continue
			}
			size := info.Size()
			isDir := info.IsDir()
			if isDir {
				size, _ = treeSize(path)
			}
			units = append(units, unit{path: path, size: size, lastUse: info.ModTime(), dir: isDir})
		}
	}
	return removeUntil(c, opt, r, units)
}

// trimUnits removes whole units from root: for Files each regular file is a
// unit, for Entries each immediate child folder or file is a unit.
func trimUnits(c Cache, opt Options, r Result, root string) Result {
	cutoff := opt.Now.Add(-c.MinAge)
	var units []unit
	if c.Strategy == Files {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.ModTime().Before(cutoff) {
				return nil
			}
			units = append(units, unit{path: path, size: info.Size(), lastUse: info.ModTime()})
			return nil
		})
	} else {
		entries, err := os.ReadDir(root)
		if err != nil {
			r.Error = fmt.Sprintf("%s: %v", c.Name, err)
			return r
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || e.Type()&fs.ModeSymlink != 0 {
				continue
			}
			path := filepath.Join(root, e.Name())
			size, lastUse, isDir, err := unitInfo(path)
			if err != nil || !lastUse.Before(cutoff) {
				continue
			}
			units = append(units, unit{path: path, size: size, lastUse: lastUse, dir: isDir})
		}
	}
	return removeUntil(c, opt, r, units)
}

func unitInfo(path string) (int64, time.Time, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, time.Time{}, false, err
	}
	if !info.IsDir() {
		return info.Size(), info.ModTime(), false, nil
	}
	var size int64
	newest := info.ModTime()
	hadFile := false
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || d.IsDir() {
			return nil
		}
		if i, e := d.Info(); e == nil {
			size += i.Size()
			hadFile = true
			if i.ModTime().After(newest) {
				newest = i.ModTime()
			}
		}
		return nil
	})
	if !hadFile {
		newest = info.ModTime()
	}
	return size, newest, true, err
}

// removeUntil deletes the oldest units first until the cache is at or under
// its trim level. No unit newer than MinAge is ever offered here.
func removeUntil(c Cache, opt Options, r Result, units []unit) Result {
	sort.Slice(units, func(i, j int) bool {
		if units[i].lastUse.Equal(units[j].lastUse) {
			return units[i].path < units[j].path
		}
		return units[i].lastUse.Before(units[j].lastUse)
	})
	remaining := r.Before
	if remaining <= c.Trim {
		// Over the ceiling but already at or under the trim target means the
		// folder is mostly recent or non-cache files; leave it alone.
		return r
	}
	spared := 0
	for _, u := range units {
		if remaining <= c.Trim {
			break
		}
		// Read again for each unit, so a process started during a long trim is
		// still seen.
		if c.SpareNamed {
			named, err := namedByProcess(opt, u.path)
			if err != nil {
				// Not knowing what is in use, remove nothing more.
				r.Error = fmt.Sprintf("%s: %v", c.Name, err)
				break
			}
			if named {
				spared++
				continue
			}
		}
		if opt.DryRun {
			remaining -= u.size
			r.Freed += u.size
			r.Deleted++
			r.WouldTrimNow = true
			continue
		}
		if err := removeUnit(c, u); err != nil {
			r.Error = fmt.Sprintf("%s: %v", c.Name, err)
			continue
		}
		remaining -= u.size
		r.Freed += u.size
		r.Deleted++
	}
	r.After = remaining
	if remaining > c.Trim {
		r.Skipped = fmt.Sprintf("%s remain after trimming entries older than %s", human(remaining), c.MinAge)
		if spared > 0 {
			r.Skipped += fmt.Sprintf("; %d in use", spared)
		}
	}
	return r
}

// namedByProcess reports whether a running process names the unit. It matches
// the unit and its two parent folders, not the full path, because a process may
// reach the cache through a link higher up.
func namedByProcess(opt Options, path string) (bool, error) {
	commands := opt.Commands
	if commands == nil {
		commands = processCommands
	}
	lines, err := commands()
	if err != nil {
		return false, fmt.Errorf("read the running processes: %w", err)
	}
	parent := filepath.Dir(path)
	name := filepath.Join(filepath.Base(filepath.Dir(parent)), filepath.Base(parent), filepath.Base(path))
	return slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, name) }), nil
}

func removeUnit(c Cache, u unit) error {
	if u.dir {
		return os.RemoveAll(u.path)
	}
	if err := os.Remove(u.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Go makes its two-hex folders only when it opens the cache, so a running
	// build fails to write into one removed under it.
	if c.Strategy != Files {
		return nil
	}
	// Emptied index folders (npm's, pnpm's) would otherwise pile up.
	root := filepath.Clean(c.Path)
	for dir := filepath.Dir(u.path); dir != root && os.Remove(dir) == nil; dir = filepath.Dir(dir) {
	}
	return nil
}

func clearIdle(c Cache, opt Options, r Result) Result {
	busy, err := opt.Busy(c)
	if err != nil {
		r.Skipped = "could not check whether the cache is in use"
		r.Error = fmt.Sprintf("%s: %v", c.Name, err)
		return r
	}
	if busy {
		r.Skipped = "in use by " + strings.Join(c.Busy, "/")
		return r
	}
	if opt.DryRun {
		r.Freed = r.Before
		r.After = 0
		r.WouldTrimNow = true
		r.Deleted = 1
		return r
	}
	entries, err := os.ReadDir(c.Path)
	if err != nil {
		r.Error = fmt.Sprintf("%s: %v", c.Name, err)
		return r
	}
	for _, e := range entries {
		path := filepath.Join(c.Path, e.Name())
		if err := forceRemoveAll(path); err != nil {
			if r.Error == "" {
				r.Error = fmt.Sprintf("%s: %v", c.Name, err)
			}
			continue
		}
	}
	after, _, err := Measure(c)
	if err != nil {
		r.Error = fmt.Sprintf("%s: %v", c.Name, err)
	}
	r.After = after
	r.Freed = r.Before - after
	if r.Freed > 0 {
		r.Deleted = 1
	}
	return r
}

// forceRemoveAll removes a Go module cache entry whose folders are read-only.
func forceRemoveAll(path string) error {
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	if err := os.RemoveAll(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func processRunning(c Cache) (bool, error) {
	for _, name := range c.Busy {
		err := runPGrep(name)
		if err == nil {
			return true, nil
		}
		var exit *execExitError
		if errors.As(err, &exit) && exit.code == 1 {
			continue // pgrep exits 1 when no process matches
		}
		return false, fmt.Errorf("pgrep %s: %w", name, err)
	}
	if c.Replace {
		return holdsOpenFile(c.Default)
	}
	return false, nil
}

// treeSize sums regular files under root without following symlinks.
func treeSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// Human writes a byte count as du -sh does: powers of 1024, one decimal for
// GB.
func Human(n int64) string { return human(n) }

func human(n int64) string {
	switch {
	case n >= GiB:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(GiB))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// RemoveTree deletes a folder or file, read-only folders included, without
// following links.
func RemoveTree(path string) error { return forceRemoveAll(path) }
