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

// restoreMissingTarget makes an empty cache folder where a default folder leads
// to it through a link but the folder itself is gone, as when a cleanup removed
// it. A dangling link stops a tool from making its own folder there. A link
// that leads somewhere else, or a default folder that is not linked, is left
// alone.
func restoreMissingTarget(c Cache, dryRun bool) error {
	if c.Default == "" && len(c.Also) == 0 {
		return nil
	}
	if _, err := os.Lstat(c.Path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	target := resolveLinks(c.Path)
	for _, folder := range defaults(c) {
		if filepath.Clean(folder) == filepath.Clean(c.Path) || resolveLinks(folder) != target {
			continue
		}
		if dryRun {
			return nil
		}
		return os.MkdirAll(c.Path, 0o755)
	}
	return nil
}

// resolveLinks returns path with every link along it replaced by its target,
// even where that target is missing, so a dangling link still shows where it
// leads. Missing folders are kept as written, and a link loop stops resolving.
func resolveLinks(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	var out []string
	todo := splitPath(abs)
	hops := 0
	for len(todo) > 0 {
		part := todo[0]
		todo = todo[1:]
		if part == "." {
			continue
		}
		if part == ".." {
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			continue
		}
		candidate := string(filepath.Separator) + strings.Join(append(append([]string{}, out...), part), string(filepath.Separator))
		if info, err := os.Lstat(candidate); err == nil && info.Mode()&fs.ModeSymlink != 0 && hops < 40 {
			if target, err := os.Readlink(candidate); err == nil {
				hops++
				if filepath.IsAbs(target) {
					out = nil
				}
				todo = append(splitPath(target), todo...)
				continue
			}
		}
		out = append(out, part)
	}
	return string(filepath.Separator) + strings.Join(out, string(filepath.Separator))
}

func splitPath(path string) []string {
	var parts []string
	for _, part := range strings.Split(filepath.Clean(path), string(filepath.Separator)) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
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
