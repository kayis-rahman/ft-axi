package nightly

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Result words a job can keep. A check no runner took is no_runner, not failed.
const (
	passed   = "passed"
	skipped  = "skipped"
	failed   = "failed"
	running  = "running"
	never    = "never"
	noRunner = "no_runner"
	unread   = "unread"
)

// JobResult is one nightly job after its run, and any run that run started, have
// been read. Nothing here starts, reruns or uploads a workflow.
type JobResult struct {
	Repo     string      `json:"repo,omitempty"`
	Workflow string      `json:"workflow"`
	Result   string      `json:"result"`
	Step     string      `json:"step,omitempty"`
	Error    string      `json:"error,omitempty"`
	RunID    int64       `json:"run,omitempty"`
	Follow   []JobResult `json:"follow,omitempty"`
}

// Results reads each job's run tonight and the run it starts afterwards.
// It only sends GET. A job with no run is never.
func (t *Timer) Results(ctx context.Context, now time.Time) ([]JobResult, error) {
	if t.GitHub == nil {
		return nil, fmt.Errorf("no GitHub client")
	}
	out := make([]JobResult, 0, len(t.Jobs))
	for _, j := range t.Jobs {
		runs, err := t.tonight(ctx, j, now)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name(j), err)
		}
		if len(runs) == 0 {
			out = append(out, JobResult{Repo: j.Repo, Workflow: j.Workflow, Result: never})
			continue
		}
		res, err := t.conclude(ctx, j, runs, now)
		if err != nil {
			res = JobResult{Repo: j.Repo, Workflow: j.Workflow, Result: unread, Error: err.Error()}
		}
		out = append(out, res)
	}
	return out, nil
}

// WriteResults prints the jobs and the runs they started.
func WriteResults(d *toon.Doc, results []JobResult) {
	var jobs, follows [][]any
	for _, r := range results {
		jobs = append(jobs, []any{r.Repo, r.Workflow, r.Result, r.Step, oneLine(r.Error)})
		for _, f := range r.Follow {
			follows = append(follows, []any{r.Repo + " " + r.Workflow, f.Workflow, f.Result, f.Step, oneLine(f.Error)})
		}
	}
	d.Table("nightly_jobs", "none", []string{"repo", "workflow", "result", "step", "error"}, jobs)
	d.Table("nightly_follows", "none", []string{"after", "workflow", "result", "step", "error"}, follows)
}

// Summary is the count of each result, for a one-line view.
func Summary(results []JobResult) string {
	if len(results) == 0 {
		return "not read yet"
	}
	n := map[string]int{}
	for _, r := range results {
		n[r.Result]++
	}
	return fmt.Sprintf("%d passed, %d skipped, %d failed, %d running, %d never started, %d no runner, %d unread",
		n[passed], n[skipped], n[failed], n[running], n[never], n[noRunner], n[unread])
}

func finished(r JobResult) bool {
	switch r.Result {
	case passed, skipped, failed, noRunner:
		return true
	}
	return false
}

// WasRead reports whether r holds a reading of the job's run. A failed run and
// one still going were read; only its result says how it went.
func WasRead(r JobResult) bool { return finished(r) || r.Result == running }

// ReadLine splits a tick's log line, without its timestamp, into the job and
// whether the line records a reading of its run, in formatResult's words.
func ReadLine(line string) (job string, read bool) {
	job, said, _ := strings.Cut(strings.TrimSpace(line), ": ")
	for _, start := range []string{"done:", "failed:", "no runner took ", "still running"} {
		if strings.HasPrefix(said, start) {
			return job, true
		}
	}
	return job, false
}

