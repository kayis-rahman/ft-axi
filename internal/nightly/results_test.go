package nightly

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
)

// hub is a stand-in for GitHub. It records every method so a result read can
// be shown to start nothing.
type hub struct {
	methods []string
	runs    map[string][]map[string]any
	jobs    map[string][]map[string]any
	notes   map[string][]map[string]any
	files   map[string]string
	logs    map[string]string
}

func (h *hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.methods = append(h.methods, r.Method)
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p := r.URL.Path
	switch {
	case strings.Contains(p, "/contents/"):
		file := strings.TrimPrefix(p, "/repos/example/alpha/contents/")
		body := h.files[file]
		if body == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(body))})
	case strings.HasSuffix(p, "/jobs"):
		id := p[strings.LastIndex(p, "/runs/")+len("/runs/") : strings.LastIndex(p, "/jobs")]
		json.NewEncoder(w).Encode(map[string]any{"jobs": h.jobs[id]})
	case strings.Contains(p, "/annotations"):
		id := p[strings.LastIndex(p, "/check-runs/")+len("/check-runs/") : strings.LastIndex(p, "/annotations")]
		json.NewEncoder(w).Encode(h.notes[id])
	case strings.Contains(p, "/logs"):
		id := pathID(p, "/jobs/")
		io.WriteString(w, h.logs[id])
	default:
		key := "repo"
		if i := strings.Index(p, "/workflows/"); i >= 0 {
			rest := p[i+len("/workflows/"):]
			file, _, _ := strings.Cut(rest, "/")
			key = file + " " + r.URL.Query().Get("event")
		} else {
			key = "repo " + r.URL.Query().Get("event")
		}
		json.NewEncoder(w).Encode(map[string]any{"total_count": len(h.runs[key]), "workflow_runs": h.runs[key]})
	}
}

func pathID(p, mark string) string {
	i := strings.LastIndex(p, mark)
	if i < 0 {
		return ""
	}
	rest := p[i+len(mark):]
	id, _, _ := strings.Cut(rest, "/")
	return id
}

func (h *hub) timer(t *testing.T) *Timer {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	sch, err := NewSchedule(&settings.Nightly{GitHubOwner: "example", TimeZone: "Europe/Dublin", Jobs: []Job{{Repo: "alpha", Workflow: "ci.yml"}}})
	if err != nil {
		t.Fatal(err)
	}
	return &Timer{
		Schedule: sch,
		GitHub:   &testlab.Client{BaseURL: s.URL, HTTP: s.Client(), Token: func(context.Context) (string, error) { return "t", nil }},
		Dir:      t.TempDir(),
		Notify:   func(string) error { return nil },
		Log:      func(string) {},
	}
}

func runObj(id int, title, status, conclusion, event, name, sha, file, actor string, created time.Time) map[string]any {
	return map[string]any{
		"id": id, "display_title": title, "status": status, "conclusion": conclusion,
		"event": event, "name": name, "head_sha": sha, "path": ".github/workflows/" + file,
		"created_at": created, "updated_at": created.Add(10 * time.Minute),
		"actor": map[string]string{"login": actor},
	}
}

func (h *hub) posts() int {
	n := 0
	for _, m := range h.methods {
		if m != http.MethodGet {
			n++
		}
	}
	return n
}

