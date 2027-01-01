// Package health is the read-only health check of the fleet tools on one Mac:
// whether each configured timer's launch agent is loaded, its last exit and its
// last successful run against its schedule, a refused GitHub sign-in, an ended
// Apple web session as the stores timer saved it, ft-axi crash reports since the
// last install, unread low-space notices, and each nightly job's result. Its
// timer posts one Mac notification per change and says when a fault clears.
package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	stdmaps "maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/cleanup"
	"github.com/kayis-rahman/ft-axi/internal/nightly"
	"github.com/kayis-rahman/ft-axi/internal/privacy"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
)

// The launch agents of the timers this check watches.
const (
	CacheLabel   = "com.fleet-tools.cache-trim"
	NightlyLabel = nightly.Label
	StoresLabel  = "com.fleet-tools.stores-timer"
	TestlabLabel = testlab.Label
	PrivacyLabel = privacy.Label
	UpdateLabel  = "com.fleet-tools.update-timer"
	BackupLabel  = "com.fleet-tools.backup-timer"
	// HealthLabel is this check's own timer, loaded by `ft-axi health install`.
	HealthLabel = "com.fleet-tools.health-timer"
)

const (
	cacheLog   = "fm-cache.log"
	nightlyLog = "fm-nightly-timer.log"
	storesLog  = "fm-stores-timer.log"
	testlabLog = "fm-testlab-timer.log"
	updateLog  = "ft-axi-update.log"
	backupLog  = "ft-backup-timer.log"
)

// Deps lets a test stand in for the computer. A nil function means the real one.
type Deps struct {
	// Launchctl returns `launchctl print` output and whether the agent is loaded.
	Launchctl func(label string) (string, bool)
	// GitHubCheck reports the existing gh sign-in state, read-only. It never signs in.
	GitHubCheck func(context.Context) GitHubResult
	// Notify posts one Mac notification.
	Notify func(string) error
	// NightlyResults reads each nightly job's conclusion. Nil uses the real
	// read, which only sends GET. It never starts, reruns or uploads a workflow.
	NightlyResults func(context.Context, time.Time, *settings.Nightly) ([]nightly.JobResult, error)
}

// GitHubResult is the state of the gh sign-in.
type GitHubResult struct {
	State  string // "ok", "refused" or "unknown"
	Detail string
}

// AppleResult is the Apple web session as the stores timer last saved it.
type AppleResult struct {
	State   string // "ok", "ended" or "unknown"
	Detail  string
	Apps    []string
	SavedAt string
}

// Crash is one ft-axi crash report newer than the installed program.
type Crash struct {
	File string
	At   time.Time
}

// LowSpace is one notice `ft-axi cache notice` has not printed yet.
type LowSpace struct {
	At   time.Time
	Task string
	Text string
}

// Timer is one timer's health row.
type Timer struct {
	Name        string
	Label       string
	Loaded      bool
	LastExit    *int
	LastSuccess time.Time
	Due         string
	State       string
	Detail      string
}

// Fault is one thing the owner should be told of. Key is stable across checks
// of the same fault, so a repeat check does not tell it again.
type Fault struct {
	Key   string
	Kind  string
	Timer string
	Text  string
}

// Report is one complete health check.
type Report struct {
	At          time.Time
	Timers      []Timer
	GitHub      GitHubResult
	Apple       AppleResult
	Crashes     []Crash
	InstalledAt time.Time
	LowSpace    []LowSpace
	Faults      []Fault
	NightlyJobs []nightly.JobResult
	NightlyRead string
}

var lastExitLine = regexp.MustCompile(`(?m)^[ \t]*last exit code = (-?[0-9]+)[ \t]*$`)

// ParseLastExit reads launchctl print's last exit code, nil when it has none.
func ParseLastExit(listing string) *int {
	m := lastExitLine.FindStringSubmatch(listing)
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	return &n
}

func defaultLaunchctl(label string) (string, bool) {
	out, err := exec.Command("launchctl", "print", fmt.Sprintf("gui/%d/%s", os.Getuid(), label)).Output()
	return string(out), err == nil
}

func homeDir() (string, error) { return os.UserHomeDir() }

// cacheTimer checks the hourly cache timer. Its trim writes to the log on every
// run, so the log's time is its last success.
func cacheTimer(now time.Time, home string, errCfg error, launch func(string) (string, bool)) (Timer, []Fault) {
	return timerCheck(now, home, "cache", CacheLabel, errCfg, launch, cacheLastSuccess,
		func(now time.Time) (time.Time, string) {
			return now.Add(-2 * time.Hour), "hourly"
		}, true)
}

