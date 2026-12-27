// Package oldnames gives ft-axi the names the tools had as programs of
// their own.
package oldnames

import (
	"os"
	"path/filepath"
)

// retired are old names ft-axi no longer links. colabjobs is a helper another
// project now owns and runs from its own folder, so an earlier ft-axi link under
// that name is removed rather than left pointing at the outdated copy.
var retired = []string{"colabjobs"}

// Link makes each name in dir a link to target, replacing what is there, and
// removes a link an earlier install made under a retired name.
func Link(dir, target string, names []string) error {
	for _, name := range names {
		// Renamed into place: a launch agent or hook may start the name at any
		// moment, and must find the old program or the new link.
		next := filepath.Join(dir, "."+name+".link")
		if err := os.Remove(next); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Symlink(target, next); err != nil {
			return err
		}
		if err := os.Rename(next, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	for _, name := range retired {
		if err := unlink(dir, target, name); err != nil {
			return err
		}
	}
	return nil
}

// unlink removes dir/name only when it is a link to target. A real program, a
// folder, a broken link or a link to another program stays as it is.
func unlink(dir, target, name string) error {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	linked, err := os.Stat(path)
	if err != nil {
		return nil // a broken link leads nowhere near ft-axi
	}
	want := target
	if !filepath.IsAbs(want) {
		want = filepath.Join(dir, target)
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		return err
	}
	if os.SameFile(linked, wantInfo) {
		return os.Remove(path)
	}
	return nil
}
