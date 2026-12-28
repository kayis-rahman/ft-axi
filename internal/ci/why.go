package ci

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Check is one check on a pull request's head.
type Check struct {
	Name string
	// Result is the conclusion, or what it is doing while it has none.
	Result string
	// Job is the GitHub Actions job's id, Circle a CircleCI job's address.
	Job    int64
	Circle string
	// App is who reported a check that is neither.
	App, URL string
	runID    int64
}

// Failed reports whether the check ran and did not pass.
func (c Check) Failed() bool {
	switch c.Result {
	case "failure", "timed_out", "startup_failure", "action_required", "error":
		return true
	}
	return false
}

// Pull is a pull request's head and its checks.
type Pull struct {
	Repo, SHA string
	Number    int
	Checks    []Check
}

var (
	actionsURL = regexp.MustCompile(`/actions/runs/(\d+)/job/(\d+)`)
	// A status links a job by its number or by its id.
	circleURL = regexp.MustCompile(`^https://(app\.)?circleci\.com/(gh/[^/?]+/[^/?]+/\d+|workflow/[^/?]+/job/[0-9a-f-]+|pipelines/[^?]+/jobs/\d+)`)
)

// Checks reads the checks of a pull request's head: GitHub's check runs, and
// the commit statuses CircleCI reports.
func (c *Client) Checks(ctx context.Context, repo string, number int) (Pull, error) {
	p := Pull{Repo: repo, Number: number}
	var pull struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := c.github(ctx, fmt.Sprintf("repos/%s/pulls/%d", repo, number), &pull); err != nil {
		return p, err
	}
	p.SHA = pull.Head.SHA
	var runs struct {
		Total int `json:"total_count"`
		Runs  []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			Details    string `json:"details_url"`
			App        struct {
				Slug string `json:"slug"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	if err := c.github(ctx, fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=%d", repo, p.SHA, pageSize), &runs); err != nil {
		return p, err
	}
	if runs.Total > len(runs.Runs) {
		return p, fmt.Errorf("%d check runs, more than the %d this reads", runs.Total, pageSize)
	}
	for _, r := range runs.Runs {
		check := Check{Name: r.Name, Result: r.Conclusion, App: r.App.Slug, URL: r.Details}
		if check.Result == "" {
			check.Result = r.Status
		}
		if m := actionsURL.FindStringSubmatch(r.Details); m != nil {
			check.runID, _ = strconv.ParseInt(m[1], 10, 64)
			check.Job, _ = strconv.ParseInt(m[2], 10, 64)
		} else {
			check.Circle = circleURL.FindString(r.Details)
		}
		p.Checks = append(p.Checks, check)
	}
	var status struct {
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
			Target  string `json:"target_url"`
		} `json:"statuses"`
	}
	if err := c.github(ctx, fmt.Sprintf("repos/%s/commits/%s/status?per_page=%d", repo, p.SHA, pageSize), &status); err != nil {
		return p, err
	}
	for _, s := range status.Statuses {
		p.Checks = append(p.Checks, Check{Name: s.Context, Result: s.State, App: "commit status", URL: s.Target, Circle: circleURL.FindString(s.Target)})
	}
	return p, nil
}

// Match keeps the checks whose name holds want, or the one named exactly that.
func Match(checks []Check, want string) []Check {
	if want == "" {
		return checks
	}
	var found []Check
	for _, c := range checks {
		if strings.EqualFold(c.Name, want) {
			return []Check{c}
		}
		if strings.Contains(strings.ToLower(c.Name), strings.ToLower(want)) {
			found = append(found, c)
		}
	}
	return found
}

// Explanation is where a check ran and what decided it.
type Explanation struct {
	RanOn, Why string
	// Runner, File, RunsOn, If and Vars are the rule behind Why, where the check
	// is a GitHub job.
	Runner, File, RunsOn, If string
	Vars                     []Variable
}

// Variable is a repository variable a job's rule reads, as it is now.
type Variable struct {
	Name, Value string
	Set         bool
	Updated     time.Time
}

// Why explains each check, in order. One that cannot be read says so in its
// row, and in the unread list.
func (c *Client) Why(ctx context.Context, repo string, checks []Check) ([]Explanation, []Unread) {
	r := reader{c: c, repo: repo, runs: map[int64]*runData{}, vars: map[string]Variable{}, files: map[string]string{}}
	out := make([]Explanation, len(checks))
	var unread []Unread
	for i, check := range checks {
		var err error
		switch {
		case check.Job != 0:
			out[i], err = r.actions(ctx, check)
		case check.Circle != "":
			out[i], err = c.circleWhy(ctx, check.Circle)
		default:
			out[i] = Explanation{RanOn: check.App, Why: "reported by " + check.App}
		}
		if err != nil {
			out[i].Why = "unread"
			unread = append(unread, Unread{check.Name, err.Error()})
		}
	}
	return out, unread
}

// reader keeps what several checks of one pull request share.
type reader struct {
	c     *Client
	repo  string
	runs  map[int64]*runData
	vars  map[string]Variable
	files map[string]string
}

type runData struct {
	run  workflowRun
	jobs []job
}

func (r *reader) run(ctx context.Context, id int64) (*runData, error) {
	if d := r.runs[id]; d != nil {
		return d, nil
	}
	d := &runData{}
	if err := r.c.github(ctx, fmt.Sprintf("repos/%s/actions/runs/%d", r.repo, id), &d.run); err != nil {
		return nil, err
	}
	var err error
	if d.jobs, err = r.c.jobs(ctx, r.repo, id); err != nil {
		return nil, err
	}
	r.runs[id] = d
	return d, nil
}

func (r *reader) file(ctx context.Context, path, ref string) (string, error) {
	key := path + "@" + ref
	if text, ok := r.files[key]; ok {
		return text, nil
	}
	var content struct {
		Content string `json:"content"`
	}
	if err := r.c.github(ctx, fmt.Sprintf("repos/%s/contents/%s?ref=%s", r.repo, path, ref), &content); err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(content.Content, "\n", ""))
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	r.files[key] = string(raw)
	return string(raw), nil
}

func (r *reader) variable(ctx context.Context, name string) (Variable, error) {
	if v, ok := r.vars[name]; ok {
		return v, nil
	}
	var found struct {
		Value   string    `json:"value"`
		Updated time.Time `json:"updated_at"`
	}
	err := r.c.github(ctx, fmt.Sprintf("repos/%s/actions/variables/%s", r.repo, name), &found)
	if err != nil && !notFound(err) {
		return Variable{}, err
	}
	v := Variable{Name: name, Value: found.Value, Set: err == nil, Updated: found.Updated}
	r.vars[name] = v
	return v, nil
}

var varName = regexp.MustCompile(`\bvars\.([A-Za-z_][A-Za-z0-9_]*)`)

func (r *reader) actions(ctx context.Context, check Check) (Explanation, error) {
	var e Explanation
	d, err := r.run(ctx, check.runID)
	if err != nil {
		return e, err
	}
	i := slices.IndexFunc(d.jobs, func(j job) bool { return j.ID == check.Job })
	if i < 0 {
		return e, fmt.Errorf("run %d has no job %d in its latest attempt", check.runID, check.Job)
	}
	j := d.jobs[i]
	e.RanOn, e.Runner, e.File = ranOn(j), j.RunnerName, d.run.Path
	// A run's path can carry "@ref" after the file.
	e.File, _, _ = strings.Cut(e.File, "@")
	text, err := r.file(ctx, e.File, d.run.HeadSHA)
	if err != nil {
		return e, err
	}
	rule, ok := jobRule(text, j.Name)
	if !ok {
		e.Why = "no job of this name in " + e.File
		return e, nil
	}
	e.RunsOn, e.If = rule.runsOn, rule.cond
	read := rule.runsOn
	if j.Conclusion == "skipped" {
		read = rule.cond
	}
	var said []string
	for _, m := range varName.FindAllStringSubmatch(read, -1) {
		if slices.ContainsFunc(e.Vars, func(v Variable) bool { return v.Name == m[1] }) {
			continue
		}
		v, err := r.variable(ctx, m[1])
		if err != nil {
			return e, err
		}
		e.Vars = append(e.Vars, v)
		switch {
		case !v.Set:
			said = append(said, v.Name+" is unset")
		case v.Updated.After(j.Created):
			// The job chose its runner from the value it saw when it was queued.
			said = append(said, fmt.Sprintf("%s is %s now, changed %s after this job was queued", v.Name, v.Value, day(v.Updated)))
		default:
			said = append(said, fmt.Sprintf("%s=%s since %s", v.Name, v.Value, day(v.Updated)))
		}
	}
	switch {
	case j.Conclusion == "skipped" && rule.cond == "":
		e.Why = "skipped: a job it needs did not pass"
	case j.Conclusion == "skipped":
		e.Why = "skipped: its if is " + rule.cond
		if len(said) > 0 {
			e.Why += "; " + strings.Join(said, ", ")
		}
	case rule.runsOn == "":
		e.Why = "it calls a reusable workflow, which picks the runner"
	case len(said) > 0:
		e.Why = "runs-on reads " + strings.Join(said, ", ")
	case strings.Contains(rule.runsOn, "${{"):
		e.Why = "runs-on is worked out from the event, reading no variable"
	default:
		e.Why = "runs-on is fixed in " + e.File
	}
	return e, nil
}

func day(t time.Time) string { return t.Local().Format("2 Jan") }

func ranOn(j job) string {
	kind, labels := "GitHub-hosted", j.Labels
	if slices.Contains(labels, "self-hosted") {
		kind = "self-hosted"
		labels = slices.DeleteFunc(slices.Clone(labels), func(l string) bool { return l == "self-hosted" })
	}
	switch {
	case j.Conclusion == "skipped":
		return "not run"
	case j.Status == "queued" || j.Status == "waiting" || j.Status == "pending":
		return fmt.Sprintf("waiting for %s (%s)", kind, strings.Join(labels, " "))
	case j.RunnerName == "" && len(j.Steps) == 0:
		return fmt.Sprintf("no runner took it (%s %s)", kind, strings.Join(labels, " "))
	}
	return fmt.Sprintf("%s (%s)", kind, strings.Join(labels, " "))
}

type rule struct{ runsOn, cond string }

// unquote takes the quotes off a value written in them, and no other quote.
func unquote(s string) string {
	if len(s) > 1 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// jobRule finds the job in a workflow by the name GitHub shows for it and
// returns its runs-on and if as written. It reads the layout workflow files
// use, not all of YAML.
func jobRule(workflow, name string) (rule, bool) {
	// A matrix job is "name (values)", a called one "caller / job".
	name, _, _ = strings.Cut(name, " / ")
	type block struct {
		key    string
		fields map[string]string
	}
	var jobs []block
	inJobs, keyIndent, fieldIndent, field := false, 0, 0, ""
	for _, line := range strings.Split(workflow, "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			inJobs, keyIndent = strings.HasPrefix(text, "jobs:"), 0
			continue
		}
		if !inJobs {
			continue
		}
		if keyIndent == 0 {
			keyIndent = indent
		}
		switch {
		case indent == keyIndent:
			key, _, _ := strings.Cut(text, ":")
			jobs, fieldIndent = append(jobs, block{key, map[string]string{}}), 0
		case len(jobs) == 0:
		case fieldIndent == 0 || indent <= fieldIndent:
			fieldIndent = indent
			key, value, _ := strings.Cut(text, ":")
			field = key
			value, _, _ = strings.Cut(strings.TrimSpace(value), " #")
			if strings.HasPrefix(value, ">") || strings.HasPrefix(value, "|") {
				value = ""
			}
			jobs[len(jobs)-1].fields[field] = unquote(value)
		default:
			f := jobs[len(jobs)-1].fields
			f[field] = strings.TrimSpace(f[field] + " " + text)
		}
	}
	var found *block
	for i, b := range jobs {
		shown := b.fields["name"]
		if shown == "" || strings.Contains(shown, "${{") {
			shown = b.key
		}
		if name == shown {
			found = &jobs[i]
			break
		}
		if strings.HasPrefix(name, shown+" (") && found == nil {
			found = &jobs[i]
		}
	}
	if found == nil {
		return rule{}, false
	}
	return rule{found.fields["runs-on"], found.fields["if"]}, true
}

type circleJobData struct {
	PipelineID string `json:"pipeline_id"`
	Errors     []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func (c *Client) circleData(ctx context.Context, url string) (circleJobData, error) {
	var d circleJobData
	raw, err := c.Run(ctx, "circleci", "job", "get", url, "--json")
	if err != nil {
		return d, err
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return d, fmt.Errorf("circleci output: %w", err)
	}
	return d, nil
}

func (c *Client) circleWhy(ctx context.Context, url string) (Explanation, error) {
	e := Explanation{RanOn: "CircleCI"}
	d, err := c.circleData(ctx, url)
	if err != nil {
		return e, err
	}
	var pipeline struct {
		Trigger struct {
			Type string `json:"type"`
		} `json:"trigger"`
	}
	if err := c.circle(ctx, "api/v2/pipeline/"+d.PipelineID, &pipeline); err != nil {
		return e, err
	}
	switch pipeline.Trigger.Type {
	case "api":
		e.Why = "its pipeline was started through the API, as a router does"
	case "webhook":
		e.Why = "its pipeline was started by CircleCI's own GitHub webhook"
	default:
		e.Why = fmt.Sprintf("its pipeline was started by %q", pipeline.Trigger.Type)
	}
	for _, m := range d.Errors {
		e.Why += "; " + m.Message
	}
	return e, nil
}