func cacheLastSuccess(home string) (time.Time, error) {
	f, err := os.Stat(filepath.Join(home, "Library", "Logs", cacheLog))
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return f.ModTime(), nil
}

// nightlyTimer checks the nightly timer against its daily due hour and 5:00
// latest completion hour. Its state keeps only the current day; when today is
// incomplete the log's done lines say when every job last finished.
func nightlyTimer(now time.Time, home string, cfg *settings.Nightly, errCfg error, launch func(string) (string, bool)) (Timer, []Fault) {
	var zone *time.Location = time.UTC
	if errCfg == nil && cfg != nil {
		var zerr error
		zone, zerr = time.LoadLocation(cfg.TimeZone)
		if zerr != nil {
			errCfg = fmt.Errorf("nightly time_zone %q: %w", cfg.TimeZone, zerr)
		}
	}
	if errCfg != nil || cfg == nil {
		return timerCheck(now, home, "nightly", NightlyLabel, firstErr(errCfg, errors.New("nightly settings are missing")), launch,
			func(string) (time.Time, error) { return time.Time{}, nil },
			func(time.Time) (time.Time, string) { return time.Time{}, "daily at 04:00" }, false)
	}
	jobs := cfg.Jobs
	return timerCheck(now, home, "nightly", NightlyLabel, nil, launch,
		func(home string) (time.Time, error) { return nightlyLastSuccess(home, jobs) },
		func(now time.Time) (time.Time, string) {
			return dailyRequired(now, zone, nightly.DueHour, 0, time.Hour), fmt.Sprintf("daily at %02d:00 %s", nightly.DueHour, zone)
		}, true)
}

type nightlyState struct {
	Date    string                       `json:"date"`
	Done    map[string]string            `json:"done"`
	Results map[string]nightly.JobResult `json:"results"`
}

func readNightly(ctx context.Context, d Deps, now time.Time, cfg *settings.Nightly) ([]nightly.JobResult, error) {
	if d.NightlyResults != nil {
		return d.NightlyResults(ctx, now, cfg)
	}
	sch, err := nightly.NewSchedule(cfg)
	if err != nil {
		return nil, err
	}
	return (&nightly.Timer{Schedule: sch, GitHub: testlab.NewClient()}).Results(ctx, now)
}

func nightlyFaults(rows []nightly.JobResult) []Fault {
	var out []Fault
	for _, r := range nightly.Faults(rows) {
		key := fmt.Sprintf("nightly:%s %s:%s", r.Repo, r.Workflow, r.Result)
		if r.RunID != 0 {
			key = fmt.Sprintf("nightly-run:%d", r.RunID)
		}
		word := r.Result
		if word == "no_runner" {
			word = "had no runner"
		}
		text := fmt.Sprintf("Nightly %s %s %s", r.Repo, r.Workflow, word)
		if r.Step != "" {
			text += " at " + r.Step
		}
		if r.Error != "" {
			text += ": " + r.Error
		}
		text += "."
		out = append(out, Fault{Key: key, Kind: "nightly", Timer: "nightly", Text: text})
	}
	return out
}

func nightlyLastSuccess(home string, jobs []settings.Job) (time.Time, error) {
	path := filepath.Join(home, "Library", "Application Support", "fm-nightly-timer", "state.json")
	info, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, err
	}
	if err == nil {
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return time.Time{}, rerr
		}
		var st nightlyState
		if uerr := json.Unmarshal(raw, &st); uerr != nil {
			return time.Time{}, fmt.Errorf("%s: %w", path, uerr)
		}
		// A job counts as finished only when its stored result passed or was
		// skipped. A run that merely started is not a success.
		if len(st.Results) > 0 {
			all := len(jobs) > 0
			for _, j := range jobs {
				r := st.Results[j.Repo+" "+j.Workflow].Result
				if r != "passed" && r != "skipped" {
					all = false
					break
				}
			}
			if all {
				return info.ModTime(), nil
			}
		}
	}
	// The state resets at the due hour and may already have dropped yesterday's
	// done jobs. The log's last done line for each job still says when it last
	// completed.
	latest, err := nightlyDoneFromLog(filepath.Join(home, "Library", "Logs", nightlyLog), jobs)
	if err != nil {
		return time.Time{}, err
	}
	if !latest.IsZero() {
		return latest, nil
	}
	if err == nil && len(jobs) == 0 && info != nil {
		return info.ModTime(), nil
	}
	return time.Time{}, nil
}

