// Package fmcache is fm-cache, which keeps the shared build caches at one
// location each and under their size caps, on a Mac or a Linux computer.
package fmcache

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
	"github.com/kayis-rahman/ft-axi/internal/cleanup"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/systemd"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	logName = "fm-cache"
	label   = "com.fleet-tools.cache-trim"
	hour    = 3600
)

// goos picks launchd or systemd; a test sets it.
var goos = runtime.GOOS

var homeFlag = axi.Flag{Name: "home", Value: "<folder>", Def: "", Help: "Linux: the caches of one account that does not share them, in its own folders"}

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-cache",
	Description: "Keep the shared build caches at one location each and under their size caps. An hourly timer, launchd on a Mac and systemd on Linux, trims caches over their cap, oldest entries first. Where the settings file says so, a Mac's timer also deletes old build folders, temporary files and Claude history, keeps space free and warns of a large task temporary folder.",
	Commands: []*axi.Command{
		{Name: "status", Summary: "show each managed cache, where it lives, its size and its cap", Flags: []axi.Flag{homeFlag}},
		{Name: "trim", Summary: "trim caches over their caps and delete what the settings file says is due (used by the hourly timer)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would be removed and delete nothing; only spelled exactly --dry-run"}, homeFlag}},
		{Name: "setup", Summary: "Linux: move each account's caches to the one shared location and link its default folders there (as root)",
			Flags: []axi.Flag{
				{Name: "users", Value: "<name,...>", Def: "", Help: "the accounts that share the caches, such as root,alice"},
				{Name: "dry-run", Def: false, Help: "say what would be moved and linked and change nothing; only spelled exactly --dry-run"},
			}},
		{Name: "link", Summary: "Mac: make each tool's default cache folder a link to its one location, moving what it holds",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would be moved and linked and change nothing; only spelled exactly --dry-run"}}},
		{Name: "install", Summary: "load the timer that runs trim every hour",
			Flags: []axi.Flag{{Name: "apart", Value: "<user=home,...>", Def: "", Help: "Linux: also trim these accounts' own caches, as each account"}}},
		{Name: "notice", Summary: "Mac: print the disk space notices not printed before, and mark them printed"},
		{Name: "uninstall", Summary: "remove the timer"},
		{Name: "plist", Summary: "print the launchd job, or on Linux the systemd units"},
	},
	Live: Live,
}

// Live is what this computer holds about the cache timer and catalog. It walks
// no cache folder, so `ft-axi` stays quick.
func Live(d *toon.Doc) {
	d.Object("cache_timer", func() {
		d.Field("installed", installed())
		caches, err := system()
		if err != nil {
			d.Field("settings", err.Error())
			return
		}
		d.Field("managed_caches", len(caches))
	})
}

func installed() bool {
	if goos == "linux" {
		return systemd.System().Installed()
	}
	return launchd.Installed(label)
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	expire = systemExpiry
	os.Exit(run(args, system, time.Now(), nil, os.Stdout))
}

// system is this computer's catalog. On a Mac it fails without a cache section: guessing that
// there are no extra drives would leave the real caches to grow without a word.
func system() ([]cachetrim.Cache, error) {
	// A Linux computer has one layout, so there is nothing to set.
	if goos == "linux" {
		return cachetrim.ForLinux(cachetrim.SharedRoot), nil
	}
	drives, err := settings.LoadCache()
	if err != nil {
		return nil, err
	}
	return cachetrim.System(*drives), nil
}

// exactDryRun reports whether args asks for a dry run. The flag parser also
// takes -dry-run and --dry-run=true, and a near miss must not turn a dry run
// into a real one, or the reverse: apart from the named flag and its value, if the action has one,
// only the exact word --dry-run may follow the action.
func exactDryRun(args []string, valueFlag string) (dryRun, ok bool) {
	rest := slices.Clone(args[1:])
	if i := slices.Index(rest, "--"+valueFlag); valueFlag != "" && i >= 0 && i+1 < len(rest) && !strings.HasPrefix(rest[i+1], "-") {
		rest = slices.Delete(rest, i, i+2)
	}
	switch {
	case len(rest) == 0:
		return false, true
	case slices.Equal(rest, []string{"--dry-run"}):
		return true, true
	}
	return false, false
}