func formatResult(r JobResult) string {
	switch r.Result {
	case passed:
		return "done: passed"
	case skipped:
		return "done: skipped"
	case running:
		return "still running"
	case never:
		return "not started"
	case noRunner:
		return "no runner took " + or(r.Step, "a job") + ": " + r.Error
	case failed:
		where := r.Step
		if where == "" {
			where = r.Workflow
		}
		if r.Error == "" {
			return "failed: " + where
		}
		return "failed: " + where + ": " + oneLine(r.Error)
	default:
		return "result unread: " + r.Error
	}
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// conclude reads the latest counting run and any run it started afterwards.
func (t *Timer) conclude(ctx context.Context, j Job, runs []run, now time.Time) (JobResult, error) {
	parent := latest(runs)
	res, err := t.one(ctx, j.Repo, j.Workflow, parent)
	if err != nil {
		return res, err
	}
	res.Repo = j.Repo
	// A completed run with no conclusion is not a pass, and is not guessed.
	if parent.Conclusion == "" && parent.Status == "completed" {
		res.Result = unread
		res.Error = "the run has no conclusion"
		return res, nil
	}
	follows, err := t.followOns(ctx, j, parent, now)
	if err != nil {
		if res.Result == failed || res.Result == noRunner {
			res.Error = joinErr(res.Error, "follow-on unread: "+err.Error())
			return res, nil
		}
		return JobResult{Repo: j.Repo, Workflow: j.Workflow, Result: unread, RunID: parent.ID, Error: err.Error()}, nil
	}
	res.Follow = follows
	res.Result, res.Step, res.Error, res.RunID = fold(res, follows)
	// A failure already found is the result. Otherwise keep reading while a
	// follow-on the workflow file says it starts has not finished.
	if res.Result != failed && res.Result != noRunner && t.holdForFollow(ctx, j, parent, follows, now) {
		res.Result = running
	}
	return res, nil
}

// followGrace is how long a dispatch is given to appear after the parent
// run completes. The script starts it before the parent ends, so this covers
// the listing lag, not a release that runs for hours.
const followGrace = 20 * time.Minute

func (t *Timer) holdForFollow(ctx context.Context, j Job, parent run, follows []JobResult, now time.Time) bool {
	for _, f := range follows {
		if !finished(f) {
			return true
		}
	}
	if parent.Status != "completed" {
		return false
	}
	text, err := t.workflowFile(ctx, j.Repo, j.Workflow, parent.HeadSHA)
	if err != nil || text == "" {
		return false
	}
	// A marker run names itself Nightly and leaves the real run to a later
	// workflow_run of the same file. That later run can be hours after.
	if strings.Contains(text, "workflow_run.display_title") && !seenWorkflow(follows, j.Workflow) {
		return true
	}
	targets := dispatchCalls(text)
	for _, p := range scriptPaths(text) {
		body, serr := t.workflowFile(ctx, j.Repo, p, parent.HeadSHA)
		if serr != nil {
			continue
		}
		targets = append(targets, dispatchCalls(body)...)
	}
	if len(unique(targets)) == 0 || seenAny(follows, unique(targets)) {
		return false
	}
	end := parent.Updated
	if end.IsZero() {
		end = parent.Created
	}
	return !end.IsZero() && now.Before(end.Add(followGrace))
}

func seenWorkflow(follows []JobResult, workflow string) bool {
	for _, f := range follows {
		if f.Workflow == workflow {
			return true
		}
	}
	return false
}

func seenAny(follows []JobResult, workflows []string) bool {
	for _, w := range workflows {
		if seenWorkflow(follows, w) {
			return true
		}
	}
	return false
}

func latest(runs []run) run {
	best := runs[0]
	for _, r := range runs[1:] {
		if r.Created.After(best.Created) || (r.Created.Equal(best.Created) && r.ID > best.ID) {
			best = r
		}
	}
	return best
}

func fold(starter JobResult, follows []JobResult) (result, step, err string, id int64) {
	result, step, err, id = starter.Result, starter.Step, starter.Error, starter.RunID
	rank := severity(result)
	for _, f := range follows {
		if s := severity(f.Result); s > rank {
			rank = s
			result, id = f.Result, f.RunID
			step = f.Workflow
			if f.Step != "" {
				step = f.Workflow + " / " + f.Step
			}
			err = f.Error
		}
	}
	if result == skipped {
		for _, f := range follows {
			if f.Result == passed {
				return passed, "", "", starter.RunID
			}
		}
	}
	return result, step, err, id
}

func severity(result string) int {
	switch result {
	case failed:
		return 5
	case noRunner:
		return 4
	case unread:
		return 3
	case running:
		return 2
	default:
		return 0
	}
}

type ghJob struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	Conclusion string   `json:"conclusion"`
	RunnerName string   `json:"runner_name"`
	Labels     []string `json:"labels"`
	Steps      []struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
	CheckRunURL string `json:"check_run_url"`
}