func nightlyDoneFromLog(path string, jobs []settings.Job) (time.Time, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	byJob := map[string]time.Time{}
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		at, err := time.Parse(time.RFC3339, fields[0])
		if err != nil {
			continue
		}
		// A job line reads "repo workflow.yml: done: ...".
		rest := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		done := strings.Index(rest, ": done:")
		if done < 0 {
			continue
		}
		name := strings.TrimSpace(rest[:done])
		if at.After(byJob[name]) {
			byJob[name] = at
		}
	}
	var last time.Time
	for _, j := range jobs {
		at := byJob[j.Repo+" "+j.Workflow]
		if at.IsZero() {
			return time.Time{}, nil
		}
		if last.IsZero() || at.Before(last) {
			last = at
		}
	}
	return last, nil
}

// storesTimer checks the stores timer against its daily due hour. Success is a
// saved snapshot with at least one listing read, so an all-unread snapshot is
// not a success. Its snapshot also carries the last Apple web session result.
func storesTimer(now time.Time, home string, cfg *settings.Stores, errCfg error, launch func(string) (string, bool)) (Timer, []Fault, AppleResult, *storesSnapshot) {
	snap, snapErr := readStoresSnapshot(home)
	if errCfg == nil && (cfg == nil || cfg.TimeZone == "") {
		errCfg = errors.New("stores timer needs stores time_zone")
	}
	var zone *time.Location
	if errCfg == nil {
		var zerr error
		zone, zerr = time.LoadLocation(cfg.TimeZone)
		if zerr != nil {
			errCfg = fmt.Errorf("stores time_zone %q: %w", cfg.TimeZone, zerr)
		}
	}
	apple := appleFromSnapshot(snap, snapErr, cfg != nil || snap != nil)
	if errCfg != nil || cfg == nil || zone == nil {
		t, f := timerCheck(now, home, "stores", StoresLabel, firstErr(errCfg, snapErr, errors.New("stores settings are missing")), launch,
			func(string) (time.Time, error) { return time.Time{}, nil },
			func(time.Time) (time.Time, string) { return time.Time{}, "daily at 07:00" }, false)
		return t, f, apple, snap
	}
	t, f := timerCheck(now, home, "stores", StoresLabel, nil, launch,
		func(home string) (time.Time, error) { return storesLastSuccess(home, snap, snapErr) },
		func(now time.Time) (time.Time, string) {
			return dailyRequired(now, zone, 7, 0, time.Hour), fmt.Sprintf("daily at 07:00 %s", zone)
		}, true)
	return t, f, apple, snap
}

type storesSnapshot struct {
	SavedAt string `json:"saved_at"`
	Stores  []struct {
		App     string `json:"app"`
		State   string `json:"state"`
		Sources []struct {
			Source string `json:"source"`
			State  string `json:"state"`
			Why    string `json:"why"`
		} `json:"sources"`
	} `json:"stores"`
}

func storesSnapshotPath(home string) string {
	return filepath.Join(home, "Library", "Application Support", "fm-stores", "snapshot.json")
}

func readSnapshot(path string) (*storesSnapshot, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s storesSnapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, nil
}

func readStoresSnapshot(home string) (*storesSnapshot, error) {
	return readSnapshot(storesSnapshotPath(home))
}

func snapshotSuccess(s *storesSnapshot) (time.Time, bool) {
	if s == nil || s.SavedAt == "" {
		return time.Time{}, false
	}
	any := false
	for _, l := range s.Stores {
		if l.State == "read" {
			any = true
			break
		}
	}
	if !any {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, s.SavedAt)
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}

func storesLastSuccess(home string, snap *storesSnapshot, snapErr error) (time.Time, error) {
	if snapErr != nil {
		return time.Time{}, snapErr
	}
	if at, ok := snapshotSuccess(snap); ok {
		return at, nil
	}
	// The latest snapshot may be all unread today; the previous day's saved
	// snapshot is then the last success.
	dir := filepath.Join(home, "Library", "Application Support", "fm-stores", "history")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, err
	}
	var latest time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		s, rerr := readSnapshot(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		if at, ok := snapshotSuccess(s); ok && at.After(latest) {
			latest = at
		}
	}
	if !latest.IsZero() {
		return latest, nil
	}
	if snap == nil {
		// The stores timer writes only to its log when no snapshot exists.
		return logLastTimestamp(filepath.Join(home, "Library", "Logs", storesLog), func(fields []string, line string) bool {
			return len(fields) >= 2 && fields[1] == "saved"
		})
	}
	return time.Time{}, nil
}