// run takes the catalog, clock and busy check so tests can use scratch folders.
func run(args []string, catalog func() ([]cachetrim.Cache, error), now time.Time, busy func(cachetrim.Cache) (bool, error), out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var err error
	var caches []cachetrim.Cache
	name := call.Command.Name
	// The other actions only touch the timer.
	switch {
	case (name == "status" || name == "trim") && call.Given("home"):
		home := call.String("home")
		if goos != "linux" || !filepath.IsAbs(home) {
			return axi.Fail(out, axi.Usagef("--home takes the full path of a Linux account's home"))
		}
		caches = cachetrim.ForHome(home)
	case name == "status" || name == "trim" || name == "link" || name == "setup" || name == "install" && goos != "linux":
		if caches, err = catalog(); err != nil {
			return axi.Fail(out, err)
		}
	}
	switch name {
	case "status":
		err = status(out, caches)
	case "trim":
		dryRun, ok := exactDryRun(args, "home")
		if !ok {
			return axi.Fail(out, axi.Usagef("trim takes nothing but --home and --dry-run, spelled exactly").With("Run `"+Spec.Name()+" trim --dry-run`"))
		}
		results, errs := cachetrim.TrimAll(caches, cachetrim.Options{Now: now, DryRun: dryRun, Busy: busy})
		fmt.Fprint(out, renderTrim(results, dryRun))
		var failed error
		if len(errs) > 0 {
			failed = fmt.Errorf("%d cache errors; see the table", len(errs))
		}
		// A failed cache does not stop the deleting that keeps the drive usable.
		if expire != nil && !call.Given("home") {
			e, setErr := expire(now, caches)
			if setErr != nil {
				failed = errors.Join(failed, setErr)
			} else if e != nil {
				failed = errors.Join(failed, runExpiry(out, e, dryRun, busy))
			}
		}
		if failed != nil {
			return axi.Fail(out, failed)
		}
	case "notice":
		var file string
		if file, err = cleanup.NoticeFile(); err == nil {
			err = notice(out, file)
		}
	case "setup":
		dryRun, ok := exactDryRun(args, "users")
		if !ok || call.String("users") == "" {
			return axi.Fail(out, axi.Usagef("setup takes --users <name,...> and --dry-run, spelled exactly").With("Run `"+Spec.Name()+" setup --users root --dry-run`"))
		}
		err = setup(out, caches, call.String("users"), dryRun, busy)
	case "link":
		dryRun, ok := exactDryRun(args, "")
		if !ok {
			return axi.Fail(out, axi.Usagef("link takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" link --dry-run`"))
		}
		err = link(out, caches, cachetrim.Options{DryRun: dryRun, Busy: busy})
	case "plist":
		if goos == "linux" {
			binary, _ := os.Executable()
			service, timer := systemd.Units(binary, nil)
			_, err = io.WriteString(out, service+"\n"+timer)
			break
		}
		command, logp := launchd.Paths(logName)
		_, err = io.WriteString(out, launchd.PlistAction(label, logp, "trim", hour, command))
	case "install":
		var apart []systemd.Apart
		if apart, err = parseApart(call.String("apart")); err != nil {
			return axi.Fail(out, err)
		}
		if goos != "linux" {
			if len(apart) > 0 {
				return axi.Fail(out, axi.Usagef("--apart is for Linux"))
			}
			err = launchd.InstallActionCommand(out, label, logName, "trim", hour)
			break
		}
		err = installUnits(out, apart)
	case "uninstall":
		if goos != "linux" {
			err = launchd.UninstallCommand(out, label)
			break
		}
		var removed bool
		if removed, err = systemd.System().Uninstall(); err == nil {
			what := "not installed (no-op)"
			if removed {
				what = "removed"
			}
			err = say(out, what)
		}
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func say(out io.Writer, what string) error {
	var d toon.Doc
	d.Field("timer", what)
	_, err := io.WriteString(out, d.String())
	return err
}

func installUnits(out io.Writer, apart []systemd.Apart) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := systemd.System().Install(binary, apart)
	if err != nil {
		return err
	}
	return say(out, "installed "+f)
}

func parseApart(list string) ([]systemd.Apart, error) {
	var apart []systemd.Apart
	for _, one := range strings.Split(list, ",") {
		if one == "" {
			continue
		}
		name, home, ok := strings.Cut(one, "=")
		// Spaces or % would change what the unit's command line says.
		if !ok || name == "" || !filepath.IsAbs(home) || strings.ContainsAny(one, " \t\n%\"'\\$;") {
			return nil, axi.Usagef("--apart takes user=/full/home, not %q", one)
		}
		apart = append(apart, systemd.Apart{User: name, Home: home})
	}
	return apart, nil
}

func setup(out io.Writer, caches []cachetrim.Cache, users string, dryRun bool, busy func(cachetrim.Cache) (bool, error)) error {
	if goos != "linux" {
		return fmt.Errorf("setup is for a Linux computer; on a Mac see docs/cache.md")
	}
	var accounts []cachetrim.Account
	needsACL := false
	for _, name := range strings.Split(users, ",") {
		u, err := user.Lookup(name)
		if err != nil {
			return err
		}
		uid, err := strconv.Atoi(u.Uid)
		if err != nil {
			return err
		}
		gid, err := strconv.Atoi(u.Gid)
		if err != nil {
			return err
		}
		needsACL = needsACL || uid != 0
		accounts = append(accounts, cachetrim.Account{Name: u.Username, Home: u.HomeDir, UID: uid, GID: gid})
	}
	if !dryRun {
		if os.Geteuid() != 0 {
			return fmt.Errorf("setup changes other accounts' folders: run it with sudo")
		}
		if _, err := exec.LookPath("setfacl"); needsACL && err != nil {
			return fmt.Errorf("setfacl is missing: install the acl package first")
		}
	}
	steps, err := cachetrim.Setup(caches, accounts, cachetrim.SetupOptions{Root: cachetrim.SharedRoot, DryRun: dryRun, Busy: busy})
	var d toon.Doc
	d.Field("dry_run", dryRun)
	d.Field("shared_root", cachetrim.SharedRoot)
	var rows [][]any
	for _, s := range steps {
		rows = append(rows, []any{s.Cache, s.User, s.Path, cachetrim.Human(s.Bytes), s.Result})
	}
	d.Table("folders", "0 folders", []string{"cache", "user", "folder", "moved_size", "result"}, rows)
	if _, werr := io.WriteString(out, d.String()); werr != nil {
		return werr
	}
	return err
}

func link(out io.Writer, caches []cachetrim.Cache, opt cachetrim.Options) error {
	if goos == "linux" {
		return fmt.Errorf("link is for a Mac; on a Linux computer setup links the folders")
	}
	var d toon.Doc
	d.Field("dry_run", opt.DryRun)
	var rows [][]any
	failed := 0
	for _, r := range cachetrim.LinkAll(caches, opt) {
		result := r.Action
		if r.Error != "" {
			result = "error: " + r.Error
			failed++
		}
		rows = append(rows, []any{r.Cache.Name, axi.Tilde(r.Cache.Default), axi.Tilde(r.Cache.Path), result})
	}
	d.Table("links", "0 caches need a link on this Mac", []string{"name", "default", "location", "result"}, rows)
	if _, err := io.WriteString(out, d.String()); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d caches could not be linked; see the table", failed)
	}
	return nil
}

func status(out io.Writer, caches []cachetrim.Cache) error {
	var d toon.Doc
	d.Field("timer_installed", installed())
	var rows [][]any
	for _, c := range caches {
		size, exists, err := cachetrim.Measure(c)
		state := "missing"
		if err != nil {
			state = "error: " + err.Error()
		} else if exists {
			switch {
			case c.Cap <= 0:
				state = "no cap"
			case size > c.Cap:
				state = "over cap"
			default:
				state = "under cap"
			}
		}
		// The size is of the one location; a tool still writing to its own
		// folder is not bounded by it.
		if !cachetrim.Linked(c) {
			state = "default not linked"
		}
		rows = append(rows, []any{c.Name, axi.Tilde(c.Path), cachetrim.Human(size), cachetrim.Human(c.Cap), state})
	}
	d.Table("caches", "0 caches", []string{"name", "location", "size", "cap", "state"}, rows)
	_, err := io.WriteString(out, d.String())
	return err
}

func renderTrim(results []cachetrim.Result, dryRun bool) string {
	var d toon.Doc
	d.Field("dry_run", dryRun)
	var rows [][]any
	existing, over, changed := 0, 0, 0
	var freed int64
	for _, r := range results {
		if !r.Exists {
			continue
		}
		existing++
		if !r.OverCap {
			continue
		}
		over++
		note := "trimmed"
		if r.Error != "" {
			note = "error: " + r.Error
		} else if r.Skipped != "" {
			note = "skipped: " + r.Skipped
		} else if dryRun && r.WouldTrimNow {
			note = "would trim"
		} else if !dryRun && r.Deleted == 0 {
			note = "nothing old enough"
		}
		if r.Deleted > 0 {
			changed++
		}
		freed += r.Freed
		rows = append(rows, []any{r.Cache.Name, cachetrim.Human(r.Before), cachetrim.Human(r.After), cachetrim.Human(r.Freed), r.Deleted, note})
	}
	d.Table("over_cap", "all caches under cap", []string{"name", "before", "after", "freed", "deleted", "result"}, rows)
	d.Field("checked", fmt.Sprintf("%d existing caches", existing))
	d.Field("over_cap_count", over)
	verb := "trimmed"
	if dryRun {
		verb = "would trim"
	}
	switch {
	case over == 0:
		d.Field("result", "all caches under cap; nothing removed")
	case changed > 0:
		d.Field("result", fmt.Sprintf("%s %s, freeing %s", verb, pluralCaches(changed), cachetrim.Human(freed)))
	default:
		d.Field("result", "over cap but nothing safe to remove; nothing removed")
	}
	return d.String()
}

func pluralCaches(n int) string {
	if n == 1 {
		return "1 cache"
	}
	return fmt.Sprintf("%d caches", n)
}
