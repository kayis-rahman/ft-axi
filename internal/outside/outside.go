// Package outside reads things you wait on from others (App Store
// reviews, GitHub workflow runs) and reports what differs from the
// last reading, warns as the month's GitHub allowances run out, and reads each
// app's status on each store and what was said about it. It runs only reading
// commands of asc and gh-axi and gets public store pages, so it can never send
// or submit anything.
package outside

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	kindReview   = "asc-review"
	kindSchedule = "gh-schedule"

	// runLimit covers more than a day of a half-hourly schedule, so a daily
	// check still sees a failure that later runs followed. It is per event.
	runLimit = "100"

	commandTimeout = 2 * time.Minute
)

// runEvents are what a gh-schedule wait reads: a job meant to run on a timer
// may be started by GitHub's schedule, by a timer elsewhere (a dispatch) or
// after another workflow. Each is asked for alone, so that runs for pushes and
// pull requests never crowd them out of the limit.
var runEvents = []struct{ name, label string }{
	{"schedule", "scheduled"},
	{"workflow_dispatch", "dispatched"},
	{"workflow_run", "follow-on"},
}

// Wait is one entry of the list.
type Wait struct {
	Name string `json:"name"`
	Kind string `json:"kind"`

	// App and Version are for asc-review. Without Version, asc picks one.
	App     string `json:"app,omitempty"`
	Version string `json:"version,omitempty"`

	// Repo (owner/name) and Workflow (ID, file or name) are for gh-schedule.
	Repo     string `json:"repo,omitempty"`
	Workflow string `json:"workflow,omitempty"`

	// Owner, Minutes and StorageGB are for gh-usage: the account, and its
	// plan's included Actions minutes a month and storage in GB.
	Owner     string  `json:"owner,omitempty"`
	Minutes   int     `json:"minutes,omitempty"`
	StorageGB float64 `json:"storage_gb,omitempty"`
}

// key identifies what is read, not what it is called, so renaming an entry
// does not announce it again.
func (w Wait) key() string {
	key := strings.Join([]string{w.Kind, w.App, w.Version, w.Repo, w.Workflow}, "|")
	// Only where set, so the keys in an existing state file still match.
	if w.Owner != "" {
		key += "|" + w.Owner
	}
	return key
}