func appleFromSnapshot(snap *storesSnapshot, snapErr error, relevant bool) AppleResult {
	if !relevant {
		return AppleResult{State: "unknown", Detail: "no stores section"}
	}
	if snapErr != nil {
		return AppleResult{State: "unknown", Detail: "stores snapshot unreadable: " + snapErr.Error()}
	}
	if snap == nil {
		return AppleResult{State: "unknown", Detail: "no saved stores snapshot"}
	}
	var apps []string
	for _, l := range snap.Stores {
		for _, src := range l.Sources {
			if src.Source == "app review" && src.State == "unread" && strings.Contains(src.Why, "Apple web session has ended") {
				if !slices.Contains(apps, l.App) {
					apps = append(apps, l.App)
				}
			}
		}
	}
	if len(apps) > 0 {
		return AppleResult{State: "ended", Detail: "the Apple web session has ended for " + strings.Join(apps, ", "), Apps: apps, SavedAt: snap.SavedAt}
	}
	return AppleResult{State: "ok", SavedAt: snap.SavedAt}
}

// testlabTimer checks the Test Lab timer. It keeps no state file: its log's
// timestamped lines are the only record of its last success.
func testlabTimer(now time.Time, home string, errCfg error, launch func(string) (string, bool)) (Timer, []Fault) {
	return timerCheck(now, home, "testlab", TestlabLabel, errCfg, launch,
		func(home string) (time.Time, error) {
			return logLastTimestamp(filepath.Join(home, "Library", "Logs", testlabLog), func(fields []string, line string) bool {
				if len(fields) < 3 {
					return false
				}
				action := fields[len(fields)-1]
				return action == "dispatched" || action == "already-run"
			})
		},
		func(now time.Time) (time.Time, string) {
			return dailyRequired(now, time.UTC, testlab.StartHour, testlab.StartMinute, time.Hour), fmt.Sprintf("daily at %02d:%02d UTC", testlab.StartHour, testlab.StartMinute)
		}, true)
}

// updateTimer checks the self-update timer. It has no settings section: it is
// always present, configured by its state file or loaded agent. Ticks that find
// nothing to do log nothing, so its table row says its last action and only a
// failed install or a failed launch exit is a fault.
func updateTimer(now time.Time, home string, launch func(string) (string, bool)) (Timer, []Fault) {
	listing, loaded := launch(UpdateLabel)
	exit := ParseLastExit(listing)
	st, stErr := loadUpdateState(home)
	last, detail := updateLastSuccess(home, st)
	t := Timer{Name: "update", Label: UpdateLabel, Loaded: loaded, LastExit: exit, LastSuccess: last, Due: "every 10 minutes", Detail: detail}
	var faults []Fault
	switch {
	case !loaded:
		t.State = "not loaded"
		if t.Detail == "" {
			t.Detail = DetailNotLoaded(UpdateLabel)
		} else {
			t.Detail = DetailNotLoaded(UpdateLabel) + "; " + t.Detail
		}
		faults = append(faults, Fault{Key: "timer:update:unloaded", Kind: "timer", Timer: "update", Text: "The update timer is not loaded (" + UpdateLabel + ")."})
		return t, faults
	case exit != nil && *exit != 0:
		t.State = "last exit " + strconv.Itoa(*exit)
		faults = append(faults, Fault{Key: "timer:update:exit", Kind: "timer", Timer: "update", Text: fmt.Sprintf("The update timer last exited with code %d.", *exit)})
	case stErr != nil:
		t.State = "state unreadable"
		faults = append(faults, Fault{Key: "timer:update:state", Kind: "timer", Timer: "update", Text: "The update timer's state could not be read: " + stErr.Error()})
	case st.Failed != "":
		t.State = "install failed"
		text := "The update timer's last install failed"
		if st.Said != "" {
			text += ": " + st.Said
		}
		text += "."
		faults = append(faults, Fault{Key: "timer:update:failed", Kind: "timer", Timer: "update", Text: text})
	default:
		t.State = "ok"
	}
	return t, faults
}

type updateState struct {
	Checkout string    `json:"checkout,omitempty"`
	Said     string    `json:"said,omitempty"`
	Failed   string    `json:"failed,omitempty"`
	FailedAt time.Time `json:"failed_at,omitzero"`
}

