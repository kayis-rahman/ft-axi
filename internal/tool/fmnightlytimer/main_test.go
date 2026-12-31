package fmnightlytimer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/nightly"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Intent: a mistyped dry-run flag never runs live.
func TestAMistypedDryRunStartsNothing(t *testing.T) {
	home := t.TempDir()
	settingstest.Write(t, home, settingstest.Example())
	t.Setenv("HOME", home)
	var requests []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	client := &testlab.Client{BaseURL: s.URL, HTTP: s.Client(), Token: func(context.Context) (string, error) { return "token", nil }}
	for _, line := range []string{
		"tick --dryrun", "tick -dry-run", "tick --dry-run=true", "tick --dry-run=false",
		"tick dry-run", "--dry-run tick", "tick --dry-run --dry-run",
	} {
		var out strings.Builder
		if code := run(strings.Fields(line), client, &out); code != 2 || !strings.HasPrefix(out.String(), "error: ") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
	// Close waits for the handlers, so requests is complete and safe to read.
	s.Close()
	if len(requests) > 0 {
		t.Errorf("requests %v, want none", requests)
	}
}

// Intent: a timer with no settings fails loudly, never runs nothing in silence.
func TestNoSettingsFailsLoudly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	for _, line := range []string{"plan", "tick", "tick --dry-run", "install"} {
		var out strings.Builder
		client := &testlab.Client{BaseURL: "http://127.0.0.1:0", HTTP: http.DefaultClient, Token: func(context.Context) (string, error) { return "token", nil }}
		if code := run(strings.Fields(line), client, &out); code != 1 || !strings.Contains(out.String(), "no settings file") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
}

// Intent (nightly results): plan shows the failed step and its error, and starts nothing.
func TestPlanShowsTheFailedStepAndStartsNothing(t *testing.T) {
	home := t.TempDir()
	settingstest.Write(t, home, settings.Settings{Nightly: &settings.Nightly{
		GitHubOwner: "example", TimeZone: "Europe/Dublin",
		Jobs: []settings.Job{{Repo: "alpha", Workflow: "ci.yml"}},
	}})
	t.Setenv("HOME", home)
	var methods []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch {
		case strings.Contains(r.URL.Path, "/jobs"):
			json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{{
				"name": "test", "conclusion": "failure", "runner_name": "runner",
				"steps":         []map[string]string{{"name": "Run tests", "conclusion": "failure"}},
				"check_run_url": "/repos/example/alpha/check-runs/1",
			}}})
		case strings.Contains(r.URL.Path, "/annotations"):
			json.NewEncoder(w).Encode([]map[string]string{{"annotation_level": "failure", "message": "TestFoo failed"}})
		case strings.Contains(r.URL.Path, "/workflows/ci.yml/runs") && r.URL.Query().Get("event") == "workflow_dispatch":
			json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{{
				"id": 7, "display_title": "Nightly", "status": "completed", "conclusion": "failure",
				"name": "CI", "created_at": time.Now().UTC().Format(time.RFC3339),
			}}})
		default:
			if strings.Contains(r.URL.Path, "/contents/") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}})
		}
	}))
	t.Cleanup(s.Close)
	client := &testlab.Client{BaseURL: s.URL, HTTP: s.Client(), Token: func(context.Context) (string, error) { return "t", nil }}
	var out strings.Builder
	if code := run([]string{"plan"}, client, &out); code != 0 {
		t.Fatalf("plan exited %d: %s", code, out.String())
	}
	got := out.String()
	for _, want := range []string{"failed", "Run tests", "TestFoo failed"} {
		if !strings.Contains(got, want) {
			t.Errorf("plan missing %q:\n%s", want, got)
		}
	}
	for _, m := range methods {
		if m != http.MethodGet {
			t.Fatalf("plan sent %s", m)
		}
	}
}

// Intent (nightly results): the bare view shows the saved result, not a count of jobs that merely started.
func TestBareViewShowsTheSavedResult(t *testing.T) {
	home := t.TempDir()
	settingstest.Write(t, home, settings.Settings{Nightly: &settings.Nightly{
		GitHubOwner: "example", TimeZone: "Europe/Dublin",
		Jobs: []settings.Job{{Repo: "alpha", Workflow: "ci.yml"}},
	}})
	t.Setenv("HOME", home)
	zone, err := time.LoadLocation("Europe/Dublin")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "Library", "Application Support", "fm-nightly-timer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"date": time.Now().In(zone).Format("2006-01-02"),
		"results": map[string]nightly.JobResult{
			"alpha ci.yml": {Result: "failed", Step: "Run tests", Error: "TestFoo failed", RunID: 7},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var d toon.Doc
	Live(&d)
	got := d.String()
	for _, want := range []string{"1 failed", "Run tests", "TestFoo failed"} {
		if !strings.Contains(got, want) {
			t.Errorf("bare view missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "done_today") {
		t.Fatalf("still counts starts:\n%s", got)
	}
}
