// Package fthealth is `ft-axi health`, the read-only health check of the fleet
// tools on one Mac, including each nightly job's result, and its timer that
// posts one Mac notification per change.
package fthealth

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/health"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/nightly"
	"github.com/kayis-rahman/ft-axi/internal/reload"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	label   = health.HealthLabel
	logName = "ft-axi-health"
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Description: "Read-only health check of the fleet tools on this Mac: whether each configured timer's launch agent is loaded, its last exit and its last success against its schedule, each nightly job's result, a refused GitHub sign-in, an ended Apple web session as the stores timer saved it, ft-axi crash reports since the last install, and unread low-space notices. Its timer posts one Mac notification per change and says when a fault clears.",
	Commands: []*axi.Command{
		{Name: "check", Summary: "print the health list, changing nothing; exits 1 when it finds a fault",
			Examples: []string{"{} check"}},
		{Name: "tick", Summary: "check and post one Mac notification per change (used by the launch job)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would change and notify or write nothing; only spelled exactly --dry-run"}}},
		{Name: "install", Summary: "load the launchd job that runs tick every five minutes"},
		{Name: "uninstall", Summary: "remove the launchd job"},
		{Name: "plist", Summary: "print the launchd job"},
	},
	Live: Live,
	Notes: `Only timers whose settings section exists are checked: cache, nightly, stores, testlab and backup. The update timer has no settings section, so it is always checked. The Apple web session is read from the stores timer's saved snapshot; this command never signs in. The timer stores fault keys in ~/.local/state/ft-axi/health.json, so a fault is notified once, not again on a repeat tick, and a cleared fault is notified once. A nightly job that failed, or whose check no runner took, is such a fault, once per run. The reading starts, reruns and uploads nothing. The existing daily outside-wait check prints this same list; no second daily automation is added.
Exit status: 0 no faults, 1 faults found or unable to check, 2 a wrong command line.
`,
}

// Live is what this Mac holds about the health timer. It reads only.
func Live(d *toon.Doc) {
	d.Object("health_timer", func() {
		d.Field("installed", launchd.Installed(label))
	})
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(run(args, os.Stdout))
}

type runtimeEnv struct {
	deps      health.Deps
	now       func() time.Time
	statePath func() (string, error)
}

func realEnv() runtimeEnv {
	return runtimeEnv{deps: health.Deps{}, now: time.Now, statePath: stateFile}
}

func stateFile() (string, error) {
	dir, err := reload.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "health.json"), nil
}

func run(args []string, out io.Writer) int {
	return runWith(args, out, realEnv())
}

func runWith(args []string, out io.Writer, env runtimeEnv) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	switch call.Command.Name {
	case "check":
		return check(out, env)
	case "tick":
		// The flag parser also takes -dry-run and --dry-run=true. A near miss
		// must not drop the notification or write state.
		dryRun := slices.Equal(args, []string{"tick", "--dry-run"})
		if !dryRun && !slices.Equal(args, []string{"tick"}) {
			return axi.Fail(out, axi.Usagef("tick takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		return tick(out, dryRun, env)
	case "plist":
		command, logp := launchd.Paths(logName)
		if _, err := io.WriteString(out, launchd.Plist(label, logp, command)); err != nil {
			return axi.Fail(out, err)
		}
		return 0
	case "install":
		if err := launchd.InstallCommand(out, label, logName); err != nil {
			return axi.Fail(out, err)
		}
		return 0
	case "uninstall":
		if err := launchd.UninstallCommand(out, label); err != nil {
			return axi.Fail(out, err)
		}
		return 0
	}
	return 2
}

func check(out io.Writer, env runtimeEnv) int {
	r, err := health.Check(context.Background(), env.deps, env.now())
	if err != nil {
		return axi.Fail(out, err)
	}
	if _, err := io.WriteString(out, render(r)); err != nil {
		return axi.Fail(out, err)
	}
	if n := len(r.Faults); n > 0 {
		return axi.Fail(out, fmt.Errorf("%d health %s found", n, plural(n, "fault", "faults")))
	}
	return 0
}

func tick(out io.Writer, dryRun bool, env runtimeEnv) int {
	path, err := env.statePath()
	if err != nil {
		return axi.Fail(out, err)
	}
	now := env.now()
	r, added, cleared, err := health.Tick(context.Background(), env.deps, path, now, dryRun)
	if err != nil {
		return axi.Fail(out, err)
	}
	if !dryRun && len(added) == 0 && len(cleared) == 0 {
		return 0
	}
	var msg string
	if dryRun {
		msg = "would notify: "
		if len(added) == 0 && len(cleared) == 0 {
			msg += "no change"
		}
	} else {
		msg = "health: "
	}
	if len(added) > 0 {
		for i, f := range added {
			if i > 0 {
				msg += "; "
			}
			msg += f.Text
		}
	}
	if len(cleared) > 0 {
		if len(added) > 0 {
			msg += "; "
		}
		msg += "cleared: "
		for i, f := range cleared {
			if i > 0 {
				msg += "; "
			}
			msg += f.Text
		}
	}
	if dryRun && len(added) == 0 && len(cleared) == 0 {
		msg = "health: no change (" + strconv.Itoa(len(r.Faults)) + " " + plural(len(r.Faults), "fault", "faults") + ")"
	}
	fmt.Fprintln(out, now.Format(time.RFC3339), msg)
	return 0
}

func render(r health.Report) string {
	var d toon.Doc
	d.Field("checked_at", r.At.UTC().Format(time.RFC3339))
	var timers [][]any
	for _, t := range r.Timers {
		exit := "none"
		if t.LastExit != nil {
			exit = strconv.Itoa(*t.LastExit)
		}
		last := "never"
		if !t.LastSuccess.IsZero() {
			last = t.LastSuccess.UTC().Format(time.RFC3339)
		}
		timers = append(timers, []any{t.Name, t.Loaded, exit, last, t.Due, t.State, t.Detail})
	}
	d.Table("timers", "0 timers", []string{"timer", "loaded", "last_exit", "last_success", "due", "state", "detail"}, timers)
	d.Object("github_signin", func() {
		d.Field("state", r.GitHub.State)
		if r.GitHub.Detail != "" {
			d.Field("detail", r.GitHub.Detail)
		}
	})
	d.Object("apple_session", func() {
		d.Field("state", r.Apple.State)
		if r.Apple.Detail != "" {
			d.Field("detail", r.Apple.Detail)
		}
		if r.Apple.SavedAt != "" {
			d.Field("saved_at", r.Apple.SavedAt)
		}
	})
	var crashes [][]any
	for _, c := range r.Crashes {
		crashes = append(crashes, []any{c.File, c.At.UTC().Format(time.RFC3339)})
	}
	d.Table("crashes", "none", []string{"file", "at"}, crashes)
	var low [][]any
	for _, n := range r.LowSpace {
		low = append(low, []any{n.At.UTC().Format(time.RFC3339), n.Task, n.Text})
	}
	d.Table("low_space", "none", []string{"at", "task", "text"}, low)
	var faults [][]any
	for _, f := range r.Faults {
		faults = append(faults, []any{f.Key, f.Kind, f.Timer, f.Text})
	}
	d.Table("faults", "none", []string{"key", "kind", "timer", "text"}, faults)
	if r.NightlyRead != "" {
		d.Field("nightly_read", r.NightlyRead)
	}
	nightly.WriteResults(&d, r.NightlyJobs)
	return d.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
