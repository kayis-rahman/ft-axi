// Package fmtestlabtimer is fm-testlab-timer, which starts the daily Test Lab
// rotation the settings file names, at 10:23 UTC.
package fmtestlabtimer

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const logName = "fm-testlab-timer"

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-testlab-timer",
	Description: "Start the daily Test Lab rotation the settings file names. It uses the gh sign-in already on this Mac; times are UTC.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "which app runs on each weekday and whose turn it is"},
		{Name: "tick", Summary: "dispatch today's rotation if due and not yet run (used by the launch job)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would happen and dispatch nothing; only spelled exactly --dry-run"}}},
		{Name: "dispatch", Args: "<repo>", Summary: "start one app's rotation now (spends Test Lab quota)", Min: 1, Max: 1},
		{Name: "install", Summary: "load the launchd job that runs tick every five minutes"},
		{Name: "uninstall", Summary: "remove the launchd job"},
		{Name: "plist", Summary: "print the launchd job"},
	},
	Live: Live,
}

// Live is what this Mac holds about the timer. It asks GitHub nothing.
func Live(d *toon.Doc) {
	clock := time.Now()
	d.Object("testlab_timer", func() {
		d.Field("installed", launchd.Installed(testlab.Label))
		if _, rotation, err := rotation(); err != nil {
			d.Field("settings", err.Error())
		} else {
			d.Field("today", rotation.RepoFor(clock))
		}
		d.Field("due", testlab.DueAt(clock).Format("15:04 UTC"))
	})
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(run(args, testlab.NewClient(), time.Now(), os.Stdout))
}

// run takes the GitHub client and the time so a test can give it a stand-in and
// a moment past due. It returns the exit status.
func run(args []string, client *testlab.Client, clock time.Time, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	ctx := context.Background()
	var err error
	var turns testlab.Rotation
	// The other actions only touch the launch job.
	switch call.Command.Name {
	case "plan", "tick", "dispatch", "install":
		var owner string
		if owner, turns, err = rotation(); err != nil {
			return axi.Fail(out, err)
		}
		client.Owner = owner
	}
	switch call.Command.Name {
	case "plan":
		err = plan(out, turns, clock.UTC())
	case "tick":
		// The flag parser also takes -dry-run and --dry-run=true. A near miss
		// must not be read as either kind of tick.
		dryRun := slices.Equal(args, []string{"tick", "--dry-run"})
		if !dryRun && !slices.Equal(args, []string{"tick"}) {
			return axi.Fail(out, axi.Usagef("tick takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		var o testlab.Outcome
		// The launch job logs these lines; their form is kept.
		if o, err = testlab.Tick(ctx, client, turns, clock, dryRun); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		fmt.Fprintf(out, "%s %s %s\n", time.Now().UTC().Format(time.RFC3339), o.Repo, o.Action)
	case "dispatch":
		repo := call.Args[0]
		if !slices.Contains(turns.Repos(), repo) {
			return axi.Fail(out, axi.Usagef("unknown app %q", repo).With("apps: "+strings.Join(turns.Repos(), ", ")))
		}
		if err = client.Dispatch(ctx, repo); err == nil {
			var d toon.Doc
			d.Field("dispatched", repo)
			_, err = io.WriteString(out, d.String())
		}
	case "plist":
		command, logp := launchd.Paths(logName)
		_, err = io.WriteString(out, launchd.Plist(testlab.Label, logp, command))
	case "install":
		err = launchd.InstallCommand(out, testlab.Label, logName)
	case "uninstall":
		err = launchd.UninstallCommand(out, testlab.Label)
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func rotation() (owner string, turns testlab.Rotation, err error) {
	t, err := settings.LoadTestlab()
	if err != nil {
		return "", nil, err
	}
	return t.GitHubOwner, testlab.NewRotation(t), nil
}

func plan(out io.Writer, turns testlab.Rotation, now time.Time) error {
	var d toon.Doc
	var rows [][]any
	for day := time.Sunday; day <= time.Saturday; day++ {
		rows = append(rows, []any{day.String(), turns.RepoFor(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(day)))})
	}
	d.Table("schedule", "0 days", []string{"day", "app"}, rows)
	d.Field("due", testlab.DueAt(now).Format("15:04 UTC"))
	d.Field("now", now.Format("Mon 15:04"))
	d.Field("today", turns.RepoFor(now))
	_, err := io.WriteString(out, d.String())
	return err
}