func (t *Timer) one(ctx context.Context, repo, workflow string, parent run) (JobResult, error) {
	res := JobResult{Repo: repo, Workflow: workflow, RunID: parent.ID}
	if parent.Status != "completed" {
		res.Result = running
		return res, nil
	}
	switch parent.Conclusion {
	case "success":
		res.Result = passed
		return res, nil
	case "skipped", "neutral", "":
		res.Result = skipped
		if parent.Conclusion == "" {
			res.Result = unread
			res.Error = "the run has no conclusion"
		}
		return res, nil
	}
	jobs, err := t.jobs(ctx, repo, parent.ID)
	if err != nil {
		res.Result = failed
		res.Error = err.Error()
		return res, nil
	}
	res.Result, res.Step, res.Error = fromJobs(parent.Conclusion, jobs)
	if res.Result == failed && res.Error == "" {
		msg, merr := t.firstError(ctx, repo, jobs)
		if merr != nil {
			res.Error = merr.Error()
		} else {
			res.Error = msg
		}
	}
	return res, nil
}

func fromJobs(conclusion string, jobs []ghJob) (result, step, err string) {
	var missed *ghJob
	for i := range jobs {
		j := &jobs[i]
		if name, ok := failedStep(j); ok {
			return failed, name, ""
		}
		if missed == nil && runnerMissed(*j) {
			missed = j
		}
	}
	if missed != nil {
		labels := strings.Join(missed.Labels, " ")
		if labels == "" {
			labels = "no label"
		}
		return noRunner, missed.Name, "no runner took it (" + labels + ")"
	}
	switch conclusion {
	case "success":
		return passed, "", ""
	case "skipped", "neutral":
		return skipped, "", ""
	case "cancelled":
		return failed, "", "cancelled"
	default:
		if conclusion == "" {
			return unread, "", "the run has no conclusion"
		}
		return failed, "", conclusion
	}
}

func failedStep(j *ghJob) (string, bool) {
	for _, s := range j.Steps {
		if s.Conclusion == "failure" || s.Conclusion == "timed_out" {
			return s.Name, true
		}
	}
	if (j.Conclusion == "failure" || j.Conclusion == "timed_out") && !runnerMissed(*j) {
		return j.Name, true
	}
	return "", false
}

// runnerMissed is a job that ended before any step because no runner took it.
// A skipped job, and a step that ran and failed, are not this.
func runnerMissed(j ghJob) bool {
	if j.RunnerName != "" {
		return false
	}
	switch j.Conclusion {
	case "cancelled", "startup_failure", "failure":
	default:
		return false
	}
	for _, s := range j.Steps {
		switch s.Conclusion {
		case "success", "failure", "timed_out":
			return false
		}
	}
	return true
}

func (t *Timer) jobs(ctx context.Context, repo string, id int64) ([]ghJob, error) {
	if id == 0 {
		return nil, fmt.Errorf("run has no id")
	}
	var page struct {
		Total int     `json:"total_count"`
		Jobs  []ghJob `json:"jobs"`
	}
	if err := t.get(ctx, fmt.Sprintf("/repos/%s/%s/actions/runs/%d/jobs?per_page=100", t.Owner, repo, id), &page); err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	if page.Total > len(page.Jobs) {
		return nil, fmt.Errorf("%d jobs, more than %d read", page.Total, len(page.Jobs))
	}
	return page.Jobs, nil
}

