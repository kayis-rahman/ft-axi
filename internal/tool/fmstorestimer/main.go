// Package fmstorestimer is fm-stores-timer, which saves the store snapshot once
// a day from 7:00 and reads again what failed.
package fmstorestimer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/outside"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	label   = "com.fleet-tools.stores-timer"
	logName = "fm-stores-timer"
	// dueHour is a clock hour in the settings' time zone.
	dueHour = 7
	// toolFolders are where asc is installed. A launch job's PATH has neither.
	toolFolders = "/opt/homebrew/bin:/usr/local/bin"
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-stores-timer",
	Description: "Save what each store says about your apps once a day from 7:00 in the time zone the settings file names, as \"ft-axi outside stores --save\" does, and read again after 5, 30 and 120 minutes what failed. It only reads.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "when the read is due and where the snapshot is"},
		{Name: "tick", Summary: "save the snapshot if today's is due and not saved, or make the retries that are due (used by the launch job)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would happen and read nothing; only spelled exactly --dry-run"}}},
		{Name: "install", Summary: "load the launchd job that runs tick every five minutes"},
		{Name: "uninstall", Summary: "remove the launchd job"},
		{Name: "plist", Summary: "print the launchd job"},
	},
	Live: Live,
}

// Live is what this Mac holds about the timer. It reads no store.
func Live(d *toon.Doc) {
	d.Object("stores_timer", func() {
		d.Field("installed", launchd.Installed(label))
		t, err := load()
		if err != nil {
			d.Field("settings", err.Error())
			return
		}
		last, err := t.keeper.Latest()
		switch {
		case err != nil:
			d.Field("saved_at", "unreadable")
		case last.SavedAt == "":
			d.Field("saved_at", "never")
		default:
			d.Field("saved_at", last.SavedAt)
		}
	})
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(run(args, time.Now, os.Stdout))
}

type timer struct {
	keeper outside.Keeper
}

func load() (timer, error) {
	cfg, err := settings.LoadStores()
	if err != nil {
		return timer{}, err
	}
	// Without one the due hour would be the Mac's, whatever that is.
	if cfg.TimeZone == "" {
		return timer{}, errors.New("the stores timer needs stores time_zone, such as Europe/London (docs/settings.md)")
	}
	k, err := outside.NewKeeper(cfg)
	return timer{keeper: k}, err
}

func (t timer) due(now time.Time) time.Time {
	y, m, d := now.In(t.keeper.Zone).Date()
	return time.Date(y, m, d, dueHour, 0, 0, 0, t.keeper.Zone)
}

// run takes the clock so a test can set it.
func run(args []string, now func() time.Time, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var err error
	var t timer
	// The other actions only touch the launch job.
	switch call.Command.Name {
	case "plan", "tick", "install":
		if t, err = load(); err != nil {
			return axi.Fail(out, err)
		}
		t.keeper.Now = now
	}
	switch call.Command.Name {
	case "plan":
		var d toon.Doc
		d.Field("due", fmt.Sprintf("daily from %d:00 %s", dueHour, t.keeper.Zone))
		d.Field("snapshot", axi.Tilde(t.keeper.Path()))
		d.Field("apps", len(t.keeper.Apps))
		_, err = io.WriteString(out, d.String())
	case "tick":
		// The flag parser also takes -dry-run and --dry-run=true. A near miss
		// must not be read as either kind of tick.
		dryRun := slices.Equal(args, []string{"tick", "--dry-run"})
		if !dryRun && !slices.Equal(args, []string{"tick"}) {
			return axi.Fail(out, axi.Usagef("tick takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		// The launch job logs a failure in this form.
		if err = t.tick(out, dryRun); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	case "plist":
		command, logp := launchd.Paths(logName)
		_, err = io.WriteString(out, launchd.Plist(label, logp, command))
	case "install":
		err = launchd.InstallCommand(out, label, logName)
	case "uninstall":
		err = launchd.UninstallCommand(out, label)
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

// tick saves today's snapshot when it is due, and otherwise makes the retries
// that are. A failed read is in the snapshot and the log, not a failed tick; a
// read with no listing at all, as on a Mac with no network yet, is tried again
// whole at the next tick.
func (t timer) tick(out io.Writer, dryRun bool) error {
	now := t.keeper.Now()
	say := func(line string) { fmt.Fprintln(out, now.Format(time.RFC3339), line) }
	if !dryRun {
		unlock, err := t.keeper.Lock(false)
		if errors.Is(err, outside.ErrBusy) {
			say("another read is running")
			return nil
		}
		if err != nil {
			return err
		}
		defer unlock()
	}
	full := false
	if !now.Before(t.due(now)) {
		done, err := t.keeper.Done(t.due(now))
		if err != nil {
			return err
		}
		full = !done
	}
	retry := false
	if !full {
		var err error
		if retry, err = t.keeper.Due(); err != nil {
			return err
		}
	}
	if dryRun {
		switch {
		case full:
			say("would read the stores and save " + axi.Tilde(t.keeper.Path()))
		case retry:
			say("would read again what failed and save " + axi.Tilde(t.keeper.Path()))
		case now.Before(t.due(now)):
			say(fmt.Sprintf("nothing is due before %d:00 %s", dueHour, t.keeper.Zone))
		default:
			say("today's snapshot is saved")
		}
		return nil
	}
	if !full && !retry {
		return nil
	}
	if err := os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+toolFolders); err != nil {
		return err
	}
	unread := func(app, store, source, why string) {
		if source == "" {
			source = "status"
		}
		say(fmt.Sprintf("unread: %s %s %s: %s", app, store, source, why))
	}
	if retry {
		_, reads, err := t.keeper.Retry(context.Background())
		if err != nil {
			return err
		}
		failed := 0
		for _, r := range reads {
			if r.Why != "" {
				failed++
			}
		}
		say(fmt.Sprintf("read %d failed reads again, %d failed again", len(reads), failed))
		for _, r := range reads {
			if r.Why != "" {
				unread(r.App, r.Store, r.Source, r.Why)
			}
		}
		return nil
	}
	snap, err := t.keeper.Save(context.Background())
	if err != nil {
		return err
	}
	say(fmt.Sprintf("saved %d listings, %d reads failed", len(snap.Stores), snap.Unread()))
	for _, l := range snap.Stores {
		if l.State == "unread" {
			unread(l.App, l.Store, "", l.Why)
		}
		if v := l.Versions; v != nil && v.State == "unread" {
			unread(l.App, l.Store, "versions", v.Why)
		}
		if n := l.Numbers; n != nil && n.State == "unread" {
			unread(l.App, l.Store, "numbers", n.Why)
		}
		for _, s := range l.Sources {
			if s.State == "unread" {
				unread(l.App, l.Store, s.Source, s.Why)
			}
		}
	}
	return nil
}
