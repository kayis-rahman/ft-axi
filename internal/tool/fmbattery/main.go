// Package fmbattery is `ft-axi timer battery`, which rings and posts a
// notification when a Mac on battery gets low.
package fmbattery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	label   = "com.fleet-tools.battery-timer"
	logName = "fm-battery-timer"
	// every is the seconds between reads. A Mac loses about a percent a minute
	// at its fastest, so no threshold is passed by far before it is seen.
	every = 60
	sound = "/System/Library/Sounds/Sosumi.aiff"
	// toolFolders are where gh-axi and node are installed. A launch job's PATH
	// has neither.
	toolFolders = "/opt/homebrew/bin:/usr/local/bin"
)

// thresholds are the percentages that ring, highest first.
var thresholds = []int{15, 12}

// Arguments reach the script as data, not as AppleScript.
const notifyScript = `on run argv
display notification (item 1 of argv) with title "Battery low"
end run`

// Spec is the tool's command table.
var Spec = axi.Tool{
	Description: "Ring and post a notification when this Mac is on battery at 15%, and once more at 12%. It reads pmset once a minute. With a report issue set, it also comments each warning on that issue in a private GitHub repository.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "the battery now, and what has rung since it was last charged"},
		{Name: "tick", Summary: "read the battery and ring if it newly reached a threshold (used by the launch job)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would happen and ring nothing; only spelled exactly --dry-run"}}},
		{Name: "install", Summary: "load the launchd job that runs tick every minute"},
		{Name: "report-test", Summary: "post one comment marked as a test to the report issue"},
		{Name: "uninstall", Summary: "remove the launchd job"},
		{Name: "plist", Summary: "print the launchd job"},
	},
	Live: Live,
}

// Live is what this Mac holds about the timer.
func Live(d *toon.Doc) {
	d.Object("battery_timer", func() {
		d.Field("installed", launchd.Installed(label))
	})
}

// mac is what the tool reads and runs on the computer.
type mac struct {
	battery func() (string, error)
	run     func(name string, args ...string) (string, error)
	state   string
	target  string
}

func system() (mac, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return mac{}, err
	}
	return mac{
		battery: func() (string, error) {
			out, err := exec.Command("/usr/bin/pmset", "-g", "batt").Output()
			return string(out), err
		},
		run: func(name string, args ...string) (string, error) {
			var stderr bytes.Buffer
			cmd := exec.Command(name, args...)
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				// gh-axi prints its errors on stdout.
				return "", fmt.Errorf("%s: %v: %s%s", name, err, stderr.String(), out)
			}
			return string(out), nil
		},
		state:  filepath.Join(home, ".local", "state", "ft-axi", "battery-alert.json"),
		target: filepath.Join(home, ".config", "ft-axi", "battery.json"),
	}, nil
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	if err := os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+toolFolders); err != nil {
		os.Exit(axi.Fail(os.Stdout, err))
	}
	m, err := system()
	if err != nil {
		os.Exit(axi.Fail(os.Stdout, err))
	}
	os.Exit(run(args, m, os.Stdout))
}

