package fthealth

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/health"
	"github.com/kayis-rahman/ft-axi/internal/nightly"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// Intent (health plan): `ft-axi health check` prints the timer list and the
// unloaded backup timer fault, and exits 1 on a fault.
func TestCheckPrintsListAndExitsOneOnFault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hour := 5
	settingstest.Write(t, home, settings.Settings{Backup: &settings.Backup{
		Source: "~/Library/Application Support/example", Drive: "/Volumes/Extra", Folder: "Backups/example",
		KeepDays: 7, Hour: &hour, TimeZone: "Europe/Dublin",
	}})
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	env := runtimeEnv{
		deps: health.Deps{
			Launchctl: launching(map[string]int{health.UpdateLabel: 0}),
			GitHubCheck: func(context.Context) health.GitHubResult {
				return health.GitHubResult{State: "ok"}
			},
		},
		now:       func() time.Time { return now },
		statePath: func() (string, error) { return filepath.Join(home, "health.json"), nil },
	}
	var out bytes.Buffer
	code := runWith([]string{"check"}, &out, env)
	if code != 1 {
		t.Fatalf("check exited %d, want 1; output:\n%s", code, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"checked_at: \"2026-12-31T12:00:00Z\"",
		"github_signin:\n  state: ok",
		"timer:backup:unloaded",
		"backup timer is not loaded",
		"backup",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("check output missing %q:\n%s", want, got)
		}
	}
}

// Intent (health plan): the timer posts one notification per change, a repeat
// tick stays silent and changes nothing, and `--dry-run` writes and notifies
// nothing. A near miss of the flag is refused instead of posting.
func TestTickNotifiesOnceAndDryRunWritesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hour := 5
	settingstest.Write(t, home, settings.Settings{Backup: &settings.Backup{
		Source: "~/Library/Application Support/example", Drive: "/Volumes/Extra", Folder: "Backups/example",
		KeepDays: 7, Hour: &hour, TimeZone: "Europe/Dublin",
	}})
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	statePath := filepath.Join(home, "state", "health.json")
	notices := 0
	env := runtimeEnv{
		deps: health.Deps{
			Launchctl: launching(map[string]int{health.UpdateLabel: 0}),
			GitHubCheck: func(context.Context) health.GitHubResult {
				return health.GitHubResult{State: "ok"}
			},
			Notify: func(string) error {
				notices++
				return nil
			},
		},
		now:       func() time.Time { return now },
		statePath: func() (string, error) { return statePath, nil },
	}

	for _, args := range [][]string{{"tick", "-dry-run"}, {"tick", "--dry-run=true"}} {
		var out bytes.Buffer
		if code := runWith(args, &out, env); code != 2 {
			t.Errorf("%v exited %d, want 2; output: %s", args, code, out.String())
		}
	}
	if notices != 0 {
		t.Fatalf("a refused command notified %d times", notices)
	}

	var out bytes.Buffer
	if code := runWith([]string{"tick", "--dry-run"}, &out, env); code != 0 {
		t.Fatalf("tick --dry-run exited %d: %s", code, out.String())
	}
	if notices != 0 || !strings.Contains(out.String(), "would notify:") {
		t.Fatalf("dry run: notices %d output %q", notices, out.String())
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote the state file (err %v)", err)
	}

	out.Reset()
	if code := runWith([]string{"tick"}, &out, env); code != 0 {
		t.Fatalf("tick exited %d: %s", code, out.String())
	}
	if notices != 1 || !strings.Contains(out.String(), "health:") {
		t.Fatalf("first tick: notices %d output %q", notices, out.String())
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("first tick did not save state: %v", err)
	}

	out.Reset()
	if code := runWith([]string{"tick"}, &out, env); code != 0 {
		t.Fatalf("repeat tick exited %d: %s", code, out.String())
	}
	if notices != 1 || out.Len() != 0 {
		t.Fatalf("repeat tick was not silent: notices %d output %q", notices, out.String())
	}
}

// Intent (health plan): the timer's launch job prints a plist that runs
// `ft-axi health tick`.
func TestPlistRunsTick(t *testing.T) {
	var out bytes.Buffer
	if code := runWith([]string{"plist"}, &out, runtimeEnv{}); code != 0 {
		t.Fatalf("plist exited %d: %s", code, out.String())
	}
	got := out.String()
	for _, want := range []string{health.HealthLabel, "tick", "ft-axi-health"} {
		if !strings.Contains(got, want) {
			t.Errorf("plist missing %q:\n%s", want, got)
		}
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

// Intent (nightly results): `ft-axi health check` prints the failed step and its first error.
func TestCheckPrintsTheFailedNightlyStep(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settings.Settings{Nightly: &settings.Nightly{
		GitHubOwner: "example", TimeZone: "Europe/Dublin",
		Jobs: []settings.Job{{Repo: "alpha", Workflow: "ci.yml"}},
	}})
	dir := filepath.Join(home, "Library", "Application Support", "fm-nightly-timer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"date":"2026-12-31","results":{"alpha ci.yml":{"workflow":"ci.yml","result":"passed"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	env := runtimeEnv{
		deps: health.Deps{
			Launchctl:   launching(map[string]int{health.UpdateLabel: 0, health.NightlyLabel: 0}),
			GitHubCheck: func(context.Context) health.GitHubResult { return health.GitHubResult{State: "ok"} },
			NightlyResults: func(context.Context, time.Time, *settings.Nightly) ([]nightly.JobResult, error) {
				return []nightly.JobResult{{Repo: "alpha", Workflow: "ci.yml", Result: "failed", Step: "Run tests", Error: "TestFoo failed", RunID: 9}}, nil
			},
		},
		now:       func() time.Time { return now },
		statePath: func() (string, error) { return filepath.Join(home, "health.json"), nil },
	}
	var out bytes.Buffer
	code := runWith([]string{"check"}, &out, env)
	if code != 1 {
		t.Fatalf("check exited %d, want 1; output:\n%s", code, out.String())
	}
	got := out.String()
	for _, want := range []string{"nightly_jobs", "alpha", "ci.yml", "failed", "Run tests", "TestFoo failed", "nightly-run:9"} {
		if !strings.Contains(got, want) {
			t.Errorf("check output missing %q:\n%s", want, got)
		}
	}
}
