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

// defaults lists the folders the tool uses by itself.
func defaults(c Cache) []string {
	if c.Default == "" {
		return c.Also
	}
	return append([]string{c.Default}, c.Also...)
}

// Linked reports whether every folder a tool uses by itself leads to the
// cache's one location. A link anywhere above a folder counts.
func Linked(c Cache) bool {
	for _, folder := range defaults(c) {
		if !linked(folder, c.Path) {
			return false
		}
	}
	return true
}

func linked(folder, path string) bool {
	if folder == path {
		return true
	}
	used, err := os.Stat(folder)
	if err != nil {
		return false
	}
	kept, err := os.Stat(path)
	return err == nil && os.SameFile(used, kept)
}

// LinkResult is what linking did, or on a dry run would do, for one folder of
// one cache: Cache.Default.
type LinkResult struct {
	Cache  Cache
	Action string
	Error  string
}

// LinkAll links the default folders of every cache that lives somewhere else.
// Caches whose tool already uses their one location are left out.
func LinkAll(caches []Cache, opt Options) []LinkResult {
	if opt.Busy == nil {
		opt.Busy = processRunning
	}
	var results []LinkResult
	for _, c := range caches {
		for _, folder := range defaults(c) {
			if folder == c.Path {
				continue
			}
			one := c
			one.Default, one.Also = folder, nil
			action, err := linkDefault(one, opt)
			r := LinkResult{Cache: one, Action: action}
			if err != nil {
				r.Error = fmt.Sprintf("%s: %v", c.Name, err)
			}
			results = append(results, r)
		}
	}
	return results
}

// linkDefault makes c.Default a link to c.Path, first moving what the folder
// holds. Nothing in it is removed until the link is in place and, unless
// c.Replace drops it, its copy is at c.Path.
func linkDefault(c Cache, opt Options) (string, error) {
	if Linked(c) {
		return "already linked", nil
	}
	info, err := os.Lstat(c.Default)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if opt.DryRun {
			return "would link", nil
		}
		return "linked", newLink(c)
	case err != nil:
		return "left alone", err
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(c.Default)
		if err != nil {
			return "left alone", err
		}
		if target != c.Path {
			return "left alone", fmt.Errorf("%s links to %s", c.Default, target)
		}
		if opt.DryRun {
			return "would link", nil
		}
		return "linked", os.MkdirAll(c.Path, 0o755)
	case !info.IsDir():
		return "left alone", fmt.Errorf("%s is not a folder", c.Default)
	}
	if len(c.Busy) > 0 || c.Replace {
		busy, err := opt.Busy(c)
		if err != nil {
			return "left alone", err
		}
		if busy {
			by := strings.Join(c.Busy, "/")
			if by == "" {
				by = "a program"
			}
			return "skipped: in use by " + by, nil
		}
	}
	// A dry run makes nothing, so a folder moved before this one is not there
	// yet; the drop is said only where the location already holds something.
	kept, err := os.ReadDir(c.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "left alone", err
	}
	drop := c.Replace && len(kept) > 0
	switch {
	case opt.DryRun && drop:
		return "would link and drop its copy", nil
	case opt.DryRun:
		return "would move and link", nil
	}
	return move(c, drop)
}

func newLink(c Cache) error {
	if err := os.MkdirAll(c.Path, 0o755); err != nil {
		return err
	}
	// Through a link higher up, making Path has already made the default folder.
	if Linked(c) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.Default), 0o755); err != nil {
		return err
	}
	return os.Symlink(c.Path, c.Default)
}

func move(c Cache, drop bool) (string, error) {
	if err := os.MkdirAll(c.Path, 0o755); err != nil {
		return "left alone", err
	}
	done := "linked and dropped its copy"
	if !drop {
		done = "moved and linked"
		// ditto copies across volumes, where a rename cannot, and keeps the
		// modification times the trim rules age entries by.
		if out, err := exec.Command("ditto", c.Default, c.Path).CombinedOutput(); err != nil {
			return "left alone", fmt.Errorf("copy to %s: %w: %s", c.Path, err, strings.TrimSpace(string(out)))
		}
	}
	old := c.Default + ".moved"
	if err := os.Rename(c.Default, old); err != nil {
		return "left alone", err
	}
	if err := os.Symlink(c.Path, c.Default); err != nil {
		return "left alone", errors.Join(err, os.Rename(old, c.Default))
	}
	if err := forceRemoveAll(old); err != nil {
		return "linked", fmt.Errorf("remove the old copy %s: %w", old, err)
	}
	return done, nil
}