// ReadList reads and validates the list of waits.
func ReadList(path string) ([]Wait, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list struct {
		Waits []Wait `json:"waits"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	// A misspelled field would otherwise widen the reading without a word.
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(list.Waits) == 0 {
		return nil, fmt.Errorf("%s: no waits", path)
	}
	seen := map[string]bool{}
	for i, w := range list.Waits {
		usage := w.Owner != "" || w.Minutes != 0 || w.StorageGB != 0
		switch {
		case w.Name == "":
			err = errors.New("needs a name")
		case w.Kind == kindReview && (w.App == "" || w.Repo != "" || w.Workflow != ""):
			err = errors.New("asc-review takes app and an optional version")
		case w.Kind == kindSchedule && (w.Repo == "" || w.Workflow == "" || w.App != "" || w.Version != ""):
			err = errors.New("gh-schedule takes repo and workflow")
		case w.Kind == kindUsage && (w.Owner == "" || w.Minutes <= 0 || w.StorageGB <= 0 || w.App != "" || w.Version != "" || w.Repo != "" || w.Workflow != ""):
			err = errors.New("gh-usage takes owner, minutes and storage_gb, both above 0")
		case w.Kind != kindUsage && usage:
			err = errors.New("only gh-usage takes owner, minutes and storage_gb")
		case w.Kind != kindReview && w.Kind != kindSchedule && w.Kind != kindUsage:
			err = fmt.Errorf("unknown kind %q", w.Kind)
		case seen[w.key()]:
			err = errors.New("reads the same thing as an earlier entry")
		}
		if err != nil {
			return nil, fmt.Errorf("%s: wait %d %q: %w", path, i+1, w.Name, err)
		}
		seen[w.key()] = true
	}
	return list.Waits, nil
}

// reading is what one wait showed, and what the state file keeps of it.
type reading struct {
	Summary string `json:"summary"`
	// Failed lists the runs, among those read, that did not succeed.
	Failed []failure `json:"failed,omitempty"`
	// AllEvents is unset in a reading saved when only scheduled runs were
	// read: the other events' older failures are then history, not news.
	AllEvents bool `json:"all_events,omitempty"`
	// Month and Warned are a gh-usage wait's: the highest percentage said of
	// each allowance in that month.
	Month      string         `json:"month,omitempty"`
	Warned     map[string]int `json:"warned,omitempty"`
	allowances []allowance
}

type failure struct {
	ID      string `json:"id"`
	Summary string `json:"summary"`
	event   string
}

// Check reads every wait, hands tell what changed since the state file was
// written, and saves the new readings there. A wait that cannot be read is in
// the report and keeps its earlier reading. When tell fails nothing is saved,
// so the next check says it again.
func Check(ctx context.Context, waits []Wait, statePath string, tell func(Report) error) error {
	before := map[string]reading{}
	raw, err := os.ReadFile(statePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(raw, &before); err != nil {
			return fmt.Errorf("state file %s: %w", statePath, err)
		}
	}

	after := map[string]reading{}
	report := Report{Waits: len(waits)}
	for _, w := range waits {
		old, known := before[w.key()]
		now, err := read(ctx, w)
		if err != nil {
			report.Unread = append(report.Unread, Unread{Name: w.Name, Why: err.Error()})
			if known {
				after[w.key()] = old
			}
			continue
		}
		if w.Kind == kindUsage {
			keep, changes := warn(w.Name, old, now)
			after[w.key()] = keep
			report.Changes = append(report.Changes, changes...)
			continue
		}
		after[w.key()] = now
		switch {
		case !known:
			report.Changes = append(report.Changes, Change{Name: w.Name, Now: now.Summary})
		case now.Summary != old.Summary:
			report.Changes = append(report.Changes, Change{Name: w.Name, Now: now.Summary, Was: old.Summary})
		}
		// The first reading of a wait reports where it stands, not its history.
		if known {
			for _, f := range now.Failed {
				if !old.AllEvents && f.event != "schedule" {
					continue
				}
				had := slices.ContainsFunc(old.Failed, func(o failure) bool { return o.ID == f.ID })
				// The latest run is already in the change above.
				if !had && !strings.Contains(now.Summary, f.Summary) {
					report.Changes = append(report.Changes, Change{Name: w.Name, Now: f.Summary})
				}
			}
		}
	}

	if err := tell(report); err != nil {
		return err
	}
	if err := save(statePath, after); err != nil {
		return err
	}
	if n := len(report.Unread); n > 0 {
		return fmt.Errorf("%d of %d waits not read", n, len(waits))
	}
	return nil
}

// save writes v as JSON in a file only its owner reads.
func save(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func read(ctx context.Context, w Wait) (reading, error) {
	switch w.Kind {
	case kindReview:
		return readReview(ctx, w)
	case kindUsage:
		return readUsage(ctx, w)
	}
	return readSchedule(ctx, w)
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// Without this asc signs in to Apple again with the saved password when its
	// web session has ended.
	cmd.Env = append(os.Environ(), "ASC_WEB_NO_AUTO_LOGIN=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		said := strings.TrimSpace(stderr.String())
		if said == "" {
			// gh-axi prints its errors on stdout.
			said = strings.TrimSpace(string(out))
		}
		if first, _, _ := strings.Cut(said, "\n"); first != "" {
			return nil, fmt.Errorf("%s: %s", name, first)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// review is what `asc review status` says of one app.
type review struct {
	AppID   string `json:"appId"`
	Version *struct {
		Version string `json:"version"`
		State   string `json:"state"`
	} `json:"version"`
	Submission *struct {
		State     string `json:"state"`
		Submitted string `json:"submittedDate"`
	} `json:"latestSubmission"`
}

func (r review) submission() string {
	sub := r.Submission
	if sub == nil {
		return "no submission"
	}
	s := "submission " + sub.State
	if sub.Submitted != "" {
		s += " submitted " + sub.Submitted
	}
	return s
}

// reviewStatus reads with asc's stored API key. An empty version lets asc pick.
func reviewStatus(ctx context.Context, app, version string) (review, error) {
	args := []string{"review", "status", "--app", app, "--output", "json"}
	if version != "" {
		args = append(args, "--version", version)
	}
	raw, err := run(ctx, "asc", args...)
	if err != nil {
		return review{}, err
	}
	var r review
	if err := json.Unmarshal(raw, &r); err != nil {
		return review{}, fmt.Errorf("asc output: %w", err)
	}
	// Another shape would read as "no version, no submission".
	if r.AppID == "" {
		return review{}, errors.New("asc output has no appId")
	}
	return r, nil
}

func readReview(ctx context.Context, w Wait) (reading, error) {
	r, err := reviewStatus(ctx, w.App, w.Version)
	if err != nil {
		return reading{}, err
	}
	sum := "no version"
	if v := r.Version; v != nil {
		sum = fmt.Sprintf("version %s %s", v.Version, v.State)
	}
	return reading{Summary: sum + ", " + r.submission()}, nil
}

func readSchedule(ctx context.Context, w Wait) (reading, error) {
	workflow, err := workflowRef(ctx, w)
	if err != nil {
		return reading{}, err
	}
	runs, err := workflowRuns(ctx, w.Repo, workflow)
	if err != nil {
		return reading{}, err
	}
	r := reading{Summary: "no run", AllEvents: true}
	newest := true
	for _, x := range runs {
		result := x.status
		if x.status == "completed" {
			result = x.conclusion
		}
		sum := fmt.Sprintf("%s run %s %s", x.label, x.id, result)
		if x.branch != "" {
			sum += " on " + x.branch
		}
		sum += ", created " + x.created
		if x.attempt > 1 {
			sum += fmt.Sprintf(", attempt %d", x.attempt)
		}
		// A follow-on run is skipped each time the run before it does not
		// call for one, which would hide the last run that did something.
		if newest && !(x.event == "workflow_run" && result == "skipped") {
			r.Summary, newest = sum, false
		}
		if x.status == "completed" && !slices.Contains([]string{"success", "skipped", "neutral"}, x.conclusion) {
			r.Failed = append(r.Failed, failure{ID: fmt.Sprintf("%s/%d", x.id, x.attempt), Summary: sum, event: x.event})
		}
	}
	return r, nil
}

type workflowRun struct {
	event, label, id, status, conclusion, created, branch string
	attempt                                               int
}

// workflowRuns reads the runs of each of runEvents, newest first.
func workflowRuns(ctx context.Context, repo, workflow string) ([]workflowRun, error) {
	var runs []workflowRun
	for _, e := range runEvents {
		// gh-axi run list prints no status, conclusion or creation time, so
		// this asks the API.
		jq, fields := ".id, .status, .conclusion, .created_at, .run_attempt", 5
		// The branch tells a dispatch by hand on a topic branch from the
		// timer's; a schedule only ever runs on the default branch.
		if e.name != "schedule" {
			jq, fields = jq+", .head_branch", 6
		}
		lines, err := apiLines(ctx, "repos/"+repo+"/actions/workflows/"+workflow+"/runs?event="+e.name+"&per_page="+runLimit,
			".workflow_runs[] | ["+jq+"] | @tsv", fields)
		if err != nil {
			return nil, err
		}
		for _, x := range lines {
			run := workflowRun{event: e.name, label: e.label, id: x[0], status: x[1], conclusion: x[2], created: x[3]}
			if run.attempt, err = strconv.Atoi(x[4]); err != nil {
				return nil, fmt.Errorf("gh-axi output: %w", err)
			}
			if fields == 6 {
				run.branch = x[5]
			}
			runs = append(runs, run)
		}
	}
	// The times are all UTC in one format, so they sort as text.
	slices.SortStableFunc(runs, func(a, b workflowRun) int { return strings.Compare(b.created, a.created) })
	return runs, nil
}

// workflowRef is what the API takes in a workflow's place: its ID or file name.
// A display name is looked up among the active workflows.
func workflowRef(ctx context.Context, w Wait) (string, error) {
	_, err := strconv.ParseInt(w.Workflow, 10, 64)
	if err == nil || strings.HasSuffix(w.Workflow, ".yml") || strings.HasSuffix(w.Workflow, ".yaml") {
		return url.PathEscape(w.Workflow), nil
	}
	all, err := apiLines(ctx, "repos/"+w.Repo+"/actions/workflows?per_page=100",
		".workflows[] | [.id, .state, .name] | @tsv", 3, "--paginate")
	if err != nil {
		return "", err
	}
	var ids []string
	for _, x := range all {
		if x[1] == "active" && strings.EqualFold(x[2], w.Workflow) {
			ids = append(ids, x[0])
		}
	}
	if len(ids) != 1 {
		return "", fmt.Errorf("%d active workflows named %q: give its ID or file name", len(ids), w.Workflow)
	}
	return ids[0], nil
}

// apiLines reads one GitHub API path with gh-axi and splits each line jq prints
// into its tab-separated fields. Without --full gh-axi cuts long output short.
func apiLines(ctx context.Context, path, jq string, fields int, more ...string) ([][]string, error) {
	raw, err := run(ctx, "gh-axi", append([]string{"api", path, "--full", "--jq", jq}, more...)...)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	// Some gh-axi releases (0.1.35) wrap what jq printed in an api_response
	// block, as one quoted string; others print it bare.
	if wrapped, ok := strings.CutPrefix(text, "api_response:\n  body: "); ok {
		quoted, _, _ := strings.Cut(wrapped, "\n")
		if text, err = strconv.Unquote(quoted); err != nil {
			return nil, fmt.Errorf("gh-axi output: %w", err)
		}
	}
	var lines [][]string
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		x := strings.Split(line, "\t")
		if len(x) != fields {
			return nil, fmt.Errorf("gh-axi output: unexpected line %q", line)
		}
		lines = append(lines, x)
	}
	return lines, nil
}