func run(args []string, m mac, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var err error
	switch call.Command.Name {
	case "plan":
		err = m.plan(out)
	case "tick":
		// As in the other timers, a near miss of --dry-run must not ring.
		dryRun := slices.Equal(args, []string{"tick", "--dry-run"})
		if !dryRun && !slices.Equal(args, []string{"tick"}) {
			return axi.Fail(out, axi.Usagef("tick takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		// The launch job logs a failure in this form.
		if err = m.tick(out, dryRun); err != nil {
			fmt.Fprintln(os.Stderr, time.Now().Format(time.RFC3339), "error:", err)
			return 1
		}
	case "report-test":
		err = m.reportTest(out)
	case "plist":
		command, logp := launchd.Paths(logName)
		_, err = io.WriteString(out, launchd.PlistAction(label, logp, "tick", every, command))
	case "install":
		err = launchd.InstallActionCommand(out, label, logName, "tick", every)
	case "uninstall":
		err = launchd.UninstallCommand(out, label)
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

type reading struct {
	onBattery bool
	percent   int
}

var percentage = regexp.MustCompile(`(\d+)%`)

// read takes the source and charge from `pmset -g batt`. A Mac on the charger,
// or with no battery, needs no percentage.
func (m mac) read() (reading, error) {
	text, err := m.battery()
	if err != nil {
		return reading{}, fmt.Errorf("pmset: %w", err)
	}
	r := reading{onBattery: strings.Contains(text, "'Battery Power'")}
	found := percentage.FindStringSubmatch(text)
	if found != nil {
		r.percent, err = strconv.Atoi(found[1])
	} else if r.onBattery {
		err = fmt.Errorf("no percentage in pmset output: %q", text)
	}
	return r, err
}

// rung is what has rung since the battery was last charged.
type rung struct {
	Threshold int `json:"threshold"`
	// Percent is the charge last seen, which shows a charge made while nothing
	// was reading, as when the Mac slept on its charger.
	Percent int `json:"percent"`
	// Unsent is a warning that rang but has not reached the report issue.
	Unsent bool `json:"unsent,omitempty"`
}

func (m mac) load() (rung, error) {
	var r rung
	data, err := os.ReadFile(m.state)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	// A damaged file counts as nothing rung: ringing twice beats not ringing.
	if json.Unmarshal(data, &r) != nil {
		return rung{}, nil
	}
	return r, nil
}

func (m mac) save(r rung) error {
	if r.Threshold == 0 {
		if err := os.Remove(m.state); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.state), 0o700); err != nil {
		return err
	}
	return os.WriteFile(m.state, data, 0o600)
}

// due gives what has rung and still counts, and the threshold to ring now, 0
// for none. Waking below both rings once, for the lower one.
func due(r reading, last rung) (keep rung, ring int) {
	// One percent up is the gauge settling; two is a charge.
	if !r.onBattery || r.percent > thresholds[0] || r.percent >= last.Percent+2 {
		last = rung{}
	}
	if !r.onBattery {
		return rung{}, 0
	}
	for _, t := range thresholds {
		if r.percent <= t && (last.Threshold == 0 || t < last.Threshold) {
			ring = t
		}
	}
	if last.Threshold != 0 {
		last.Percent = r.percent
	}
	return last, ring
}

// alert rings and posts the notification. The sound is played apart from the
// notification so it is heard with notifications off or a Focus on. It reports
// whether the sound played.
func (m mac) alert(percent int) (bool, error) {
	_, banner := m.run("/usr/bin/osascript", "-e", notifyScript, warning(percent))
	_, ring := m.run("/usr/bin/afplay", sound)
	return ring == nil, errors.Join(banner, ring)
}

func (m mac) tick(out io.Writer, dryRun bool) error {
	r, err := m.read()
	if err != nil {
		return err
	}
	last, err := m.load()
	if err != nil {
		return err
	}
	keep, ring := due(r, last)
	// The launch job logs only what rings, so its log stays small.
	say := func(line string) { fmt.Fprintln(out, time.Now().Format(time.RFC3339), line) }
	if dryRun {
		switch {
		case ring != 0:
			say(fmt.Sprintf("would ring for %d%%: battery at %d%%", ring, r.percent))
		case !r.onBattery:
			say("nothing to ring: not on battery")
		default:
			say(fmt.Sprintf("nothing to ring: battery at %d%%", r.percent))
		}
		return nil
	}
	var failed error
	if ring != 0 {
		var played bool
		played, failed = m.alert(r.percent)
		// Unplayed, it stays due and the next tick tries again.
		if played {
			keep = rung{Threshold: ring, Percent: r.percent, Unsent: true}
			say(fmt.Sprintf("rang for %d%%: battery at %d%%", ring, r.percent))
		}
	}
	// A post that fails is tried again each tick while the warning still counts.
	if keep.Unsent {
		err := m.post(warning(r.percent))
		keep.Unsent = err != nil && !errors.Is(err, errNoTarget)
		if !errors.Is(err, errNoTarget) {
			failed = errors.Join(failed, err)
		}
	}
	return errors.Join(failed, m.save(keep))
}

func (m mac) plan(out io.Writer) error {
	r, err := m.read()
	if err != nil {
		return err
	}
	last, err := m.load()
	if err != nil {
		return err
	}
	keep, _ := due(r, last)
	var d toon.Doc
	d.Field("on_battery", r.onBattery)
	d.Field("percent", r.percent)
	d.Field("rings_at", "15% and 12%")
	switch t, err := m.reportTo(); {
	case errors.Is(err, errNoTarget):
		d.Field("report_issue", "none")
	case err != nil:
		d.Field("report_issue", err.Error())
	default:
		d.Field("report_issue", fmt.Sprintf("%s#%d", t.Repo, t.Issue))
	}
	if keep.Threshold == 0 {
		d.Field("rung", "none")
	} else {
		d.Field("rung", fmt.Sprintf("%d%%", keep.Threshold))
	}
	_, err = io.WriteString(out, d.String())
	return err
}
