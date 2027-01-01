package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/nightly"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// Intent (health plan): an unloaded backup timer whose backup section exists is
// reported, with its loaded state and unloaded fault.
func TestUnloadedBackupTimerWithBackupSection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hour := 5
	settingstest.Write(t, home, settings.Settings{Backup: &settings.Backup{
		Source: "~/Library/Application Support/example", Drive: "/Volumes/Extra", Folder: "Backups/example",
		KeepDays: 7, Hour: &hour, TimeZone: "Europe/Dublin",
	}})
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return GitHubResult{State: "ok"}
		},
	}
	r, err := Check(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	b := timerRow(t, r, "backup")
	if b.Loaded || b.State != "not loaded" {
		t.Fatalf("backup row: %+v", b)
	}
	f, ok := fault(r, "timer:backup:unloaded")
	if !ok || f.Kind != "timer" || f.Timer != "backup" || !strings.Contains(f.Text, "backup timer is not loaded") {
		t.Fatalf("backup unloaded fault: %+v (faults %+v)", f, r.Faults)
	}
}

// Intent (health plan): a GitHub sign-in refused with HTTP 401 is reported.
func TestGitHub401IsReported(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{})
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return githubFromGHAxi([]byte(`gh-axi: error: "gh: Bad credentials (HTTP 401)"`), errors.New("exit status 1"))
		},
	}
	r, err := Check(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.GitHub.State != "refused" || !strings.Contains(r.GitHub.Detail, "401") {
		t.Fatalf("github state: %+v", r.GitHub)
	}
	f, ok := fault(r, "github:signin")
	if !ok || f.Kind != "github-signin" || !strings.Contains(f.Text, "401") {
		t.Fatalf("github fault: %+v (faults %+v)", f, r.Faults)
	}
	// A successful call is not a fault.
	okResult := githubFromGHAxi([]byte("someone\n"), nil)
	if okResult.State != "ok" {
		t.Errorf("successful gh-axi parsed as %+v", okResult)
	}
}

// Intent (health plan): a timer whose launch agent is loaded and last exited 0
// but whose last success is older than its schedule is reported as late.
func TestStaleBackupSuccessIsReported(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hour := 5
	settingstest.Write(t, home, settings.Settings{Backup: &settings.Backup{
		Source: "~/Library/Application Support/example", Drive: "/Volumes/Extra", Folder: "Backups/example",
		KeepDays: 7, Hour: &hour, TimeZone: "Europe/Dublin",
	}})
	dir := filepath.Join(home, "Library", "Application Support", "ft-backup-timer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"done":"2026-12-01","at":"2026-12-01T05:05:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0, BackupLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return GitHubResult{State: "ok"}
		},
	}
	r, err := Check(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	b := timerRow(t, r, "backup")
	if !b.Loaded || b.State != "late success" {
		t.Fatalf("backup row: %+v", b)
	}
	f, ok := fault(r, "timer:backup:late")
	if !ok || !strings.Contains(f.Text, "late") {
		t.Fatalf("stale fault: %+v (faults %+v)", f, r.Faults)
	}
}

