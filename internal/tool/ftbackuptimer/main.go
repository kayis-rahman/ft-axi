// Package ftbackuptimer is `ft-axi timer backup`, which makes the day's checked
// copy of the app's record on another drive and says when it could not.
package ftbackuptimer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/backup"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	label   = "com.fleet-tools.backup-timer"
	logName = "ft-backup-timer"
	// retryAfter keeps a drive that stays away from being tried at every tick.
	retryAfter = time.Hour
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Description: "Copy the Infinitary app's record (its databases, attachments and saved card files, no secrets) to the drive the settings file names, once a day. Each copy is checked before it takes its day's name, then the days past keep_days are dropped. A failure raises a notification.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "when the copy is due, from where and to where"},
		{Name: "run", Summary: "make today's copy now, replacing one already made today"},
		{Name: "tick", Summary: "make today's copy if it is due and not made (used by the launch job)",
			Flags: []axi.Flag{{Name: "dry-run", Def: false, Help: "say what would happen and write nothing; only spelled exactly --dry-run"}}},
		{Name: "install", Summary: "load the launchd job that runs tick every five minutes"},
		{Name: "uninstall", Summary: "remove the launchd job"},
		{Name: "plist", Summary: "print the launchd job"},
	},
	Live: Live,
}

// state is what the last tries came to. It stays on this disk, so that a
// missing drive can still be told apart from a day already copied.
type state struct {
	// Done is the day of the last copy, and At when it was made.
	Done string `json:"done,omitempty"`
	At   string `json:"at,omitempty"`
	// Failed is when the last try failed, "" after one that worked.
	Failed string `json:"failed,omitempty"`
	Why    string `json:"why,omitempty"`
	// Told is the day a failure was last notified.
	Told string `json:"told,omitempty"`
}

func stateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", logName), nil
}