func (t *Timer) firstError(ctx context.Context, repo string, jobs []ghJob) (string, error) {
	for _, j := range jobs {
		if _, ok := failedStep(&j); !ok {
			continue
		}
		if msg := t.annotation(ctx, j.CheckRunURL); msg != "" {
			return msg, nil
		}
		if j.ID != 0 {
			if msg, err := t.jobLogLine(ctx, repo, j.ID); err != nil {
				return "", err
			} else if msg != "" {
				return msg, nil
			}
		}
	}
	return "no error message", nil
}

func (t *Timer) annotation(ctx context.Context, checkURL string) string {
	p := checkURL
	if i := strings.Index(p, "/repos/"); i >= 0 {
		p = p[i:]
	}
	if p == "" || !strings.Contains(p, "/check-runs/") {
		return ""
	}
	var notes []struct {
		Level   string `json:"annotation_level"`
		Message string `json:"message"`
	}
	if err := t.get(ctx, p+"/annotations", &notes); err != nil {
		return ""
	}
	for _, n := range notes {
		if n.Level == "failure" && strings.TrimSpace(n.Message) != "" {
			return oneLine(n.Message)
		}
	}
	for _, n := range notes {
		if strings.TrimSpace(n.Message) != "" {
			return oneLine(n.Message)
		}
	}
	return ""
}

func (t *Timer) jobLogLine(ctx context.Context, repo string, id int64) (string, error) {
	code, body, err := t.GitHub.Do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s/actions/jobs/%d/logs", t.Owner, repo, id), nil)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", nil
	}
	if len(body) > 1 && body[0] == 'P' && body[1] == 'K' {
		return "", nil
	}
	return firstFailingLine(string(body)), nil
}

func (t *Timer) followOns(ctx context.Context, j Job, parent run, now time.Time) ([]JobResult, error) {
	seen := map[int64]bool{}
	if parent.ID != 0 {
		seen[parent.ID] = true
	}
	var out []JobResult
	add := func(workflow string, child run) error {
		if child.ID != 0 && seen[child.ID] {
			return nil
		}
		if child.ID != 0 {
			seen[child.ID] = true
		}
		one, err := t.one(ctx, j.Repo, workflow, child)
		if err != nil {
			return err
		}
		one.Workflow = workflow
		one.Repo = ""
		out = append(out, one)
		return nil
	}
	others, err := t.repoRuns(ctx, j.Repo, "workflow_run", t.at(now, 0))
	if err != nil {
		return nil, err
	}
	var named []run
	for _, c := range others {
		if !relates(parent, c, j.Workflow) {
			continue
		}
		if sameWorkflow(c, j.Workflow) {
			if err := add(fileOf(c, j.Workflow), c); err != nil {
				return nil, err
			}
			continue
		}
		named = append(named, c)
	}
	if parent.Name != "" && len(named) > 0 {
		files := map[string]string{}
		for _, c := range named {
			file := strings.TrimPrefix(c.Path, ".github/workflows/")
			if file == "" || files[file] != "" {
				continue
			}
			text, ferr := t.workflowFile(ctx, j.Repo, file, c.HeadSHA)
			if ferr != nil {
				continue
			}
			files[file] = text
		}
		for _, c := range named {
			file := strings.TrimPrefix(c.Path, ".github/workflows/")
			if !listsParent(files[file], parent.Name) {
				continue
			}
			if err := add(file, c); err != nil {
				return nil, err
			}
		}
	}
	targets, err := t.dispatchTargets(ctx, j, parent)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		runs, err := t.workflowRuns(ctx, j.Repo, target, "workflow_dispatch", parent.Created)
		if err != nil {
			return nil, err
		}
		for _, c := range runs {
			if !dispatchedBy(parent, c) {
				continue
			}
			if err := add(target, c); err != nil {
				return nil, err
			}
		}
	}
	if len(out) > 10 {
		out = out[:10]
	}
	return out, nil
}