func loadUpdateState(home string) (updateState, error) {
	var s updateState
	path := filepath.Join(home, ".local", "state", "ft-axi", "self-update.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return updateState{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func updateLastSuccess(home string, st updateState) (time.Time, string) {
	at, err := logLastTimestamp(filepath.Join(home, "Library", "Logs", updateLog), func(fields []string, line string) bool {
		return len(fields) >= 2 && fields[1] != "error:"
	})
	if err == nil && !at.IsZero() {
		detail := ""
		if st.Said != "" {
			detail = "last action: " + st.Said
		}
		return at, detail
	}
	if st.Said != "" {
		if info, serr := os.Stat(filepath.Join(home, ".local", "state", "ft-axi", "self-update.json")); serr == nil {
			return info.ModTime(), "last action: " + st.Said
		}
		return time.Time{}, "last action: " + st.Said
	}
	return time.Time{}, ""
}

// backupTimer checks the daily record-copy timer against its configured hour.
func backupTimer(now time.Time, home string, cfg *settings.Backup, errCfg error, launch func(string) (string, bool)) (Timer, []Fault) {
	var zone *time.Location
	if errCfg == nil && cfg != nil {
		var zerr error
		zone, zerr = time.LoadLocation(cfg.TimeZone)
		if zerr != nil {
			errCfg = fmt.Errorf("backup time_zone %q: %w", cfg.TimeZone, zerr)
		}
	}
	if errCfg != nil || cfg == nil || zone == nil {
		return timerCheck(now, home, "backup", BackupLabel, firstErr(errCfg, errors.New("backup settings are missing")), launch,
			func(string) (time.Time, error) { return time.Time{}, nil },
			func(time.Time) (time.Time, string) { return time.Time{}, "daily" }, true)
	}
	return timerCheck(now, home, "backup", BackupLabel, nil, launch, backupLastSuccess,
		func(now time.Time) (time.Time, string) {
			return dailyRequired(now, zone, *cfg.Hour, 0, time.Hour), fmt.Sprintf("daily at %02d:00 %s", *cfg.Hour, zone)
		}, true)
}

type backupState struct {
	Done   string `json:"done,omitempty"`
	At     string `json:"at,omitempty"`
	Failed string `json:"failed,omitempty"`
	Why    string `json:"why,omitempty"`
	Told   string `json:"told,omitempty"`
}

func backupLastSuccess(home string) (time.Time, error) {
	path := filepath.Join(home, "Library", "Application Support", "ft-backup-timer", "state.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		// A copy writes to the log too; its time is the last success.
		f, serr := os.Stat(filepath.Join(home, "Library", "Logs", backupLog))
		if errors.Is(serr, fs.ErrNotExist) {
			return time.Time{}, nil
		}
		if serr != nil {
			return time.Time{}, serr
		}
		return f.ModTime(), nil
	}
	if err != nil {
		return time.Time{}, err
	}
	var s backupState
	if err := json.Unmarshal(raw, &s); err != nil {
		return time.Time{}, fmt.Errorf("%s: %w", path, err)
	}
	if s.At == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339, s.At)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: at %q: %w", path, s.At, err)
	}
	return at, nil
}

// privacyTimer checks the privacy text timer, and repeats what it is waiting
// on the owner for: a live page that stays wrong, and a pull request left a day.
func privacyTimer(now time.Time, home string, errCfg error, launch func(string) (string, bool)) (Timer, []Fault) {
	state, stateErr := privacy.LoadState(filepath.Join(home, "Library", "Application Support", privacy.Name))
	t, faults := timerCheck(now, home, "privacy", PrivacyLabel, errCfg, launch,
		func(string) (time.Time, error) { return state.LastSuccess, stateErr },
		func(now time.Time) (time.Time, string) { return now.Add(-2 * time.Hour), "every 15 minutes" }, true)
	for _, page := range slices.Sorted(stdmaps.Keys(state.Apps)) {
		if c := state.Apps[page]; c.Failed != "" {
			faults = append(faults, Fault{Key: "privacy-live:" + page + ":" + c.Blob, Kind: "privacy", Timer: "privacy",
				Text: "The live privacy page of " + page + " does not show the published text."})
		}
	}
	for _, page := range slices.Sorted(stdmaps.Keys(state.Pulls)) {
		if p := state.Pulls[page]; p.Number != 0 && now.Sub(p.Since) >= 24*time.Hour {
			faults = append(faults, Fault{Key: "privacy-pr:" + strconv.Itoa(p.Number), Kind: "privacy", Timer: "privacy",
				Text: "The privacy pull request of " + page + " has waited a day for a merge: " + p.URL})
		}
	}
	return t, faults
}

