// Package fmnightlytimer is fm-nightly-timer, which starts the settings file's
// nightly GitHub workflows at 4:00.
package fmnightlytimer

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/nightly"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const logName = "fm-nightly-timer"

// Arguments reach the script as data, so no job name is read as AppleScript.
const notifyScript = `on run argv
display notification (item 1 of argv) with title "Nightly jobs"
end run`

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-nightly-timer",
	Description: "Start nightly GitHub workflows at 4:00 in the time zone the settings file names. It uses the gh sign-in already on this Mac.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "the jobs, when they are due, and each run's result (read only)"},
		{Name: "tick", Summary: "start the jobs that are due and have not run (used by the launch job)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would happen and start nothing; only spelled exactly --dry-run"}}},
		{Name: "install", Summary: "load the launchd job that runs tick every five minutes"},
		{Name: "uninstall", Summary: "remove the launchd job"},
		{Name: "plist", Summary: "print the launchd job"},
	},
	Live: Live,
}

// Live is what this Mac holds about the timer. It shows the results the last
// tick stored. It asks GitHub nothing and starts nothing.
func Live(d *toon.Doc) {
	d.Object("nightly_timer", func() {
		d.Field("installed", launchd.Installed(nightly.Label))
		schedule, err := schedule()
		if err != nil {
			d.Field("settings", err.Error())
			return
		}
		dir, err := stateDir()
		if err != nil {
			d.Field("tonight", "unreadable")
			return
		}
		results, err := (&nightly.Timer{Schedule: schedule, Dir: dir}).Saved(time.Now())
		if err != nil {
			d.Field("tonight", "unreadable")
			return
		}
		d.Field("tonight", nightly.Summary(results))
		nightly.WriteResults(d, results)
	})
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(run(args, testlab.NewClient(), os.Stdout))
}

// run takes the GitHub client so a test can give it a stand-in.
func run(args []string, client *testlab.Client, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var err error
	var timer nightly.Schedule
	// The other actions only touch the launch job.
	switch call.Command.Name {
	case "plan", "tick", "install":
		if timer, err = schedule(); err != nil {
			return axi.Fail(out, err)
		}
	}
	switch call.Command.Name {
	case "plan":
		_, err = io.WriteString(out, planText(client, timer))
	case "tick":
		// The flag parser also takes -dry-run and --dry-run=true. A near miss
		// must not be read as either kind of tick.
		dryRun := slices.Equal(args, []string{"tick", "--dry-run"})
		if !dryRun && !slices.Equal(args, []string{"tick"}) {
			return axi.Fail(out, axi.Usagef("tick takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		// The launch job logs a failure in this form.
		if err = tick(out, client, timer, dryRun); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	case "plist":
		command, logp := launchd.Paths(logName)
		_, err = io.WriteString(out, launchd.Plist(nightly.Label, logp, command))
	case "install":
		err = launchd.InstallCommand(out, nightly.Label, logName)
	case "uninstall":
		err = launchd.UninstallCommand(out, nightly.Label)
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func stateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", logName), nil
}

func schedule() (nightly.Schedule, error) {
	n, err := settings.LoadNightly()
	if err != nil {
		return nightly.Schedule{}, err
	}
	return nightly.NewSchedule(n)
}

// planText is the schedule plus tonight's results. The result read only
// sends GET: it does not start, rerun or upload a workflow.
func planText(client *testlab.Client, timer nightly.Schedule) string {
	var b strings.Builder
	b.WriteString(timer.Plan())
	t := &nightly.Timer{Schedule: timer, GitHub: client}
	results, err := t.Results(context.Background(), time.Now())
	var d toon.Doc
	if err != nil {
		d.Field("results", "unread: "+err.Error())
	} else {
		d.Field("tonight", nightly.Summary(results))
		nightly.WriteResults(&d, results)
	}
	b.WriteString(d.String())
	return b.String()
}

func tick(out io.Writer, client *testlab.Client, timer nightly.Schedule, dryRun bool) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	t := &nightly.Timer{
		Schedule: timer,
		GitHub:   client,
		Dir:      dir,
		Notify: func(msg string) error {
			out, err := exec.Command("/usr/bin/osascript", "-e", notifyScript, msg).CombinedOutput()
			if err != nil {
				return fmt.Errorf("notification failed: %v: %s", err, out)
			}
			return nil
		},
		Log: func(line string) { fmt.Fprintln(out, time.Now().Format(time.RFC3339), line) },
	}
	return t.Tick(context.Background(), time.Now(), dryRun)
}
