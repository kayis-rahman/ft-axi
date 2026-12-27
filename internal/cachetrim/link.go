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

// Linked reports whether the folder a tool uses by itself leads to the cache's
// one location. A link anywhere above the folder counts.
func Linked(c Cache) bool {
	if c.Default == "" || c.Default == c.Path {
		return true
	}
	used, err := os.Stat(c.Default)
	if err != nil {
		return false
	}
	kept, err := os.Stat(c.Path)
	return err == nil && os.SameFile(used, kept)
}

// LinkResult is what linking did, or on a dry run would do, for one cache.
type LinkResult struct {
	Cache  Cache
	Action string
	Error  string
}

// LinkAll links the default folder of every cache that lives somewhere else.
// Caches whose tool already uses their one location are left out.
func LinkAll(caches []Cache, opt Options) []LinkResult {
	if opt.Busy == nil {
		opt.Busy = processRunning
	}
	var results []LinkResult
	for _, c := range caches {
		if c.Default == "" || c.Default == c.Path {
			continue
		}
		action, err := linkDefault(c, opt)
		r := LinkResult{Cache: c, Action: action}
		if err != nil {
			r.Error = fmt.Sprintf("%s: %v", c.Name, err)
		}
		results = append(results, r)
	}
	return results
}

// linkDefault makes c.Default a link to c.Path, first moving what the folder holds.
// Nothing in it is removed until its copy is at c.Path and the link is in place.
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
	if len(c.Busy) > 0 {
		busy, err := opt.Busy(c)
		if err != nil {
			return "left alone", err
		}
		if busy {
			return "skipped: in use by " + strings.Join(c.Busy, "/"), nil
		}
	}
	if opt.DryRun {
		return "would move and link", nil
	}
	return move(c)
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

func move(c Cache) (string, error) {
	if err := os.MkdirAll(c.Path, 0o755); err != nil {
		return "left alone", err
	}
	// ditto copies across volumes, where a rename cannot, and keeps the
	// modification times the trim rules age entries by.
	if out, err := exec.Command("ditto", c.Default, c.Path).CombinedOutput(); err != nil {
		return "left alone", fmt.Errorf("copy to %s: %w: %s", c.Path, err, strings.TrimSpace(string(out)))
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
	return "moved and linked", nil
}