// Intent (health plan): a crash report newer than the last installed ft-axi is
// reported; an older crash report is not.
func TestCrashSinceLastInstallIsReported(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{})
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	bin := filepath.Join(home, ".local", "bin", "ft-axi")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	installedAt := now.Add(-2 * time.Hour)
	if err := os.Chtimes(bin, installedAt, installedAt); err != nil {
		t.Fatal(err)
	}
	reports := filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	if err := os.MkdirAll(reports, 0o755); err != nil {
		t.Fatal(err)
	}
	oldCrash := filepath.Join(reports, "ft-axi-2026-12-30-010000.ips")
	newCrash := filepath.Join(reports, "ft-axi-2026-12-31-100000.ips")
	other := filepath.Join(reports, "other-2026-12-31-100000.ips")
	for _, p := range []string{oldCrash, newCrash, other} {
		if err := os.WriteFile(p, []byte("crash"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(oldCrash, now.Add(-3*time.Hour), now.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newCrash, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return GitHubResult{State: "ok"}
		},
	}
	r, err := Check(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Crashes) != 1 || r.Crashes[0].File != filepath.Base(newCrash) {
		t.Fatalf("crashes: %+v", r.Crashes)
	}
	f, ok := fault(r, "crash:"+filepath.Base(newCrash))
	if !ok || f.Kind != "crash" {
		t.Fatalf("crash fault: %+v (faults %+v)", f, r.Faults)
	}
	if _, ok := fault(r, "crash:"+filepath.Base(oldCrash)); ok {
		t.Errorf("an earlier crash was reported: %+v", r.Faults)
	}
}

// Intent (health plan): the timer posts one Mac notification per change, never
// repeats an unchanged fault, and says when a fault clears.
func TestTickNotifiesOncePerChangeAndWhenCleared(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hour := 5
	settingstest.Write(t, home, settings.Settings{Backup: &settings.Backup{
		Source: "~/Library/Application Support/example", Drive: "/Volumes/Extra", Folder: "Backups/example",
		KeepDays: 7, Hour: &hour, TimeZone: "Europe/Dublin",
	}})
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	statePath := filepath.Join(home, "health.json")
	var notices []string
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return GitHubResult{State: "ok"}
		},
		Notify: func(msg string) error {
			notices = append(notices, msg)
			return nil
		},
	}
	_, added, cleared, err := Tick(context.Background(), d, statePath, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || len(cleared) != 0 || len(notices) != 1 || !strings.Contains(notices[0], "backup timer is not loaded") {
		t.Fatalf("first tick: added %+v cleared %+v notices %q", added, cleared, notices)
	}
	_, added, cleared, err = Tick(context.Background(), d, statePath, now.Add(5*time.Minute), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 0 || len(cleared) != 0 || len(notices) != 1 {
		t.Fatalf("repeat tick was not silent: added %+v cleared %+v notices %q", added, cleared, notices)
	}
	// Clear the fault: the timer is loaded and has a fresh successful copy.
	dir := filepath.Join(home, "Library", "Application Support", "ft-backup-timer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fresh := `{"done":"2026-12-31","at":"2026-12-31T12:05:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(fresh), 0o600); err != nil {
		t.Fatal(err)
	}
	d.Launchctl = launching(map[string]int{UpdateLabel: 0, BackupLabel: 0})
	_, added, cleared, err = Tick(context.Background(), d, statePath, now.Add(10*time.Minute), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 0 || len(cleared) != 1 || len(notices) != 2 || !strings.Contains(notices[1], "Cleared") {
		t.Fatalf("clear tick: added %+v cleared %+v notices %q", added, cleared, notices)
	}
}

// Intent (health plan): the Apple web session is read from the stores timer's
// saved snapshot, never by signing in.
func TestEndedAppleSessionReadFromStoresSnapshot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{Stores: &settings.Stores{
		TimeZone: "Europe/Dublin",
		Apps:     []settings.App{{Name: "Alpha", ItchURL: "https://example.itch.io/alpha"}},
	}})
	dir := filepath.Join(home, "Library", "Application Support", "fm-stores")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	snap := map[string]any{
		"saved_at": "2026-12-31T07:05:00Z",
		"stores": []any{map[string]any{
			"app": "Alpha", "state": "read", "sources": []any{map[string]any{
				"source": "app review", "state": "unread",
				"why": `the Apple web session has ended; the account's owner signs in again with "asc web auth login"`,
			}},
		}},
	}
	raw, _ := json.Marshal(snap)
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0, StoresLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return GitHubResult{State: "ok"}
		},
	}
	r, err := Check(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Apple.State != "ended" || !slices.Contains(r.Apple.Apps, "Alpha") {
		t.Fatalf("apple: %+v", r.Apple)
	}
	f, ok := fault(r, "apple:web-session")
	if !ok || !strings.Contains(f.Text, "Apple web session has ended for Alpha") {
		t.Fatalf("apple fault: %+v (faults %+v)", f, r.Faults)
	}
}