// timerCheck fills one timer's row and its faults from the common launchd and
// stale-success rules.
func timerCheck(now time.Time, home, name, label string, errCfg error, launch func(string) (string, bool),
	lastSuccessFn func(home string) (time.Time, error), dueFn func(now time.Time) (time.Time, string), staleCheck bool) (Timer, []Fault) {
	listing, loaded := launch(label)
	exit := ParseLastExit(listing)
	t := Timer{Name: name, Label: label, Loaded: loaded, LastExit: exit}
	due, dueLabel := dueFn(now)
	if !due.IsZero() {
		t.Due = due.UTC().Format(time.RFC3339)
	} else {
		t.Due = dueLabel
	}
	var faults []Fault
	at, lastErr := lastSuccessFn(home)
	if lastErr == nil && !at.IsZero() {
		t.LastSuccess = at
	}
	switch {
	case errCfg != nil:
		t.State = "settings error"
		t.Detail = errCfg.Error()
		faults = append(faults, Fault{Key: "timer:" + name + ":settings", Kind: "timer", Timer: name,
			Text: fmt.Sprintf("The %s timer's settings are unusable: %v.", name, errCfg)})
		return t, faults
	case !loaded:
		t.State = "not loaded"
		t.Detail = DetailNotLoaded(label)
		faults = append(faults, Fault{Key: "timer:" + name + ":unloaded", Kind: "timer", Timer: name,
			Text: fmt.Sprintf("The %s timer is not loaded (%s).", name, label)})
		return t, faults
	}
	if lastErr != nil {
		t.State = "state unreadable"
		t.Detail = lastErr.Error()
		faults = append(faults, Fault{Key: "timer:" + name + ":state", Kind: "timer", Timer: name,
			Text: fmt.Sprintf("The %s timer's state could not be read: %v.", name, lastErr)})
	}
	if exit != nil && *exit != 0 {
		faults = append(faults, Fault{Key: "timer:" + name + ":exit", Kind: "timer", Timer: name,
			Text: fmt.Sprintf("The %s timer last exited with code %d.", name, *exit)})
	}
	late := false
	if staleCheck && lastErr == nil && !due.IsZero() && (at.IsZero() || at.Before(due)) {
		late = true
		last := "no success recorded"
		if !at.IsZero() {
			last = "last success " + at.UTC().Format(time.RFC3339)
		}
		faults = append(faults, Fault{Key: "timer:" + name + ":late", Kind: "timer", Timer: name,
			Text: fmt.Sprintf("The %s timer's %s is late; due by %s.", name, last, due.UTC().Format(time.RFC3339))})
	}
	switch {
	case exit != nil && *exit != 0:
		t.State = "last exit " + strconv.Itoa(*exit)
		if late {
			t.Detail = "last success is late"
		}
	case late:
		t.State = "late success"
		if at.IsZero() {
			t.Detail = "no successful run recorded"
		} else {
			t.Detail = "last success " + at.UTC().Format(time.RFC3339) + " is before " + due.UTC().Format(time.RFC3339)
		}
	default:
		t.State = "ok"
	}
	return t, faults
}

func DetailNotLoaded(label string) string { return label + " is not loaded" }

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// dailyRequired returns the most recent due moment that must have a success
// behind it at now. During the grace after today's due, yesterday's due is
// still enough.
func dailyRequired(now time.Time, zone *time.Location, hour, minute int, grace time.Duration) time.Time {
	n := now.In(zone)
	y, m, d := n.Date()
	due := time.Date(y, m, d, hour, minute, 0, 0, zone)
	if n.Before(due.Add(grace)) {
		return due.AddDate(0, 0, -1)
	}
	return due
}

// logLastTimestamp returns the latest RFC 3339 timestamp at the start of a log
// line whose fields satisfy want.
func logLastTimestamp(path string, want func(fields []string, line string) bool) (time.Time, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		at, err := time.Parse(time.RFC3339, fields[0])
		if err != nil {
			continue
		}
		if want(fields, line) && at.After(last) {
			last = at
		}
	}
	return last, nil
}

