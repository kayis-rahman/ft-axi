// Package nightly starts nightly GitHub workflows at 4:00 in the settings file's
// time zone, in place of GitHub's schedules, which start them hours late.
package nightly

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the due time must not depend on the host's zone files

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	// Label names the launch agent.
	Label = "com.fleet-tools.nightly-timer"
	// DueHour and LatestHour are clock hours in the settings' time zone. At LatestHour the
	// UI tests stop waiting for the checks, and a failed start is announced.
	DueHour    = 4
	LatestHour = 5
	// rereadAfter spaces the readings of a run that passed or was skipped:
	// each costs several requests of an hourly GitHub allowance.
	rereadAfter = 30 * time.Minute
	// RunName is what a workflow calls a run started with the nightly input.
	RunName = "Nightly"
)

// Job is one workflow to start each night.
type Job = settings.Job

func name(j Job) string { return j.Repo + " " + j.Workflow }

// Schedule is the settings file's jobs and whose clock and repositories they are.
type Schedule struct {
	Owner string
	Zone  *time.Location
	// Jobs is in start order.
	Jobs []Job
}

// NewSchedule reads the settings' nightly section.
func NewSchedule(n *settings.Nightly) (Schedule, error) {
	zone, err := time.LoadLocation(n.TimeZone)
	if err != nil {
		return Schedule{}, err
	}
	return Schedule{Owner: n.GitHubOwner, Zone: zone, Jobs: n.Jobs}, nil
}

// State is what one local day's ticks remember.
type State struct {
	Date string `json:"date"`
	// Done holds jobs that have a run tonight, so a later tick does not start
	// them again. It is not a result: a run that has only started is not done.
	Done map[string]string `json:"done"`
	// Results is each job's conclusion, filled once the run and any run it
	// starts afterwards have been read. Empty means not read yet.
	Results map[string]JobResult `json:"results,omitempty"`
	// ReadAt is when each result was last read from GitHub.
	ReadAt map[string]time.Time `json:"read_at,omitempty"`
	// Said is each job's last logged line, so five-minute ticks do not repeat it.
	Said     map[string]string `json:"said"`
	Notified bool              `json:"notified"`
}

// Timer ticks the nightly jobs.
type Timer struct {
	Schedule
	GitHub *testlab.Client
	// Dir holds the state and lock files.
	Dir    string
	Notify func(message string) error
	Log    func(line string)
}