func loadState(dir string) (state, error) {
	var s state
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

func (s state) save(dir string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	// Renamed into place: a half-written state would fail every later tick.
	file := filepath.Join(dir, "state.json")
	if err := os.WriteFile(file+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// Live is what this Mac holds about the timer. It reads nothing on the drive.
func Live(d *toon.Doc) {
	d.Object("backup_timer", func() {
		d.Field("installed", launchd.Installed(label))
		if _, err := settings.LoadBackup(); err != nil {
			d.Field("settings", err.Error())
			return
		}
		dir, err := stateDir()
		var s state
		if err == nil {
			s, err = loadState(dir)
		}
		if err != nil {
			d.Field("last_copy", "unreadable: "+err.Error())
			return
		}
		if s.At == "" {
			d.Field("last_copy", "never")
		} else {
			d.Field("last_copy", s.At)
		}
		if s.Failed != "" {
			d.Field("failed", s.Failed+": "+s.Why)
		}
	})
}

// what a test replaces.
type world struct {
	now    func() time.Time
	notify func(string) error
	// mounted is nil outside tests; see backup.Job.
	mounted func(drive, source string) error
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(run(args, world{now: time.Now, notify: notify}, os.Stdout))
}

func notify(text string) error {
	out, err := exec.Command("/usr/bin/osascript", "-e",
		"on run argv\ndisplay notification (item 1 of argv) with title \"Record backup\"\nend run", text).CombinedOutput()
	if err != nil {
		return fmt.Errorf("notification failed: %w: %s", err, out)
	}
	return nil
}

type timer struct {
	world
	job  backup.Job
	zone *time.Location
	hour int
}

func load(w world) (timer, error) {
	cfg, err := settings.LoadBackup()
	if err != nil {
		return timer{}, err
	}
	zone, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		return timer{}, err
	}
	return timer{world: w, zone: zone, hour: *cfg.Hour, job: backup.Job{
		Source: cfg.Source, Drive: cfg.Drive, Folder: cfg.Folder, Keep: cfg.KeepDays, Mounted: w.mounted,
	}}, nil
}

func run(args []string, w world, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var t timer
	var err error
	name := call.Command.Name
	// The other actions only touch the launch job.
	if name != "uninstall" && name != "plist" {
		t, err = load(w)
		// A launch job with unusable settings must not fail unseen.
		if err != nil && name == "tick" && !call.Bool("dry-run") {
			err = errors.Join(err, unusable(w, err))
		}
		if err != nil {
			return axi.Fail(out, err)
		}
	}
	switch name {
	case "plan":
		var d toon.Doc
		d.Field("due", fmt.Sprintf("daily from %d:00 %s", t.hour, t.zone))
		d.Field("source", axi.Tilde(t.job.Source))
		d.Field("copies", t.job.Dest())
		d.Field("keep_days", t.job.Keep)
		_, err = io.WriteString(out, d.String())
	case "run":
		err = t.locked(func(dir string, s state) error { return t.copy(out, dir, s, true) })
	case "tick":
		// The flag parser also takes -dry-run and --dry-run=true. A near miss
		// must not be read as either kind of tick.
		dryRun := slices.Equal(args, []string{"tick", "--dry-run"})
		if !dryRun && !slices.Equal(args, []string{"tick"}) {
			return axi.Fail(out, axi.Usagef("tick takes nothing but --dry-run, spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		err = t.tick(out, dryRun)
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

// unusable tells of settings the launch job cannot work with, once a day.
func unusable(w world, why error) error {
	return timer{world: w}.locked(func(dir string, s state) error {
		now := w.now()
		day := backup.Date(now, time.Local)
		if s.Told == day {
			return nil
		}
		if err := w.notify("The daily copy cannot start: " + why.Error()); err != nil {
			return err
		}
		s.Told = day
		return s.save(dir)
	})
}

var errBusy = errors.New("another copy is running")

// locked runs do with the state, one copy at a time.
func (t timer) locked(do func(dir string, s state) error) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	// Closing it releases the lock.
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errBusy
	}
	if err != nil {
		return err
	}
	s, err := loadState(dir)
	if err != nil {
		return err
	}
	return do(dir, s)
}

// due says why tick would not copy now, or "" when it would.
func (t timer) due(s state) string {
	now := t.now().In(t.zone)
	y, m, d := now.Date()
	switch {
	case now.Before(time.Date(y, m, d, t.hour, 0, 0, 0, t.zone)):
		return fmt.Sprintf("nothing is due before %d:00 %s", t.hour, t.zone)
	case s.Done == backup.Date(now, t.zone):
		return "today's copy is made"
	}
	if failed, err := time.Parse(time.RFC3339, s.Failed); err == nil && now.Sub(failed) < retryAfter {
		return "the last try failed; the next is at " + failed.Add(retryAfter).In(t.zone).Format("15:04")
	}
	return ""
}

func (t timer) tick(out io.Writer, dryRun bool) error {
	say := func(line string) { fmt.Fprintln(out, t.now().Format(time.RFC3339), line) }
	if dryRun {
		dir, err := stateDir()
		if err != nil {
			return err
		}
		s, err := loadState(dir)
		if err != nil {
			return err
		}
		if why := t.due(s); why != "" {
			say(why)
		} else {
			say("would copy the record to " + t.job.Dest())
		}
		return nil
	}
	err := t.locked(func(dir string, s state) error {
		if t.due(s) != "" {
			return nil
		}
		return t.copy(out, dir, s, false)
	})
	if errors.Is(err, errBusy) {
		say(err.Error())
		return nil
	}
	return err
}

// copy makes today's copy and records how it went. asked is a person running it,
// who is notified of every failure; the launch job's is told once a day.
func (t timer) copy(out io.Writer, dir string, s state, asked bool) error {
	now := t.now()
	day := backup.Date(now, t.zone)
	c, err := t.job.Run(day)
	// A copy that has its day's name is made, even when dropping old ones failed.
	if c.Path != "" {
		s.Done, s.At = day, now.Format(time.RFC3339)
	}
	if err == nil {
		s.Failed, s.Why = "", ""
	} else {
		s.Failed, s.Why = now.Format(time.RFC3339), err.Error()
		if asked || s.Told != day {
			if told := t.notify("The daily copy failed: " + err.Error()); told != nil {
				err = errors.Join(err, told)
			} else {
				s.Told = day
			}
		}
	}
	if saved := s.save(dir); saved != nil {
		err = errors.Join(err, saved)
	}
	if err != nil {
		return err
	}
	var rows int64
	for _, tables := range c.Rows {
		for _, n := range tables {
			rows += n
		}
	}
	var d toon.Doc
	d.Field("copied", c.Path)
	d.Field("rows", rows)
	d.Field("files", c.Files)
	d.Field("checked", "integrity and row counts")
	if len(c.Pruned) > 0 {
		d.List("dropped", c.Pruned...)
	}
	_, err = io.WriteString(out, d.String())
	return err
}