// Check reads everything on this Mac and changes nothing.
func Check(ctx context.Context, d Deps, now time.Time) (Report, error) {
	home, err := homeDir()
	if err != nil {
		return Report{}, err
	}
	launch := d.Launchctl
	if launch == nil {
		launch = defaultLaunchctl
	}
	s, err := settings.Load()
	if err != nil {
		return Report{}, err
	}
	r := Report{At: now.UTC()}
	var faults []Fault

	if s.Cache != nil {
		_, cfgErr := settings.LoadCache()
		t, f := cacheTimer(now, home, cfgErr, launch)
		r.Timers = append(r.Timers, t)
		faults = append(faults, f...)
	}
	if s.Nightly != nil {
		cfg, cfgErr := settings.LoadNightly()
		t, f := nightlyTimer(now, home, cfg, cfgErr, launch)
		r.Timers = append(r.Timers, t)
		faults = append(faults, f...)
		if cfgErr == nil && cfg != nil {
			rows, readErr := readNightly(ctx, d, now, cfg)
			r.NightlyJobs = rows
			if readErr != nil {
				r.NightlyRead = readErr.Error()
				faults = append(faults, Fault{Key: "nightly:results:unread", Kind: "nightly", Timer: "nightly",
					Text: "Nightly results could not be read: " + readErr.Error() + "."})
			}
			faults = append(faults, nightlyFaults(rows)...)
		}
	}
	if s.Privacy != nil {
		_, cfgErr := settings.LoadPrivacy()
		t, f := privacyTimer(now, home, cfgErr, launch)
		r.Timers = append(r.Timers, t)
		faults = append(faults, f...)
	}
	if s.Stores != nil {
		cfg, cfgErr := settings.LoadStores()
		t, f, apple, _ := storesTimer(now, home, cfg, cfgErr, launch)
		r.Timers = append(r.Timers, t)
		faults = append(faults, f...)
		r.Apple = apple
	} else if snap, snapErr := readStoresSnapshot(home); snap != nil || snapErr != nil {
		r.Apple = appleFromSnapshot(snap, snapErr, true)
	} else {
		r.Apple = appleFromSnapshot(nil, nil, false)
	}
	if s.Testlab != nil {
		_, cfgErr := settings.LoadTestlab()
		t, f := testlabTimer(now, home, cfgErr, launch)
		r.Timers = append(r.Timers, t)
		faults = append(faults, f...)
	}
	{
		t, f := updateTimer(now, home, launch)
		r.Timers = append(r.Timers, t)
		faults = append(faults, f...)
	}
	if s.Backup != nil {
		cfg, cfgErr := settings.LoadBackup()
		t, f := backupTimer(now, home, cfg, cfgErr, launch)
		r.Timers = append(r.Timers, t)
		faults = append(faults, f...)
	}

	check := d.GitHubCheck
	if check == nil {
		check = defaultGitHubCheck
	}
	r.GitHub = check(ctx)
	if r.GitHub.State == "refused" {
		faults = append(faults, Fault{Key: "github:signin", Kind: "github-signin",
			Text: "GitHub sign-in was refused: " + r.GitHub.Detail + "."})
	}
	if r.Apple.State == "ended" {
		text := "The Apple web session has ended"
		if len(r.Apple.Apps) > 0 {
			text += " for " + strings.Join(r.Apple.Apps, ", ")
		}
		text += fmt.Sprintf(" (as the stores timer last saved it at %s). Sign in again with \"asc web auth login\".", r.Apple.SavedAt)
		faults = append(faults, Fault{Key: "apple:web-session", Kind: "apple-session", Text: text})
	}

	r.Crashes, r.InstalledAt, err = crashesSinceInstall(home)
	if err != nil {
		return Report{}, err
	}
	for _, c := range r.Crashes {
		faults = append(faults, Fault{Key: "crash:" + c.File, Kind: "crash",
			Text: fmt.Sprintf("ft-axi has a crash report since the last install: %s (%s).", c.File, c.At.UTC().Format(time.RFC3339))})
	}

	notices, err := cleanup.Pending(filepath.Join(home, ".local", "state", "ft-axi", "low-space.json"))
	if err != nil {
		return Report{}, err
	}
	for _, n := range notices {
		r.LowSpace = append(r.LowSpace, LowSpace{At: n.Time, Task: n.Task, Text: n.Text})
		key := fmt.Sprintf("low-space:%d:%s", n.Time.UnixNano(), n.Task)
		text := "Unread low-space notice: " + n.Text
		if n.Task != "" {
			text = "Unread size notice: " + n.Text
		}
		faults = append(faults, Fault{Key: key, Kind: "low-space", Text: text})
	}
	r.Faults = faults
	return r, nil
}

