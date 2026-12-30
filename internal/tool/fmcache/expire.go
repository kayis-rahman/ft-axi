package fmcache

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
	"github.com/kayis-rahman/ft-axi/internal/cleanup"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Arguments reach the script as data, so no path is read as AppleScript.
const notifyScript = `on run argv
display notification (item 1 of argv) with title "Disk space"
end run`

// expiry is what trim does beyond the caches' caps.
type expiry struct {
	options cleanup.Options
	notices string
	notify  func(string) error
}

// expire is set by Main alone, so a test of trim cannot delete this Mac's
// folders.
var expire func(now time.Time, caches []cachetrim.Cache) (*expiry, error)

// systemExpiry reads the rules the settings file turns on; nil means none.
func systemExpiry(now time.Time, caches []cachetrim.Cache) (*expiry, error) {
	if goos != "darwin" {
		return nil, nil
	}
	set, err := settings.LoadCache()
	if err != nil {
		return nil, err
	}
	if set.BuildUnusedHours == 0 && set.TempDays == 0 && set.FreeFloorGB == 0 &&
		set.ClaudeHistoryDays == 0 && set.TaskTempWarnGB == 0 {
		return nil, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	notices, err := cleanup.NoticeFile()
	if err != nil {
		return nil, err
	}
	var drives []cleanup.Drive
	if isDir(set.WorkDrive) {
		drives = append(drives, cleanup.Drive{
			Root: set.WorkDrive,
			Temp: filepath.Join(set.WorkDrive, "tmp"),
			// A drive's top folder can be writable by an administrator only, and
			// offload/ is the owner's.
			Archive: filepath.Join(set.WorkDrive, "offload", "Archive"),
		})
	}
	if isDir(set.ToolsDrive) {
		drives = append(drives, cleanup.Drive{Root: set.ToolsDrive})
	}
	// Only where none is named: a named drive that is unplugged must not put its
	// floor on the internal disk.
	if set.WorkDrive == "" && set.ToolsDrive == "" {
		drives = append(drives, cleanup.Drive{Root: home, Internal: true})
	}
	record := cleanup.TaskRecord(home)
	var worktrees string
	if set.WorkDrive == "" && set.ToolsDrive == "" {
		worktrees = filepath.Join(filepath.Dir(record), "work", "worktrees")
	}
	options := cleanup.Options{
		Now:       now,
		Drives:    drives,
		BuildIdle: time.Duration(set.BuildUnusedHours) * time.Hour,
		TempAge:   time.Duration(set.TempDays) * 24 * time.Hour,
		Floor:     int64(set.FreeFloorGB) * cachetrim.GiB,
		Caches:    caches,
		Worktrees: worktrees,
		Finished:  func() (map[string]bool, error) { return cleanup.FinishedTasks(record) },
		Use:       cleanup.ReadUse,
		Free:      cleanup.FreeBytes,
	}
	if set.ClaudeHistoryDays > 0 {
		options.History = filepath.Join(home, ".claude", "projects")
		options.HistoryAge = time.Duration(set.ClaudeHistoryDays) * 24 * time.Hour
	}
	if set.TaskTempWarnGB > 0 {
		options.TaskTemps = filepath.Join(filepath.Dir(record), "crewmates")
		options.TempWarn = int64(set.TaskTempWarnGB) * cachetrim.GiB
		options.TaskKeys = func() (map[string]string, error) { return cleanup.TaskKeys(record) }
	}
	return &expiry{
		options: options,
		notices: notices,
		notify: func(text string) error {
			out, err := exec.Command("/usr/bin/osascript", "-e", notifyScript, text).CombinedOutput()
			if err != nil {
				return fmt.Errorf("notification failed: %v: %s", err, out)
			}
			return nil
		},
	}, nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// runExpiry deletes what is due and, when a drive ran low, tells the owner.
func runExpiry(out io.Writer, e *expiry, dryRun bool, busy func(cachetrim.Cache) (bool, error)) error {
	e.options.DryRun, e.options.Busy = dryRun, busy
	report, runErr := cleanup.Run(e.options)

	var d toon.Doc
	rows := make([][]any, 0, len(report.Removed))
	for _, it := range report.Removed {
		rows = append(rows, []any{it.Why, cachetrim.Human(it.Size), axi.Tilde(it.Path), it.Videos})
	}
	key := "expired"
	if dryRun {
		key = "would_expire"
	}
	d.Table(key, "nothing expired", []string{"why", "size", "path", "videos_archived"}, rows)
	if len(report.Large) > 0 {
		large := make([][]any, 0, len(report.Large))
		for _, l := range report.Large {
			large = append(large, []any{l.Task, cachetrim.Human(l.Size), axi.Tilde(l.Path)})
		}
		d.Table("large_task_temps", "", []string{"task", "size", "path"}, large)
	}
	if len(report.Kept) > 0 {
		d.List("kept", report.Kept...)
	}
	if len(report.Warnings) > 0 {
		d.List("warnings", report.Warnings...)
	}
	if len(rows) > 0 {
		d.Field("expired_size", cachetrim.Human(report.Freed()))
	}
	if report.Low {
		d.Field("low_space", cachetrim.Human(report.Free)+" free")
	}
	if _, err := io.WriteString(out, d.String()); err != nil {
		return err
	}
	if dryRun {
		return runErr
	}
	text, err := cleanup.Record(e.notices, report, e.options.Floor, e.options.Now)
	if text != "" {
		err = errors.Join(err, e.notify(text))
	}
	warnings, warnErr := cleanup.RecordLarge(e.notices, report, e.options.TempWarn, e.options.Now)
	for _, w := range warnings {
		err = errors.Join(err, e.notify(w))
	}
	return errors.Join(runErr, err, warnErr)
}

// notice prints the disk space notices not printed before.
func notice(out io.Writer, file string) error {
	list, err := cleanup.Untold(file)
	if err != nil {
		return err
	}
	var d toon.Doc
	rows := make([][]any, 0, len(list))
	for _, n := range list {
		rows = append(rows, []any{n.Time.Format(time.RFC3339), n.Text})
	}
	d.Table("notices", "0 new disk space notices", []string{"time", "text"}, rows)
	_, err = io.WriteString(out, d.String())
	return err
}