func relates(parent, child run, workflow string) bool {
	if child.ID != 0 && child.ID == parent.ID {
		return false
	}
	if child.Created.Before(parent.Created) && !parent.Created.IsZero() && !child.Created.IsZero() {
		return false
	}
	// A later run of the same file is the follow-on even when it builds
	// another commit. A different file must share the commit.
	if sameWorkflow(child, workflow) {
		return true
	}
	if parent.HeadSHA != "" && child.HeadSHA != "" && parent.HeadSHA != child.HeadSHA {
		return false
	}
	return true
}

func sameWorkflow(child run, workflow string) bool {
	return fileOf(child, "") == workflow || strings.HasSuffix(child.Path, "/"+workflow)
}

func fileOf(child run, fallback string) string {
	if base := path.Base(child.Path); base != "." && base != "/" && base != "" {
		return base
	}
	return fallback
}

func listsParent(text, parentName string) bool {
	if text == "" || parentName == "" {
		return false
	}
	for _, name := range workflowRunNames(text) {
		if strings.EqualFold(name, parentName) {
			return true
		}
	}
	return false
}

func dispatchedBy(parent, child run) bool {
	if child.Created.Before(parent.Created) && !parent.Created.IsZero() {
		return false
	}
	if parent.Status == "completed" && !parent.Updated.IsZero() && child.Created.After(parent.Updated.Add(2*time.Minute)) {
		return false
	}
	login := child.Actor.Login
	if login == "" {
		login = child.Trigger.Login
	}
	return strings.Contains(login, "github-actions")
}

func (t *Timer) dispatchTargets(ctx context.Context, j Job, parent run) ([]string, error) {
	text, err := t.workflowFile(ctx, j.Repo, j.Workflow, parent.HeadSHA)
	if err != nil {
		// No file means no dispatch to find, not a failed reading of the run.
		return nil, nil
	}
	targets := dispatchCalls(text)
	var n int
	for _, p := range scriptPaths(text) {
		if n == 8 {
			break
		}
		n++
		body, serr := t.workflowFile(ctx, j.Repo, p, parent.HeadSHA)
		if serr != nil {
			continue
		}
		targets = append(targets, dispatchCalls(body)...)
	}
	return unique(targets), nil
}