// defaultGitHubCheck runs only the read-only gh-axi user API call. It never
// signs in or stores its output.
func defaultGitHubCheck(ctx context.Context) GitHubResult {
	name := "gh-axi"
	if p, err := exec.LookPath(name); err == nil {
		name = p
	} else {
		for _, p := range []string{"/opt/homebrew/bin/gh-axi", "/usr/local/bin/gh-axi"} {
			if _, err := os.Stat(p); err == nil {
				name = p
				break
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, "api", "user", "--full", "--jq", ".login").CombinedOutput()
	return githubFromGHAxi(out, err)
}

func githubFromGHAxi(out []byte, err error) GitHubResult {
	if err == nil {
		return GitHubResult{State: "ok"}
	}
	text := strings.TrimSpace(string(out))
	low := strings.ToLower(text)
	if strings.Contains(low, "401") || strings.Contains(low, "bad credentials") || strings.Contains(low, "unauthorized") {
		return GitHubResult{State: "refused", Detail: "HTTP 401 Bad credentials"}
	}
	line, _, _ := strings.Cut(text, "\n")
	if line == "" {
		line = err.Error()
	}
	return GitHubResult{State: "unknown", Detail: line}
}

func crashesSinceInstall(home string) ([]Crash, time.Time, error) {
	installed := filepath.Join(home, ".local", "bin", "ft-axi")
	var installedAt time.Time
	if info, err := os.Stat(installed); err == nil {
		installedAt = info.ModTime()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, time.Time{}, err
	}
	dirs := []string{
		filepath.Join(home, "Library", "Logs", "DiagnosticReports"),
		filepath.Join(home, "Library", "Logs", "DiagnosticReports", "Retired"),
	}
	var crashes []Crash
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, time.Time{}, err
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasPrefix(name, "ft-axi-") || !strings.HasSuffix(name, ".ips") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			if !installedAt.IsZero() && !info.ModTime().After(installedAt) {
				continue
			}
			crashes = append(crashes, Crash{File: name, At: info.ModTime()})
		}
	}
	slices.SortFunc(crashes, func(a, b Crash) int {
		if a.At.Before(b.At) {
			return -1
		}
		if a.At.After(b.At) {
			return 1
		}
		return strings.Compare(a.File, b.File)
	})
	return crashes, installedAt, nil
}

// Tick checks and notifies once for any fault that appeared or cleared since
// the last tick. A repeat of the same faults posts nothing. With dryRun it
// neither notifies nor saves.
func Tick(ctx context.Context, d Deps, statePath string, now time.Time, dryRun bool) (Report, []Fault, []Fault, error) {
	r, err := Check(ctx, d, now)
	if err != nil {
		return Report{}, nil, nil, err
	}
	prev, err := loadState(statePath)
	if err != nil {
		return r, nil, nil, err
	}
	cur := map[string]string{}
	for _, f := range r.Faults {
		cur[f.Key] = f.Text
	}
	var added, cleared []Fault
	seen := map[string]bool{}
	for _, f := range r.Faults {
		if _, had := prev.Faults[f.Key]; !had {
			added = append(added, f)
		}
		seen[f.Key] = true
	}
	keys := make([]string, 0, len(prev.Faults))
	for k := range prev.Faults {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		cleared = append(cleared, Fault{Key: k, Text: prev.Faults[k]})
	}
	if dryRun {
		return r, added, cleared, nil
	}
	if len(added) > 0 || len(cleared) > 0 {
		msg := notification(added, cleared)
		notify := d.Notify
		if notify == nil {
			notify = defaultNotify
		}
		if err := notify(msg); err != nil {
			return r, added, cleared, err
		}
	}
	if !slices.Equal(maps(prev.Faults), maps(cur)) || len(added) > 0 || len(cleared) > 0 {
		if err := saveState(statePath, state{Faults: cur}); err != nil {
			return r, added, cleared, err
		}
	}
	return r, added, cleared, nil
}

type state struct {
	Faults map[string]string `json:"faults"`
}

func loadState(path string) (state, error) {
	var s state
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if s.Faults == nil {
		s.Faults = map[string]string{}
	}
	return s, nil
}

func saveState(path string, s state) error {
	if s.Faults == nil {
		s.Faults = map[string]string{}
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// maps flattens a fault map to a comparable key=value list.
func maps(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

func notification(added, cleared []Fault) string {
	var parts []string
	for _, f := range added {
		parts = append(parts, f.Text)
	}
	msg := "ft-axi health: "
	if len(parts) > 0 {
		msg += strings.Join(parts, " ")
	}
	if len(cleared) > 0 {
		if len(parts) > 0 {
			msg += " "
		}
		var old []string
		for _, f := range cleared {
			old = append(old, f.Text)
		}
		msg += "Cleared: " + strings.Join(old, " ")
	}
	return msg
}

func defaultNotify(text string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	out, err := exec.Command("/usr/bin/osascript", "-e",
		"on run argv\ndisplay notification (item 1 of argv) with title \"ft-axi health\"\nend run", text).CombinedOutput()
	if err != nil {
		return fmt.Errorf("notification failed: %w: %s", err, out)
	}
	return nil
}
