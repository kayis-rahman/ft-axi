package cachetrim

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Account is a user whose tools are to use the shared caches.
type Account struct {
	Name     string
	Home     string
	UID, GID int
}

// Step is what setup did, or would do, with one account's folder.
type Step struct {
	Cache, User, Path, Result string
	// Bytes is what the folder held before it was moved.
	Bytes int64
}

// SetupOptions control a setup run.
type SetupOptions struct {
	// Root is the folder that holds the shared caches.
	Root   string
	DryRun bool
	// Busy reports whether a process is using the cache; nil uses pgrep.
	Busy func(Cache) (bool, error)
	// SetACL runs setfacl; nil runs it on this computer.
	SetACL func(args ...string) error
}

// Setup gives each cache with a Home folder one location for every account: it
// moves what an account holds into the shared folder, links the account's
// default folder to it, so shells, services and jobs all reach it with no
// setting of their own, and lets each account write there.
//
// Running it again changes nothing that is already linked. A file two accounts
// both hold is kept once, the newer copy. A link a cache holds into an account's
// folder is pointed at the shared one.
func Setup(caches []Cache, accounts []Account, opt SetupOptions) ([]Step, error) {
	if opt.Busy == nil {
		opt.Busy = processRunning
	}
	if opt.SetACL == nil {
		opt.SetACL = setfacl
	}
	if !opt.DryRun {
		for _, c := range caches {
			if len(c.Home) > 0 {
				if err := os.MkdirAll(c.Path, 0o755); err != nil {
					return nil, err
				}
			}
		}
		// Before the moves, so that folders made under the root from here on
		// inherit the accounts' access.
		if err := grant(accounts, opt); err != nil {
			return nil, err
		}
	}
	var steps []Step
	var errs []error
	for _, c := range caches {
		for _, a := range accounts {
			for _, rel := range c.Home {
				step, err := linkFolder(c, a, rel, opt)
				if err != nil {
					step.Result = "failed: " + err.Error()
					errs = append(errs, fmt.Errorf("%s for %s: %w", c.Name, a.Name, err))
				}
				if step.Result != "" {
					steps = append(steps, step)
				}
			}
		}
	}
	if !opt.DryRun {
		for _, c := range caches {
			if err := retarget(c, accounts); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
			}
		}
		// And again for what the moves brought in with its old permissions.
		if err := grant(accounts, opt); err != nil {
			errs = append(errs, err)
		}
	}
	return steps, errors.Join(errs...)
}

// grant gives every account but root, which needs no grant, write access to
// what the root holds and will hold. It is an ACL and not a group because a
// running service would not see a new group until it restarted.
func grant(accounts []Account, opt SetupOptions) error {
	var entries []string
	for _, a := range accounts {
		if a.UID != 0 {
			entries = append(entries, "u:"+a.Name+":rwX", "d:u:"+a.Name+":rwX")
		}
	}
	if len(entries) == 0 {
		return nil
	}
	return opt.SetACL("-R", "-P", "-m", strings.Join(entries, ","), opt.Root)
}

func setfacl(args ...string) error {
	out, err := exec.Command("setfacl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("setfacl: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func linkFolder(c Cache, a Account, rel string, opt SetupOptions) (Step, error) {
	path := filepath.Join(a.Home, filepath.FromSlash(rel))
	step := Step{Cache: c.Name, User: a.Name, Path: path}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		step.Result = "linked"
		if opt.DryRun {
			step.Result = "would link"
			return step, nil
		}
		if err := makeParents(a, rel); err != nil {
			return step, err
		}
		return step, link(c.Path, path, a)
	case err != nil:
		return step, err
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return step, err
		}
		step.Result = "already linked"
		if target != c.Path {
			step.Result = "left alone: links to " + target
		}
		return step, nil
	case !info.IsDir():
		step.Result = "left alone: not a folder"
		return step, nil
	}
	busy, err := opt.Busy(c)
	if err != nil {
		return step, err
	}
	if step.Bytes, err = treeSize(path); err != nil {
		return step, err
	}
	if busy {
		step.Result = "skipped: in use by " + strings.Join(c.Busy, "/") + "; run setup again"
		return step, nil
	}
	if opt.DryRun {
		step.Result = "would move and link"
		return step, nil
	}
	duplicates, err := merge(path, c.Path)
	if err != nil {
		return step, err
	}
	// Fails if a tool wrote here during the move, leaving its file in place.
	if err := os.Remove(path); err != nil {
		return step, err
	}
	step.Result = "moved and linked"
	if duplicates > 0 {
		step.Result += fmt.Sprintf(", %d duplicates kept once", duplicates)
	}
	return step, link(c.Path, path, a)
}

// merge renames what from holds into to, so nothing is copied and hard links
// stay. Where both hold a name, two folders are merged and otherwise the newer
// one stays.
func merge(from, to string) (duplicates int, err error) {
	entries, err := os.ReadDir(from)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
		have, err := os.Lstat(dst)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Rename(src, dst); err != nil {
				return duplicates, err
			}
			continue
		}
		if err != nil {
			return duplicates, err
		}
		moving, err := os.Lstat(src)
		if err != nil {
			return duplicates, err
		}
		if moving.IsDir() && have.IsDir() {
			n, err := merge(src, dst)
			duplicates += n
			if err != nil {
				return duplicates, err
			}
			if err := os.Remove(src); err != nil {
				return duplicates, err
			}
			continue
		}
		duplicates++
		if !moving.IsDir() && !have.IsDir() && moving.ModTime().After(have.ModTime()) {
			err = os.Rename(src, dst)
		} else {
			err = forceRemoveAll(src)
		}
		if err != nil {
			return duplicates, err
		}
	}
	return duplicates, nil
}

// retarget rewrites the links inside a shared cache that name an account's own
// folder by its full path, as bun's do. They resolve only for accounts that can
// open that home, and root's is closed to others.
func retarget(c Cache, accounts []Account) error {
	var homes []string
	for _, a := range accounts {
		for _, rel := range c.Home {
			homes = append(homes, filepath.Join(a.Home, filepath.FromSlash(rel))+string(filepath.Separator))
		}
	}
	if len(homes) == 0 {
		return nil
	}
	return filepath.WalkDir(c.Path, func(path string, d fs.DirEntry, err error) error {
		// A tool may remove an entry while the walk is on it.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.Type()&fs.ModeSymlink == 0 {
			return err
		}
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		for _, home := range homes {
			rest, ok := strings.CutPrefix(target, home)
			if !ok {
				continue
			}
			shared := filepath.Join(c.Path, rest)
			// What is not in the shared folder is still only in the home.
			if _, err := os.Lstat(shared); err != nil {
				continue
			}
			// Renamed over the old link, so a tool never finds it missing.
			next := path + ".fm-cache"
			if err := os.Symlink(shared, next); err != nil {
				return err
			}
			return os.Rename(next, path)
		}
		return nil
	})
}

// makeParents makes the folders above rel that are missing, owned by the
// account, so that its tools can still write beside the link.
func makeParents(a Account, rel string) error {
	dir := a.Home
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		err := os.Mkdir(dir, 0o755)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.Lchown(dir, a.UID, a.GID); err != nil {
			return err
		}
	}
	return nil
}

func link(target, path string, a Account) error {
	if err := os.Symlink(target, path); err != nil {
		return err
	}
	return os.Lchown(path, a.UID, a.GID)
}
