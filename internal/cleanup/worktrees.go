package cleanup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// worktreeIdle is how long nothing in a working copy is written before low
// space may take its packages and build output.
const worktreeIdle = 24 * time.Hour

var outputFolders = []string{"node_modules", "out", "target", ".build"}

// clearWorktrees deletes the packages and build output of idle working copies,
// the longest idle first, a copy at a time until the drive is back over the
// floor. It applies to the internal disk only, and returns what is still low.
//
// The copy, not the folder, is what has to be idle and unused: a task may read
// its packages for hours while it writes only source.
func (r *run) clearWorktrees(low map[string]bool) (map[string]bool, error) {
	i := slices.IndexFunc(r.Drives, func(d Drive) bool { return d.Internal && low[d.Root] })
	if r.Worktrees == "" || i < 0 {
		return low, nil
	}
	drive := r.Drives[i].Root
	// lsof names real paths.
	root, err := filepath.EvalSymlinks(r.Worktrees)
	if errors.Is(err, fs.ErrNotExist) {
		return low, nil
	}
	if err != nil {
		return low, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return low, err
	}
	type idle struct {
		path   string
		newest time.Time
	}
	var copies []idle
	cutoff := r.Now.Add(-worktreeIdle)
	for _, e := range entries {
		path := filepath.Join(root, e.Name())
		// Without its own .git, git would answer for a repository further up.
		if _, err := os.Lstat(filepath.Join(path, ".git")); !e.IsDir() || err != nil {
			continue
		}
		t, err := scan(path, cutoff)
		if err != nil {
			r.Kept = append(r.Kept, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		if !t.recent {
			copies = append(copies, idle{path, t.newest})
		}
	}
	sort.Slice(copies, func(i, j int) bool { return copies[i].newest.Before(copies[j].newest) })
	var errs []error
	for _, c := range copies {
		if !low[drive] {
			break
		}
		errs = append(errs, r.clearWorktree(drive, c.path))
		now, err := r.low()
		if err != nil {
			return low, errors.Join(append(errs, err)...)
		}
		low = now
	}
	return low, errors.Join(errs...)
}

func (r *run) clearWorktree(drive, worktree string) error {
	folders, err := ignoredOutput(worktree)
	if err != nil {
		r.Kept = append(r.Kept, fmt.Sprintf("%s: %v", worktree, err))
		return nil
	}
	for _, path := range folders {
		t, err := scan(path, time.Time{})
		if err != nil {
			r.Kept = append(r.Kept, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		// An ignored folder can still hold somebody's clone with unpushed work.
		// SwiftPM's .build is the exception: it clones every dependency there.
		if t.checkout && filepath.Base(path) != ".build" {
			r.Kept = append(r.Kept, path+": it holds a git checkout")
			continue
		}
		// Read again for each folder: a task may have resumed since the last one.
		use, err := r.Use()
		if err != nil {
			return err
		}
		if use.Holds(worktree) {
			r.Kept = append(r.Kept, worktree+": a program is using it")
			return nil
		}
		rel, err := filepath.Rel(filepath.Dir(worktree), path)
		if err != nil {
			return err
		}
		if err := r.delete(drive, filepath.Join("worktree-videos", rel), Item{Path: path, Name: rel, Why: LowSpace}, t); err != nil {
			return err
		}
	}
	return nil
}

// ignoredOutput lists the outermost package and build folders of a working copy
// that git ignores and that hold nothing tracked or new.
func ignoredOutput(worktree string) (folders []string, err error) {
	err = filepath.WalkDir(worktree, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		if !d.IsDir() || path == worktree || !slices.Contains(outputFolders, d.Name()) {
			return nil
		}
		ok, err := onlyIgnored(path)
		if err != nil || !ok {
			return err
		}
		folders = append(folders, path)
		return fs.SkipDir
	})
	return folders, err
}

// onlyIgnored asks the repository that holds folder. Being ignored is not
// enough: a file added by force is tracked, and a rule such as !keep leaves new
// source inside.
func onlyIgnored(folder string) (bool, error) {
	parent, name := filepath.Split(folder)
	_, err := git(parent, "check-ignore", "-q", "--", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, list := range [][]string{{"ls-files", "--", name}, {"ls-files", "--others", "--exclude-standard", "--", name}} {
		out, err := git(parent, list...)
		if err != nil || len(out) > 0 {
			return false, err
		}
	}
	return true, nil
}

func git(folder string, args ...string) ([]byte, error) {
	cmd := exec.Command("/usr/bin/git", append([]string{"-C", folder, "-c", "core.fsmonitor=false"}, args...)...)
	// A GIT_DIR inherited from a hook would answer for another repository.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GIT_") })
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}