// Intent (FLT-316, covered by health): unread low-space notices are reported,
// and the read-only check leaves them unread for `cache notice`.
func TestUnreadLowSpaceNoticeReportedWithoutMarkingIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{})
	stateDir := filepath.Join(home, ".local", "state", "ft-axi")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stateDir, "low-space.json")
	raw := `[{"time":"2026-12-29T12:47:50Z","text":"Low disk space: 51.5 GB free now."}]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return GitHubResult{State: "ok"}
		},
	}
	r, err := Check(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.LowSpace) != 1 || !strings.Contains(r.LowSpace[0].Text, "Low disk space") {
		t.Fatalf("low space: %+v", r.LowSpace)
	}
	if _, ok := fault(r, "low-space:1798548470000000000:"); !ok {
		t.Fatalf("low-space fault missing: %+v", r.Faults)
	}
	// The file is unchanged and still unread.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != raw {
		t.Errorf("the read-only check changed the notice file: %s", after)
	}
}

func launching(loaded map[string]int) func(string) (string, bool) {
	return func(label string) (string, bool) {
		code, ok := loaded[label]
		if !ok {
			return "", false
		}
		return fmt.Sprintf("state = not running\nruns = 1\nlast exit code = %d\n", code), true
	}
}

func timerRow(t *testing.T, r Report, name string) Timer {
	t.Helper()
	for _, tm := range r.Timers {
		if tm.Name == name {
			return tm
		}
	}
	t.Fatalf("no timer row %q in %+v", name, r.Timers)
	return Timer{}
}

func fault(r Report, key string) (Fault, bool) {
	i := slices.IndexFunc(r.Faults, func(f Fault) bool { return f.Key == key })
	if i < 0 {
		return Fault{}, false
	}
	return r.Faults[i], true
}

// Intent (nightly results): a failed nightly, with its step and first error,
// is told once, the same way as any other health fault.
func TestNightlyFailureIsToldOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{Nightly: &settings.Nightly{
		GitHubOwner: "example", TimeZone: "Europe/Dublin",
		Jobs: []settings.Job{{Repo: "alpha", Workflow: "ci.yml"}},
	}})
	writeNightlyPassed(t, home)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	statePath := filepath.Join(home, "health.json")
	var notices []string
	d := Deps{
		Launchctl: launching(map[string]int{UpdateLabel: 0, NightlyLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult {
			return GitHubResult{State: "ok"}
		},
		Notify: func(msg string) error {
			notices = append(notices, msg)
			return nil
		},
		NightlyResults: func(context.Context, time.Time, *settings.Nightly) ([]nightly.JobResult, error) {
			return []nightly.JobResult{{Repo: "alpha", Workflow: "ci.yml", Result: "failed", Step: "Run tests", Error: "TestFoo failed", RunID: 9}}, nil
		},
	}
	r, added, _, err := Tick(context.Background(), d, statePath, now, false)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := fault(r, "nightly-run:9")
	if !ok || !strings.Contains(f.Text, "Run tests") || !strings.Contains(f.Text, "TestFoo failed") || strings.Contains(f.Text, "no runner") {
		t.Fatalf("fault %+v ok %v", f, ok)
	}
	if len(added) != 1 || len(notices) != 1 || !strings.Contains(notices[0], "TestFoo failed") {
		t.Fatalf("first tick added %+v notices %q", added, notices)
	}
	_, added, cleared, err := Tick(context.Background(), d, statePath, now.Add(5*time.Minute), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 0 || len(cleared) != 0 || len(notices) != 1 {
		t.Fatalf("repeat tick was not silent: added %+v cleared %+v notices %q", added, cleared, notices)
	}
}

// Intent (nightly results): a check no runner took is not told as a failed test.
func TestNoRunnerFaultIsNotAFailedTest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{Nightly: &settings.Nightly{
		GitHubOwner: "example", TimeZone: "Europe/Dublin",
		Jobs: []settings.Job{{Repo: "alpha", Workflow: "ci.yml"}},
	}})
	writeNightlyPassed(t, home)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	d := Deps{
		Launchctl:   launching(map[string]int{UpdateLabel: 0, NightlyLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult { return GitHubResult{State: "ok"} },
		NightlyResults: func(context.Context, time.Time, *settings.Nightly) ([]nightly.JobResult, error) {
			return []nightly.JobResult{{Repo: "alpha", Workflow: "ci.yml", Result: "no_runner", Step: "test", Error: "no runner took it (ubuntu-latest)", RunID: 5}}, nil
		},
	}
	r, err := Check(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := fault(r, "nightly-run:5")
	if !ok || !strings.Contains(f.Text, "had no runner") || strings.Contains(f.Text, "failed") {
		t.Fatalf("fault %+v ok %v", f, ok)
	}
}

// Intent (a failed job is its own fault): the timer that read every run is not
// late, from its state file or, once that has reset, from its log.
func TestNightlyTimerThatReadAFailedRunIsNotLate(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ name, result, line, want string }{
		{"state failed", "failed", "", "ok"},
		{"state no runner", "no_runner", "", "ok"},
		{"state running", "running", "", "ok"},
		{"state unread", "unread", "", "late success"},
		{"log failed", "", "failed: Run tests: TestFoo failed", "ok"},
		{"log no runner", "", "no runner took test: no runner took it (ubuntu-latest)", "ok"},
		{"log running", "", "still running", "ok"},
		{"log unread", "", "result unread: HTTP 500", "late success"},
		{"log only started", "", "started", "late success"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			settingstest.Write(t, home, settings.Settings{Nightly: &settings.Nightly{
				GitHubOwner: "example", TimeZone: "UTC", Jobs: []settings.Job{{Repo: "alpha", Workflow: "ci.yml"}},
			}})
			path := filepath.Join(home, "Library", "Logs", nightlyLog)
			body := now.Add(-7*time.Hour).Format(time.RFC3339) + " alpha ci.yml: " + c.line + "\n"
			if c.result != "" {
				path = filepath.Join(home, "Library", "Application Support", "fm-nightly-timer", "state.json")
				body = `{"results":{"alpha ci.yml":{"workflow":"ci.yml","result":"` + c.result + `"}}}`
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			r, err := Check(context.Background(), Deps{
				Launchctl:   launching(map[string]int{UpdateLabel: 0, NightlyLabel: 0}),
				GitHubCheck: func(context.Context) GitHubResult { return GitHubResult{State: "ok"} },
				NightlyResults: func(context.Context, time.Time, *settings.Nightly) ([]nightly.JobResult, error) {
					return nil, nil
				},
			}, now)
			if err != nil {
				t.Fatal(err)
			}
			if got := timerRow(t, r, "nightly").State; got != c.want {
				t.Fatalf("state %q, want %q", got, c.want)
			}
		})
	}
}

func writeNightlyPassed(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, "Library", "Application Support", "fm-nightly-timer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"date":"2026-12-31","results":{"alpha ci.yml":{"workflow":"ci.yml","result":"passed"}}}`)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Intent (the owner's ask for the privacy timer): its failure is surfaced, and
// so is a pull request the owner has not been able to see.
func TestPrivacyTimerFaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{Privacy: &settings.Privacy{
		GitHubOwner: "example", Site: settings.PrivacySite{Repo: "site", Sources: "src/sources.json", Sync: "sync"},
		Check: settings.PrivacyCheck{Repo: "tools", Dir: "kit"}, CommitName: "Bot", CommitEmail: "bot@example.com",
		Apps: []settings.PrivacyApp{{Name: "Game", Page: "game", Repo: "game"}},
	}})
	dir := filepath.Join(home, "Library", "Application Support", "ft-privacy-timer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state := `{"last_success":"2026-12-31T11:50:00Z","pulls":{"game":{"number":7,"url":"https://example.com/pull/7","since":"2026-12-30T09:00:00Z"}},
		"apps":{"game":{"blob":"1111","since":"2026-12-31T08:00:00Z","failed":"the page is behind"}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Deps{
		Launchctl:   launching(map[string]int{UpdateLabel: 0, PrivacyLabel: 0}),
		GitHubCheck: func(context.Context) GitHubResult { return GitHubResult{State: "ok"} },
	}
	r, err := Check(context.Background(), d, time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if row := timerRow(t, r, "privacy"); row.State != "ok" {
		t.Errorf("privacy row: %+v", row)
	}
	if f, ok := fault(r, "privacy-live:game:1111"); !ok || !strings.Contains(f.Text, "game") {
		t.Errorf("no live fault: %+v", r.Faults)
	}
	if f, ok := fault(r, "privacy-pr:7"); !ok || !strings.Contains(f.Text, "https://example.com/pull/7") {
		t.Errorf("no waiting fault: %+v", r.Faults)
	}
}