// Intent (nightly results): a run whose test step failed is failed, with that
// step and its first error, and the read starts nothing.
func TestFailedRunKeepsTheStepAndError(t *testing.T) {
	h := &hub{
		runs: map[string][]map[string]any{
			"ci.yml workflow_dispatch": {runObj(7, "Nightly", "completed", "failure", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", utc(23, 4, 1))},
		},
		jobs: map[string][]map[string]any{
			"7": {{"id": 70, "name": "test", "status": "completed", "conclusion": "failure", "runner_name": "runner",
				"labels": []string{"ubuntu-latest"}, "steps": []map[string]string{{"name": "Run tests", "conclusion": "failure"}},
				"check_run_url": "/repos/example/alpha/check-runs/70"}},
		},
		notes: map[string][]map[string]any{"70": {{"annotation_level": "failure", "message": "TestFoo failed"}}},
	}
	got := mustOne(t, h)
	if got.Result != "failed" || got.Step != "Run tests" || got.Error != "TestFoo failed" {
		t.Fatalf("result %+v", got)
	}
	if h.posts() != 0 {
		t.Fatalf("started something: %v", h.methods)
	}
}

// Intent (nightly results): a skipped run is skipped, not passed and not failed.
func TestSkippedRunIsSkipped(t *testing.T) {
	h := &hub{runs: map[string][]map[string]any{
		"ci.yml workflow_dispatch": {runObj(3, "Nightly", "completed", "skipped", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", utc(23, 4, 1))},
	}}
	got := mustOne(t, h)
	if got.Result != "skipped" || got.Step != "" || got.Error != "" {
		t.Fatalf("result %+v", got)
	}
}

// Intent (nightly results): a run that is still going is not done, and is not started again.
func TestStillRunningIsNotDone(t *testing.T) {
	h := &hub{runs: map[string][]map[string]any{
		"ci.yml workflow_dispatch": {runObj(4, "Nightly", "in_progress", "", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", utc(23, 4, 1))},
	}}
	timer := h.timer(t)
	var lines []string
	timer.Log = func(l string) { lines = append(lines, l) }
	if err := timer.Tick(context.Background(), utc(23, 4, 30), false); err != nil {
		t.Fatal(err)
	}
	if err := timer.Tick(context.Background(), utc(23, 4, 35), false); err != nil {
		t.Fatal(err)
	}
	got := mustOne(t, h)
	if got.Result != "running" {
		t.Fatalf("result %+v", got)
	}
	if h.posts() != 0 {
		t.Fatalf("started a run that was already going: %v", h.methods)
	}
	for _, l := range lines {
		if strings.Contains(l, "done:") {
			t.Fatalf("logged done while running: %v", lines)
		}
	}
	if len(lines) == 0 || !strings.Contains(lines[0], "still running") {
		t.Fatalf("lines %v", lines)
	}
}

// Intent (nightly results): a job with no run tonight has not started, and reading that starts nothing.
func TestNeverStarted(t *testing.T) {
	h := &hub{runs: map[string][]map[string]any{}}
	got := mustOne(t, h)
	if got.Result != "never" {
		t.Fatalf("result %+v", got)
	}
	if h.posts() != 0 {
		t.Fatalf("started something: %v", h.methods)
	}
}

// Intent (nightly results): a run the nightly starts afterwards is read, and its failure is the job's failure.
func TestFailedFollowOnRun(t *testing.T) {
	h := &hub{
		runs: map[string][]map[string]any{
			"ci.yml workflow_dispatch":      {runObj(8, "Nightly", "completed", "success", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", utc(23, 4, 1))},
			"release.yml workflow_dispatch": {runObj(9, "Android nightly abc", "completed", "failure", "workflow_dispatch", "Release", "abc", "release.yml", "github-actions[bot]", utc(23, 4, 6))},
		},
		files: map[string]string{
			".github/workflows/ci.yml": "name: CI\non:\n  workflow_dispatch:\njobs:\n  go:\n    steps:\n      - name: Dispatch\n        run: tools/nightly.sh\n",
			"tools/nightly.sh":         "gh workflow run release.yml --ref main\n",
		},
		jobs: map[string][]map[string]any{
			"9": {{"id": 91, "name": "release", "status": "completed", "conclusion": "failure", "runner_name": "runner",
				"steps":         []map[string]string{{"name": "Upload", "conclusion": "failure"}},
				"check_run_url": "/repos/example/alpha/check-runs/91"}},
		},
		notes: map[string][]map[string]any{"91": {{"annotation_level": "failure", "message": "upload refused"}}},
	}
	got := mustOne(t, h)
	if got.Result != "failed" || got.Step != "release.yml / Upload" || got.Error != "upload refused" {
		t.Fatalf("result %+v", got)
	}
	if len(got.Follow) != 1 || got.Follow[0].Result != "failed" || got.Follow[0].Workflow != "release.yml" {
		t.Fatalf("follow %+v", got.Follow)
	}
	if h.posts() != 0 {
		t.Fatalf("started something: %v", h.methods)
	}
}

// Intent (nightly results): a check no runner took is not reported as a test that failed.
func TestNoRunnerIsNotAFailedTest(t *testing.T) {
	h := &hub{
		runs: map[string][]map[string]any{
			"ci.yml workflow_dispatch": {runObj(5, "Nightly", "completed", "cancelled", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", utc(23, 4, 1))},
		},
		jobs: map[string][]map[string]any{
			"5": {{"id": 50, "name": "test", "status": "completed", "conclusion": "cancelled",
				"labels": []string{"ubuntu-latest"}, "steps": []any{}}},
		},
	}
	got := mustOne(t, h)
	if got.Result != "no_runner" || got.Result == "failed" || !strings.Contains(got.Error, "no runner took it") {
		t.Fatalf("result %+v", got)
	}
	if strings.Contains(got.Error, "FAIL") || strings.Contains(got.Step, "Run tests") {
		t.Fatalf("looks like a test failure: %+v", got)
	}
}

// Intent (nightly results): a workflow_run that names the nightly is a follow-on, and its failure is the job's failure.
func TestFailedWorkflowRunFollowOn(t *testing.T) {
	h := &hub{
		runs: map[string][]map[string]any{
			"ci.yml workflow_dispatch": {runObj(8, "Nightly", "completed", "skipped", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", utc(23, 4, 1))},
			"repo workflow_run":        {runObj(11, "Nightly after tests", "completed", "failure", "workflow_run", "Release", "abc", "release.yml", "github-actions[bot]", utc(23, 4, 12))},
		},
		files: map[string]string{
			".github/workflows/release.yml": "name: Release\non:\n  workflow_run:\n    workflows: [\"CI\"]\n    types: [completed]\n",
		},
		jobs: map[string][]map[string]any{
			"11": {{"id": 110, "name": "ship", "status": "completed", "conclusion": "failure", "runner_name": "runner",
				"steps":         []map[string]string{{"name": "Publish", "conclusion": "failure"}},
				"check_run_url": "/repos/example/alpha/check-runs/110"}},
		},
		notes: map[string][]map[string]any{"110": {{"annotation_level": "failure", "message": "store refused the build"}}},
	}
	got := mustOne(t, h)
	if got.Result != "failed" || got.Step != "release.yml / Publish" || got.Error != "store refused the build" {
		t.Fatalf("result %+v follow %+v", got, got.Follow)
	}
}

// Intent (nightly results): a parent that just passed is not the result while the run it starts is not listed yet.
func TestPassedParentWaitsForAnUnlistedFollowOn(t *testing.T) {
	created := utc(23, 4, 1)
	h := &hub{
		runs: map[string][]map[string]any{
			"ci.yml workflow_dispatch": {runObj(8, "Nightly", "completed", "success", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", created)},
		},
		files: map[string]string{
			".github/workflows/ci.yml": "jobs:\n  go:\n    steps:\n      - name: Dispatch\n        run: tools/nightly.sh\n",
			"tools/nightly.sh":         "gh workflow run release.yml\n",
		},
	}
	timer := h.timer(t)
	ended := created.Add(10 * time.Minute)
	early, err := timer.Results(context.Background(), ended.Add(followGrace-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if early[0].Result != "running" {
		t.Fatalf("called it done before the follow-on could be listed: %+v", early[0])
	}
	later, err := timer.Results(context.Background(), ended.Add(followGrace+time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if later[0].Result != "passed" {
		t.Fatalf("still waiting after the follow-on window: %+v", later[0])
	}
}

// Intent (nightly results): a marker whose real run is a later run of the same workflow is not done until that run is read.
func TestMarkerWaitsForTheLaterRun(t *testing.T) {
	created := utc(23, 4, 1)
	h := &hub{
		runs: map[string][]map[string]any{
			"ci.yml workflow_dispatch": {runObj(8, "Nightly", "completed", "skipped", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", created)},
		},
		files: map[string]string{
			".github/workflows/ci.yml": "run-name: ${{ inputs.nightly && 'Nightly' || github.event.workflow_run.display_title == 'Nightly' && 'Nightly after tests' || '' }}\n",
		},
	}
	timer := h.timer(t)
	early, err := timer.Results(context.Background(), created.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if early[0].Result != "running" {
		t.Fatalf("marker counted as done: %+v", early[0])
	}
	h.runs["repo workflow_run"] = []map[string]any{
		runObj(12, "Nightly after tests", "completed", "failure", "workflow_run", "CI", "def", "ci.yml", "github-actions[bot]", created.Add(2*time.Hour)),
	}
	h.jobs = map[string][]map[string]any{
		"12": {{"id": 120, "name": "ship", "status": "completed", "conclusion": "failure", "runner_name": "runner",
			"steps":         []map[string]string{{"name": "Publish", "conclusion": "failure"}},
			"check_run_url": "/repos/example/alpha/check-runs/120"}},
	}
	h.notes = map[string][]map[string]any{"120": {{"annotation_level": "failure", "message": "store refused the build"}}}
	later, err := timer.Results(context.Background(), created.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if later[0].Result != "failed" || later[0].Step != "ci.yml / Publish" || later[0].Error != "store refused the build" {
		t.Fatalf("later run %+v", later[0])
	}
}

// Intent (a stored result is re-read): a follow-on that fails after the run was
// stored as passed replaces it, and a reading that fails meanwhile does not.
func TestStoredPassIsReadAgainForALaterFollowOn(t *testing.T) {
	created := utc(23, 4, 1)
	h := &hub{runs: map[string][]map[string]any{
		"ci.yml workflow_dispatch": {runObj(8, "Nightly", "completed", "success", "workflow_dispatch", "CI", "abc", "ci.yml", "someone", created)},
	}}
	timer := h.timer(t)
	stored := func(at time.Time) string {
		t.Helper()
		if err := timer.Tick(context.Background(), at, false); err != nil {
			t.Fatal(err)
		}
		got, err := timer.Saved(at)
		if err != nil {
			t.Fatal(err)
		}
		return got[0].Result
	}
	if got := stored(utc(23, 5, 0)); got != "passed" {
		t.Fatalf("first reading %q", got)
	}
	broken := *timer.GitHub
	working := timer.GitHub
	broken.Token = func(context.Context) (string, error) { return "", errors.New("no token") }
	timer.GitHub = &broken
	if got := stored(utc(23, 6, 0)); got != "passed" {
		t.Fatalf("a failed repeat reading replaced the stored one with %q", got)
	}
	timer.GitHub = working
	h.runs["repo workflow_run"] = []map[string]any{
		runObj(12, "Nightly", "completed", "failure", "workflow_run", "CI", "abc", "ci.yml", "github-actions[bot]", created.Add(2*time.Hour)),
	}
	if got := stored(utc(23, 7, 0)); got != "failed" {
		t.Fatalf("later follow-on not read: %q", got)
	}
	asked := len(h.methods)
	stored(utc(23, 9, 0))
	if len(h.methods) != asked {
		t.Fatal("a failed reading was asked for again")
	}
}

func mustOne(t *testing.T, h *hub) JobResult {
	t.Helper()
	timer := h.timer(t)
	got, err := timer.Results(context.Background(), utc(23, 5, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("jobs %+v", got)
	}
	return got[0]
}