type run struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Title      string    `json:"display_title"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	Event      string    `json:"event"`
	Created    time.Time `json:"created_at"`
	Updated    time.Time `json:"updated_at"`
	HeadSHA    string    `json:"head_sha"`
	Path       string    `json:"path"`
	Actor      login     `json:"actor"`
	Trigger    login     `json:"triggering_actor"`
}

type login struct {
	Login string `json:"login"`
}

func (s Schedule) at(now time.Time, hour int) time.Time {
	y, m, d := now.In(s.Zone).Date()
	return time.Date(y, m, d, hour, 0, 0, 0, s.Zone)
}

// tonight lists the runs that count for the night: scheduled ones, and ones
// named Nightly. A run started by hand to test something does not count.
func (t *Timer) tonight(ctx context.Context, j Job, now time.Time) ([]run, error) {
	var out []run
	for _, event := range []string{"schedule", "workflow_dispatch"} {
		q := url.Values{
			"created":               {">=" + t.at(now, 0).UTC().Format("2006-01-02T15:04:05Z")},
			"event":                 {event},
			"exclude_pull_requests": {"true"},
			"per_page":              {"100"},
		}
		var r struct {
			Runs []run `json:"workflow_runs"`
		}
		if err := t.get(ctx, fmt.Sprintf("/repos/%s/%s/actions/workflows/%s/runs?%s", t.Owner, j.Repo, j.Workflow, q.Encode()), &r); err != nil {
			return nil, fmt.Errorf("list runs: %w", err)
		}
		for _, x := range r.Runs {
			if x.Event == "" {
				x.Event = event
			}
			if event == "schedule" || x.Title == RunName {
				out = append(out, x)
			}
		}
	}
	return out, nil
}

func (t *Timer) get(ctx context.Context, path string, v any) error {
	code, body, err := t.GitHub.Do(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", code, short(body))
	}
	return json.Unmarshal(body, v)
}

var scheduleKey = regexp.MustCompile(`(?m)^[ \t]+schedule:`)

// scheduled reports whether main's copy of the workflow still has a GitHub
// schedule, which means the job has not been handed to this timer yet.
func (t *Timer) scheduled(ctx context.Context, j Job) (bool, error) {
	var f struct {
		Content string `json:"content"`
	}
	if err := t.get(ctx, fmt.Sprintf("/repos/%s/%s/contents/.github/workflows/%s?ref=main", t.Owner, j.Repo, j.Workflow), &f); err != nil {
		return false, fmt.Errorf("read workflow: %w", err)
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return false, fmt.Errorf("read workflow: %w", err)
	}
	return scheduleKey.Match(b), nil
}

// Tick starts every job that is due and has not run tonight. A dry run reports
// each job and changes nothing.
func (t *Timer) Tick(ctx context.Context, now time.Time, dryRun bool) error {
	if now.Before(t.at(now, DueHour)) {
		if dryRun {
			t.Log(fmt.Sprintf("nothing is due before %d:00 %s", DueHour, t.Zone))
		}
		return nil
	}
	if !dryRun {
		if err := os.MkdirAll(t.Dir, 0o700); err != nil {
			return err
		}
		lock, err := os.OpenFile(filepath.Join(t.Dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer lock.Close()
		// A tick by hand beside the launch job could otherwise start a job twice.
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Log("another tick is running")
			return nil
		}
	}
	s, err := t.load(now)
	if err != nil {
		return err
	}
	// Without a writable state there is no guard, so start nothing.
	if !dryRun {
		if err := t.save(s); err != nil {
			return err
		}
	}
	var failed []string
	for _, j := range t.Jobs {
		key := name(j)
		line, err := t.job(ctx, s, j, now, dryRun)
		if err != nil {
			line = "could not start: " + err.Error()
			failed = append(failed, key)
		}
		if dryRun || (line != "" && s.Said[key] != line) {
			t.Log(key + ": " + line)
		}
		if !dryRun {
			s.Said[key] = line
			// Saved after each job: a tick killed part way must remember its starts.
			if err := t.save(s); err != nil {
				return err
			}
		}
	}
	if dryRun || len(failed) == 0 || s.Notified || now.Before(t.at(now, LatestHour)) {
		return nil
	}
	// Recorded first: a notification is posted at most once a day.
	s.Notified = true
	if err := t.save(s); err != nil {
		return err
	}
	msg := notice(failed)
	t.Log("notification: " + msg)
	return t.Notify(msg)
}

func notice(failed []string) string {
	const show = 3
	list := strings.Join(failed[:min(show, len(failed))], ", ")
	if n := len(failed) - show; n > 0 {
		list += fmt.Sprintf(" and %d more", n)
	}
	return "Could not start " + list + ". See ~/Library/Logs/fm-nightly-timer.log."
}

func (t *Timer) job(ctx context.Context, s *State, j Job, now time.Time, dryRun bool) (string, error) {
	key := name(j)
	// A failed reading is final: nothing later can make it worse. Any other
	// finished one can still gain a follow-on run that fails, so it is read
	// again. A run that is still going, or one whose conclusion was never
	// stored, is read on the next tick.
	stored := s.Results[key]
	kept := s.Done[key] != "" && finished(stored)
	if kept && (stored.Result == failed || now.Sub(s.ReadAt[key]) < rereadAfter) {
		return formatResult(stored), nil
	}
	runs, err := t.tonight(ctx, j, now)
	if err != nil {
		// A repeat reading that fails does not undo the one already stored.
		if kept {
			return formatResult(stored), nil
		}
		return "", err
	}
	if kept && len(runs) == 0 {
		return formatResult(stored), nil
	}
	if len(runs) > 0 {
		// Remember the run before reading it, so a tick killed while reading
		// does not start a second one. The reading is not a start.
		s.Done[key] = "already ran tonight"
		res, rerr := t.conclude(ctx, j, runs, now)
		if kept && (rerr != nil || res.Result == unread) {
			return formatResult(stored), nil
		}
		if rerr != nil {
			res = JobResult{Repo: j.Repo, Workflow: j.Workflow, Result: unread, Error: rerr.Error()}
		}
		s.Results[key] = res
		s.ReadAt[key] = now
		return formatResult(res), nil
	}
	// A start is recorded before GitHub lists the run. The next tick must not
	// start it again while that list is still empty.
	if s.Done[key] != "" {
		return "started, not listed yet", nil
	}
	if j.After != "" && now.Before(t.at(now, LatestHour)) {
		first, err := t.tonight(ctx, Job{Repo: j.Repo, Workflow: j.After}, now)
		if err != nil {
			return "", err
		}
		finished := len(first) > 0
		for _, r := range first {
			finished = finished && r.Status == "completed"
		}
		if !finished {
			return fmt.Sprintf("waits for %s to finish, or %d:00", j.After, LatestHour), nil
		}
	}
	if dryRun {
		on, err := t.scheduled(ctx, j)
		if err != nil {
			return "", err
		}
		if on {
			return "would ask; GitHub still schedules it, so a start is refused until it takes the nightly input", nil
		}
		return "would start", nil
	}
	// Start takes the owner from the client, which arrives without one.
	github := *t.GitHub
	github.Owner = t.Owner
	code, body, err := github.Start(ctx, j.Repo, j.Workflow, map[string]string{"nightly": "true"})
	if err != nil {
		return "", err
	}
	switch code {
	case http.StatusNoContent, http.StatusOK:
		s.Done[key] = "started by this timer"
		return "started", nil
	case http.StatusUnprocessableEntity:
		// A refusal is expected, and no failure, while GitHub's schedule still
		// owns the job. Without a schedule nothing else would ever run it.
		on, err := t.scheduled(ctx, j)
		if err != nil {
			return "", err
		}
		if on {
			return "left to GitHub's schedule: it does not take the nightly input yet", nil
		}
	}
	return "", fmt.Errorf("HTTP %d: %s", code, short(body))
}

func short(b []byte) string {
	if len(b) > 300 {
		return string(b[:300]) + "..."
	}
	return string(b)
}

func (t *Timer) stateFile() string { return filepath.Join(t.Dir, "state.json") }

func (t *Timer) load(now time.Time) (*State, error) {
	today := now.In(t.Zone).Format("2006-01-02")
	s := &State{}
	b, err := os.ReadFile(t.stateFile())
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		// A damaged file starts the day afresh; GitHub's run list still guards.
		if json.Unmarshal(b, s) != nil {
			s = &State{}
		}
	}
	if s.Date != today {
		s = &State{Date: today}
	}
	if s.Done == nil {
		s.Done = map[string]string{}
	}
	if s.Results == nil {
		s.Results = map[string]JobResult{}
	}
	if s.ReadAt == nil {
		s.ReadAt = map[string]time.Time{}
	}
	if s.Said == nil {
		s.Said = map[string]string{}
	}
	return s, nil
}

func (t *Timer) save(s *State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := t.stateFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.stateFile())
}

// Plan says which jobs are due and when.
func (s Schedule) Plan() string {
	var d toon.Doc
	d.Field("due", fmt.Sprintf("every day at %d:00 %s, on main, with input nightly=true", DueHour, s.Zone))
	var rows [][]any
	for _, j := range s.Jobs {
		after := "none"
		if j.After != "" {
			after = fmt.Sprintf("%s finishes, or at %d:00", j.After, LatestHour)
		}
		rows = append(rows, []any{j.Repo, j.Workflow, after})
	}
	d.Table("jobs", "0 jobs", []string{"repo", "workflow", "after"}, rows)
	d.Field("catch_up", fmt.Sprintf("a Mac that was away starts them when it is back that day; one notification if a start still fails at %d:00", LatestHour))
	return d.String()
}

// Done is how many jobs need nothing more today, from the state file.
func (t *Timer) Done(now time.Time) (int, error) {
	s, err := t.load(now)
	if err != nil {
		return 0, err
	}
	return len(s.Done), nil
}

// Saved is the last reading tick stored. It asks GitHub nothing. A job with
// no stored reading is absent, which Summary calls not read yet when none are.
func (t *Timer) Saved(now time.Time) ([]JobResult, error) {
	s, err := t.load(now)
	if err != nil {
		return nil, err
	}
	if len(s.Results) == 0 {
		return nil, nil
	}
	out := make([]JobResult, 0, len(t.Jobs))
	for _, j := range t.Jobs {
		r, ok := s.Results[name(j)]
		if !ok {
			r = JobResult{Repo: j.Repo, Workflow: j.Workflow, Result: unread, Error: "not read yet"}
		}
		r.Repo, r.Workflow = j.Repo, j.Workflow
		out = append(out, r)
	}
	return out, nil
}
