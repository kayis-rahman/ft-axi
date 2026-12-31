package nightly

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
)

// What GitHub answered on 23 December to nightly=true for a workflow without
// that input.
const refusal = `{"message":"Unexpected inputs provided: [\"nightly\"]","documentation_url":"https://docs.github.com/rest/actions/workflows#create-a-workflow-dispatch-event","status":"422"}`

type fakeRun struct {
	event, title, status string
	created              time.Time
}

// fake is GitHub. Keys are "repo workflow". It never lists a run it accepts, as
// GitHub may not for a moment, so only the timer's memory stops a second start.
type fake struct {
	runs      map[string][]fakeRun
	refuses   map[string]bool
	scheduled map[string]bool
	starts    []string
	bodies    []string
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := strings.Split(r.URL.Path, "/")
	// GitHub answers a path with no owner, or another's, with this.
	if p[2] != "example" {
		w.WriteHeader(404)
		io.WriteString(w, `{"message":"Not Found","documentation_url":"https://docs.github.com/rest","status":"404"}`)
		return
	}
	repo := p[3]
	if p[4] == "contents" {
		key := repo + " " + p[len(p)-1]
		y := "on:\n  workflow_dispatch:\n# schedule: moved to the Mac\n"
		if f.scheduled[key] {
			y = "on:\n  schedule:\n    - cron: \"0 2 * * *\"\n  workflow_dispatch:\n"
		}
		json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(y))})
		return
	}
	// A result read asks for runs of the repository and for a run's jobs.
	// Neither is a start.
	if r.Method != "POST" && (len(p) < 7 || strings.Contains(r.URL.Path, "/jobs") || strings.Contains(r.URL.Path, "/logs") || strings.Contains(r.URL.Path, "/annotations")) {
		if strings.Contains(r.URL.Path, "/jobs") {
			json.NewEncoder(w).Encode(map[string]any{"jobs": []any{}})
			return
		}
		if strings.Contains(r.URL.Path, "/annotations") {
			json.NewEncoder(w).Encode([]any{})
			return
		}
		if strings.Contains(r.URL.Path, "/logs") {
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}})
		return
	}
	key := repo + " " + p[6]
	if r.Method == "POST" {
		b, _ := io.ReadAll(r.Body)
		f.bodies = append(f.bodies, string(b))
		if f.refuses[key] {
			w.WriteHeader(422)
			io.WriteString(w, refusal)
			return
		}
		f.starts = append(f.starts, key)
		w.WriteHeader(204)
		return
	}
	since, err := time.Parse(time.RFC3339, strings.TrimPrefix(r.URL.Query().Get("created"), ">="))
	if err != nil {
		w.WriteHeader(400)
		return
	}
	out := []map[string]string{}
	for _, x := range f.runs[key] {
		if x.event == r.URL.Query().Get("event") && !x.created.Before(since) {
			out = append(out, map[string]string{"display_title": x.title, "status": x.status})
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"workflow_runs": out})
}

type rig struct {
	*Timer
	gh      *fake
	notices []string
	lines   []string
}

func newRig(t *testing.T) *rig {
	r := &rig{gh: &fake{runs: map[string][]fakeRun{}, refuses: map[string]bool{}, scheduled: map[string]bool{}}}
	s := httptest.NewServer(r.gh)
	t.Cleanup(s.Close)
	r.Timer = &Timer{
		Schedule: schedule(t),
		GitHub:   &testlab.Client{BaseURL: s.URL, HTTP: s.Client(), Token: func(context.Context) (string, error) { return "t", nil }},
		Dir:      t.TempDir(),
		Notify:   func(m string) error { r.notices = append(r.notices, m); return nil },
		Log:      func(l string) { r.lines = append(r.lines, l) },
	}
	return r
}

func (r *rig) tick(t *testing.T, now time.Time) {
	t.Helper()
	if err := r.Tick(context.Background(), now, false); err != nil {
		t.Fatal(err)
	}
}

// 23 December is on GMT, so these are also UTC.
func utc(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }

// Every job of the schedule below, apart from the UI tests, which wait for the
// checks.
// schedule is jobs as the settings file lists them, the UI tests after the checks.
func schedule(t *testing.T) Schedule {
	t.Helper()
	jobs := []Job{{Repo: "alpha", Workflow: "ci.yml"}, {Repo: "alpha", Workflow: "ios-nightly.yml"},
		{Repo: "alpha", Workflow: "android-release.yml"}, {Repo: "alpha", Workflow: "ios-ui-tests.yml", After: "ci.yml"}}
	for _, key := range atFour[3:] {
		repo, workflow, _ := strings.Cut(key, " ")
		jobs = append(jobs, Job{Repo: repo, Workflow: workflow})
	}
	s, err := NewSchedule(&settings.Nightly{GitHubOwner: "example", TimeZone: "Europe/Dublin", Jobs: jobs})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var atFour = []string{
	"alpha ci.yml", "alpha ios-nightly.yml", "alpha android-release.yml",
	"beta human-playtest-nightly.yml", "beta android-nightly.yml", "beta ios-nightly.yml", "beta host-cleanup.yml",
	"beta backend-vm-ops.yml", "beta backend-ci.yml", "beta backend-vuln.yml",
	"gamma tests.yml", "gamma ios-nightly.yml", "gamma android-release.yml",
}

// Intent: due at 4:00 in the settings' owner's repositories, on main with input
// nightly=true, and never started twice.
func TestStartsOnceAtFour(t *testing.T) {
	r := newRig(t)
	r.tick(t, utc(23, 3, 59))
	if len(r.gh.starts) != 0 {
		t.Fatalf("started before 4:00: %v", r.gh.starts)
	}
	r.tick(t, utc(23, 4, 0))
	r.tick(t, utc(23, 4, 5))
	if !slices.Equal(r.gh.starts, atFour) {
		t.Fatalf("starts: %v", r.gh.starts)
	}
	if r.gh.bodies[0] != `{"inputs":{"nightly":"true"},"ref":"main"}` {
		t.Errorf("body: %s", r.gh.bodies[0])
	}
}

// Intent: 4:00 is the settings' time zone, in its summer time too.
func TestDueAtFourInSummerTime(t *testing.T) {
	r := newRig(t)
	r.tick(t, time.Date(2027, 6, 1, 2, 59, 0, 0, time.UTC))
	before := len(r.gh.starts)
	r.tick(t, time.Date(2027, 6, 1, 3, 0, 0, 0, time.UTC))
	if before != 0 || len(r.gh.starts) == 0 {
		t.Fatalf("starts before %d, after %v", before, r.gh.starts)
	}
}

// Intent: done means a scheduled run or a run named Nightly since local
// midnight; a hand-started test run does not count. A Mac
// back later that day still starts the rest.
func TestWhatCountsAsDone(t *testing.T) {
	r := newRig(t)
	r.gh.runs["alpha ios-nightly.yml"] = []fakeRun{{"workflow_dispatch", "iOS nightly", "completed", utc(23, 0, 49)}}
	r.gh.runs["alpha android-release.yml"] = []fakeRun{{"schedule", "Android Play release (internal testing)", "completed", utc(22, 9, 52)}}
	r.gh.runs["beta android-nightly.yml"] = []fakeRun{{"schedule", "Android nightly", "completed", utc(23, 1, 0)}}
	r.gh.runs["beta backend-ci.yml"] = []fakeRun{{"workflow_dispatch", "Nightly", "in_progress", utc(23, 4, 1)}}
	r.tick(t, utc(23, 15, 0))
	for key, want := range map[string]bool{
		"alpha ios-nightly.yml": true, "alpha android-release.yml": true,
		"beta android-nightly.yml": false, "beta backend-ci.yml": false,
	} {
		if got := slices.Contains(r.gh.starts, key); got != want {
			t.Errorf("%s started=%v, want %v", key, got, want)
		}
	}
}

// Intent: Alpha's UI tests start once the Alpha nightly checks finish, or at 5:00.
func TestUITestsFollowChecks(t *testing.T) {
	const ui, ci = "alpha ios-ui-tests.yml", "alpha ci.yml"
	for _, c := range []struct {
		name   string
		status string
		now    time.Time
		want   bool
	}{
		{"checks running", "in_progress", utc(23, 4, 30), false},
		{"checks queued", "queued", utc(23, 4, 59), false},
		{"checks finished", "completed", utc(23, 4, 30), true},
		{"five o'clock", "in_progress", utc(23, 5, 0), true},
	} {
		r := newRig(t)
		r.gh.runs[ci] = []fakeRun{{"workflow_dispatch", "Nightly", c.status, utc(23, 4, 0)}}
		r.tick(t, c.now)
		if got := slices.Contains(r.gh.starts, ui); got != c.want {
			t.Errorf("%s: started=%v", c.name, got)
		}
	}
}

// Intent: a job that cannot start by 5:00 posts one notification. A workflow
// GitHub still schedules refuses the start and is not such a job.
func TestNotifiesOnce(t *testing.T) {
	r := newRig(t)
	r.gh.refuses["alpha ci.yml"], r.gh.scheduled["alpha ci.yml"] = true, true
	r.gh.refuses["beta backend-ci.yml"] = true
	r.tick(t, utc(23, 4, 55))
	if len(r.notices) != 0 {
		t.Fatalf("notified before 5:00: %v", r.notices)
	}
	r.tick(t, utc(23, 5, 0))
	r.tick(t, utc(23, 5, 5))
	if len(r.notices) != 1 || !strings.Contains(r.notices[0], "beta backend-ci.yml") || strings.Contains(r.notices[0], "alpha") {
		t.Fatalf("notices: %q", r.notices)
	}
	logged := 0
	for _, l := range r.lines {
		if strings.HasPrefix(l, "beta backend-ci.yml: could not start: HTTP 422") {
			logged++
		}
	}
	if logged != 1 {
		t.Errorf("failure logged %d times", logged)
	}
}

// Intent: tick --dry-run changes nothing.
func TestDryRunStartsNothing(t *testing.T) {
	r := newRig(t)
	if err := r.Tick(context.Background(), utc(23, 6, 0), true); err != nil {
		t.Fatal(err)
	}
	if len(r.gh.bodies) != 0 || len(r.notices) != 0 || len(r.lines) != len(r.Jobs) {
		t.Fatalf("posts %d notices %d lines %d", len(r.gh.bodies), len(r.notices), len(r.lines))
	}
	r.tick(t, utc(23, 6, 0))
	if len(r.gh.starts) != len(r.Jobs) {
		t.Errorf("after a dry run a tick started %d", len(r.gh.starts))
	}
}