func (t *Timer) workflowFile(ctx context.Context, repo, file, ref string) (string, error) {
	if ref == "" {
		ref = "main"
	}
	var f struct {
		Content string `json:"content"`
	}
	if !strings.Contains(file, "/") {
		file = ".github/workflows/" + file
	}
	p := fmt.Sprintf("/repos/%s/%s/contents/%s?ref=%s", t.Owner, repo, file, url.QueryEscape(ref))
	if err := t.get(ctx, p, &f); err != nil {
		return "", err
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (t *Timer) repoRuns(ctx context.Context, repo, event string, since time.Time) ([]run, error) {
	return t.listRuns(ctx, fmt.Sprintf("/repos/%s/%s/actions/runs?%s", t.Owner, repo, runQuery(event, since)), repo+" runs")
}

func (t *Timer) workflowRuns(ctx context.Context, repo, workflow, event string, since time.Time) ([]run, error) {
	return t.listRuns(ctx, fmt.Sprintf("/repos/%s/%s/actions/workflows/%s/runs?%s", t.Owner, repo, url.PathEscape(workflow), runQuery(event, since)), repo+" "+workflow)
}

func runQuery(event string, since time.Time) string {
	q := url.Values{
		"event":                 {event},
		"exclude_pull_requests": {"true"},
		"per_page":              {"100"},
	}
	if !since.IsZero() {
		q.Set("created", ">="+since.UTC().Format("2006-01-02T15:04:05Z"))
	}
	return q.Encode()
}

func (t *Timer) listRuns(ctx context.Context, path, what string) ([]run, error) {
	var page struct {
		Total int   `json:"total_count"`
		Runs  []run `json:"workflow_runs"`
	}
	if err := t.get(ctx, path, &page); err != nil {
		return nil, fmt.Errorf("list %s: %w", what, err)
	}
	if page.Total > len(page.Runs) {
		return nil, fmt.Errorf("%s: %d runs, more than %d read", what, page.Total, len(page.Runs))
	}
	return page.Runs, nil
}

var (
	dispatchCall = regexp.MustCompile(`\bgh\s+workflow\s+run\s+(\S+)`)
	tokenLike    = regexp.MustCompile(`\b(?:ghp_|github_pat_|gho_|AKIA)[A-Za-z0-9_]+`)
)

func dispatchCalls(text string) []string {
	var out []string
	for _, m := range dispatchCall.FindAllStringSubmatch(text, -1) {
		name := strings.Trim(m[1], `"'`)
		if name != "" && !strings.Contains(name, "$") {
			out = append(out, name)
		}
	}
	return out
}

func scriptPaths(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.HasPrefix(trim, "run:") {
			trim = strings.TrimSpace(strings.TrimPrefix(trim, "run:"))
		}
		if strings.HasPrefix(trim, "|") || strings.HasPrefix(trim, ">") {
			continue
		}
		if p, ok := cleanScript(trim); ok {
			out = append(out, p)
		}
	}
	return unique(out)
}

func cleanScript(s string) (string, bool) {
	if strings.ContainsAny(s, " \t$|&;<>") || strings.Contains(s, "..") || strings.HasPrefix(s, "/") {
		return "", false
	}
	if !strings.HasSuffix(s, ".sh") {
		return "", false
	}
	return s, true
}

func workflowRunNames(text string) []string {
	lines := strings.Split(text, "\n")
	var out []string
	in := false
	base := 0
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if strings.HasPrefix(trim, "workflow_run:") {
			in, base = true, indent
			continue
		}
		if !in {
			continue
		}
		if indent <= base {
			in = false
			continue
		}
		if !strings.HasPrefix(trim, "workflows:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trim, "workflows:"))
		rest = strings.Trim(rest, "[]")
		if rest != "" {
			for _, part := range strings.Split(rest, ",") {
				if n := unquote(strings.TrimSpace(part)); n != "" {
					out = append(out, n)
				}
			}
		}
		for _, next := range lines[i+1:] {
			nt := strings.TrimSpace(next)
			if nt == "" || strings.HasPrefix(nt, "#") {
				continue
			}
			ni := len(next) - len(strings.TrimLeft(next, " "))
			if ni <= indent || !strings.HasPrefix(nt, "- ") {
				break
			}
			if n := unquote(strings.TrimSpace(strings.TrimPrefix(nt, "- "))); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

func unquote(s string) string {
	if len(s) > 1 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func joinErr(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

var failLine = regexp.MustCompile(`##\[error\]|--- FAIL|\bFAIL\b|(?i:\berror\b)|\bfatal:|^panic:`)

func firstFailingLine(log string) string {
	var fallback string
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "##[group]") || strings.HasPrefix(line, "##[endgroup]") {
			continue
		}
		if strings.HasPrefix(line, "##[error]") {
			return oneLine(strings.TrimPrefix(line, "##[error]"))
		}
		if failLine.MatchString(line) {
			return oneLine(line)
		}
		if fallback == "" {
			fallback = line
		}
	}
	return oneLine(fallback)
}

func oneLine(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	s = tokenLike.ReplaceAllString(s, "***")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Faults are the failures and no-runner jobs the owner is told of, once each
// by run id. A skipped, passed, running or never-started job is not one.
func Faults(results []JobResult) []JobResult {
	var out []JobResult
	seen := map[int64]bool{}
	add := func(r JobResult) {
		if r.Result != failed && r.Result != noRunner {
			return
		}
		if r.RunID != 0 && seen[r.RunID] {
			return
		}
		if r.RunID != 0 {
			seen[r.RunID] = true
		}
		out = append(out, r)
	}
	for _, r := range results {
		add(r)
		for _, f := range r.Follow {
			f.Repo = r.Repo
			add(f)
		}
	}
	return out
}
