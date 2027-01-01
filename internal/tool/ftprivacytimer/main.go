// Package ftprivacytimer is `ft-axi timer privacy`, which opens a site's pull
// request when an app's privacy text changes and checks the live page after it
// is merged.
package ftprivacytimer

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/privacy"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Arguments reach the script as data, so no app name is read as AppleScript.
const notifyScript = `on run argv
display notification (item 1 of argv) with title "Privacy pages"
end run`

// Spec is the tool's command table.
var Spec = axi.Tool{
	Description: "Keep a site's copy of each app's privacy text current, for the apps the settings file names. When a text on an app's main differs from the site's, it runs the site's sync tool and opens one pull request for that app, and never merges it. Once the site's main holds a new text it runs the release kit's live check. It notifies about a pull request to merge and a live page that stays wrong. It uses the gh sign-in already on this Mac.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "the site and the apps"},
		{Name: "tick", Summary: "check the live pages and open or update pull requests (used by the launch job)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "read GitHub, say what would happen and change nothing; only spelled exactly --dry-run"}}},
		{Name: "install", Summary: "load the launchd job that runs tick every 15 minutes"},
		{Name: "uninstall", Summary: "remove the launchd job"},
		{Name: "plist", Summary: "print the launchd job"},
	},
	Live: Live,
}

func stateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", privacy.Name), nil
}

// Live is what this Mac holds about the timer. It asks GitHub nothing.
func Live(d *toon.Doc) {
	d.Object("privacy_timer", func() {
		d.Field("installed", launchd.Installed(privacy.Label))
		if _, err := settings.LoadPrivacy(); err != nil {
			d.Field("settings", err.Error())
			return
		}
		dir, err := stateDir()
		var s privacy.State
		if err == nil {
			s, err = privacy.LoadState(dir)
		}
		if err != nil {
			d.Field("state", "unreadable: "+err.Error())
			return
		}
		if s.LastSuccess.IsZero() {
			d.Field("last_success", "never")
		} else {
			d.Field("last_success", s.LastSuccess.Format(time.RFC3339))
		}
		for _, page := range slices.Sorted(maps.Keys(s.Pulls)) {
			if url := s.Pulls[page].URL; url != "" {
				d.Field("pull_request_"+page, url)
			}
		}
		for _, page := range slices.Sorted(maps.Keys(s.Apps)) {
			if why := s.Apps[page].Failed; why != "" {
				d.Field("live_failed_"+page, why)
			}
		}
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
	var cfg *settings.Privacy
	var err error
	// The other actions only touch the launch job.
	switch call.Command.Name {
	case "plan", "tick", "install":
		if cfg, err = settings.LoadPrivacy(); err != nil {
			return axi.Fail(out, err)
		}
	}
	switch call.Command.Name {
	case "plan":
		var d toon.Doc
		d.Field("due", "every 15 minutes")
		d.Field("site", cfg.GitHubOwner+"/"+cfg.Site.Repo)
		var rows [][]any
		for _, a := range cfg.Apps {
			rows = append(rows, []any{a.Name, a.Repo, a.Page})
		}
		d.Table("apps", "0 apps", []string{"name", "repo", "page"}, rows)
		_, err = io.WriteString(out, d.String())
	case "tick":
		// The flag parser also takes -dry-run and --dry-run=true. A near miss
		// must not be read as either kind of tick.
		dryRun := slices.Equal(args, []string{"tick", "--dry-run"})
		if !dryRun && !slices.Equal(args, []string{"tick"}) {
			return axi.Fail(out, axi.Usagef("tick takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		// The launch job logs a failure in this form.
		if err = tick(out, client, cfg, dryRun); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	case "plist":
		command, logp := launchd.Paths(privacy.Name)
		_, err = io.WriteString(out, launchd.PlistAction(privacy.Label, logp, "tick", privacy.Interval, command))
	case "install":
		err = launchd.InstallActionCommand(out, privacy.Label, privacy.Name, "tick", privacy.Interval)
	case "uninstall":
		err = launchd.UninstallCommand(out, privacy.Label)
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func tick(out io.Writer, client *testlab.Client, cfg *settings.Privacy, dryRun bool) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	t := &privacy.Timer{
		Config: cfg,
		GitHub: client,
		Dir:    dir,
		Tools: &privacy.Local{Config: cfg, Dir: filepath.Join(dir, "repos"),
			Remote: privacy.GitHubRemote(cfg.GitHubOwner)},
		Notify: func(msg string) error {
			out, err := exec.Command("/usr/bin/osascript", "-e", notifyScript, msg).CombinedOutput()
			if err != nil {
				return fmt.Errorf("notification failed: %v: %s", err, out)
			}
			return nil
		},
		Log: func(line string) { fmt.Fprintln(out, time.Now().Format(time.RFC3339), line) },
	}
	// A hung download must not hold the lock against every later tick.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return t.Tick(ctx, time.Now(), dryRun)
}
