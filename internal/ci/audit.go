package ci

// The audit compares what a repository's workflows would run with the stage
// table its project instructions hold (docs/ci.md). It reads the default branch
// through gh and changes nothing.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Stages are when a check can run, in the order a change meets them. The first
// three gate or follow every merge; running there when the table does not say so
// is a miss.
var Stages = []string{"push", "batch", "main", "nightly", "release", "manual", "after"}

const (
	stagePush, stageBatch, stageMain = "push", "batch", "main"
	// batchBranch starts the head of a pull request that tests several changes
	// together.
	batchBranch = "infinitary-batch/"
)

// sizes are the labels the self-hosted pool books a job by.
var sizes = []string{"small", "medium", "large"}

// setupActions fetch a toolchain into the job when the runner has none cached,
// and a pool runner that starts fresh for every job has only what Kept holds.
var setupActions = []string{"actions/setup-go", "actions/setup-node", "actions/setup-java", "actions/setup-dotnet", "actions/setup-python", "google-github-actions/setup-gcloud", "ruby/setup-ruby"}

var installs = regexp.MustCompile(`(?m)(^|[;&|]\s*)\s*(brew install|npm (install|i) (\S+ )*(-g|--global)|npm (-g|--global) (install|i)|pip3? install)\b`)

// Job is one workflow job and the stages it can run on.
type Job struct {
	// Check is "workflow-file / job-id".
	Check  string
	Stages []string
	// Sizes are the size labels of its pool runners, by stage: an event can
	// pick another runner.
	Sizes map[string][]string
}

// Miss is one way a repository does not keep to its stage table or the pool's rules.
type Miss struct{ Check, Miss, Detail string }

// Report is one repository's audit.
type Report struct {
	Repo   string
	Jobs   []Job
	Misses []Miss
	// Stale are table rows that match no job or step.
	Stale  []string
	Unread []Unread
}

type workflow struct {
	file string
	// on holds the triggers by name.
	on    map[string]any
	ids   []string
	jobs  map[string]*workflowJob
	calls []caller
}

type workflowJob struct {
	If     string         `yaml:"if"`
	RunsOn any            `yaml:"runs-on"`
	Needs  any            `yaml:"needs"`
	Uses   string         `yaml:"uses"`
	With   map[string]any `yaml:"with"`
	Steps  []step         `yaml:"steps"`
}

type step struct {
	Name string         `yaml:"name"`
	Uses string         `yaml:"uses"`
	Run  string         `yaml:"run"`
	If   string         `yaml:"if"`
	With map[string]any `yaml:"with"`
}

type caller struct {
	w   *workflow
	job string
}

func parseWorkflow(file, text string) (*workflow, error) {
	var raw struct {
		On   any       `yaml:"on"`
		Jobs yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(text), &raw); err != nil {
		return nil, err
	}
	w := &workflow{file: file, on: map[string]any{}, jobs: map[string]*workflowJob{}}
	switch on := raw.On.(type) {
	case string:
		w.on[on] = nil
	case []any:
		for _, e := range on {
			w.on[fmt.Sprint(e)] = nil
		}
	case map[string]any:
		w.on = on
	}
	for i := 0; i+1 < len(raw.Jobs.Content); i += 2 {
		id := raw.Jobs.Content[i].Value
		j := &workflowJob{}
		if err := raw.Jobs.Content[i+1].Decode(j); err != nil {
			return nil, fmt.Errorf("job %s: %w", id, err)
		}
		w.ids = append(w.ids, id)
		w.jobs[id] = j
	}
	return w, nil
}

// event is one way a stage starts a workflow.
type event struct {
	stage   string
	context map[string]any
}

func eventContext(name, ref, head string, nightly any) map[string]any {
	refName := ref[strings.LastIndex(ref, "/")+1:]
	return map[string]any{
		"github.event_name": name, "github.ref": ref, "github.ref_name": refName, "github.head_ref": head,
		"inputs.nightly": nightly, "github.event.inputs.nightly": nightly,
	}
}

func mapping(v any) map[string]any { m, _ := v.(map[string]any); return m }

// events are the ways w starts by its own triggers.
func (w *workflow) events() []event {
	var out []event
	add := func(stage string, c map[string]any) { out = append(out, event{stage, c}) }
	for name, v := range w.on {
		switch name {
		case "pull_request", "pull_request_target", "merge_group":
			add(stagePush, eventContext(name, "refs/pull/1/merge", "change", nil))
			add(stageBatch, eventContext(name, "refs/pull/1/merge", batchBranch+"x", nil))
		case "push":
			m := mapping(v)
			_, tags := m["tags"]
			_, branches := m["branches"]
			if tags {
				add("release", eventContext("push", "refs/tags/v1", "", nil))
			}
			if branches || !tags {
				add(stageMain, eventContext("push", "refs/heads/main", "", nil))
			}
		case "schedule":
			add("nightly", eventContext(name, "refs/heads/main", "", nil))
		case "release":
			add("release", eventContext(name, "refs/tags/v1", "", nil))
		case "workflow_run":
			add("after", eventContext(name, "refs/heads/main", "", nil))
		case "workflow_call":
		case "workflow_dispatch":
			// A nightly timer starts a workflow by hand and says so in this input.
			if _, ok := mapping(mapping(v)["inputs"])["nightly"]; ok {
				add("nightly", eventContext(name, "refs/heads/main", "", true))
			}
			add("manual", eventContext(name, "refs/heads/main", "", false))
		default:
			add("manual", eventContext(name, "refs/heads/main", "", nil))
		}
	}
	return out
}

// runner is one label set a job can be given, under one set of values.
type runner struct {
	labels []string
	env    map[string]any
}

// outcome is what a job can do on one event.
type outcome struct {
	stage   string
	runners []runner
	// picked is false where runs-on could not be read.
	picked bool
}

var statusFunction = regexp.MustCompile(`\b(always|cancelled|failure)\(`)

func stringList(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil
			}
			out = append(out, s)
		}
		return out
	}
	return nil
}

var arrayLiteral = regexp.MustCompile(`'(\[[^']*\])'`)

// labels are the label sets runs-on gives under env.
func labels(runsOn any, env map[string]any) (sets [][]string, ok bool) {
	switch x := runsOn.(type) {
	case map[string]any:
		return labels(x["labels"], env)
	case []any:
		var set []string
		for _, e := range x {
			one, ok := labels(e, env)
			if !ok || len(one) != 1 {
				return nil, false
			}
			set = append(set, one[0]...)
		}
		return [][]string{set}, true
	case string:
		if !strings.Contains(x, "${{") {
			return [][]string{{x}}, true
		}
		if set := stringList(parseExpression(x).eval(env)); set != nil {
			return [][]string{set}, true
		}
		// Every array written in it is one it might pick.
		for _, m := range arrayLiteral.FindAllStringSubmatch(x, -1) {
			var set []string
			if json.Unmarshal([]byte(m[1]), &set) == nil {
				sets = append(sets, set)
			}
		}
		return sets, len(sets) > 0
	}
	return nil, false
}

var enumerated = regexp.MustCompile(`^(vars|inputs|needs)\.|^github\.event\.inputs\.`)

// assignments are the values to try for the repository variables, inputs and
// job outputs that the expressions read: each string they are compared with, and
// none of them.
func assignments(base map[string]any, texts []string) []map[string]any {
	var refs, values []string
	for _, text := range texts {
		if !strings.Contains(text, "${{") && !strings.ContainsAny(text, "=!&|") {
			continue
		}
		walk(parseExpression(text), func(e expression) {
			if r, ok := e.(ref); ok && enumerated.MatchString(r.name) {
				if _, set := base[r.name]; (!set || base[r.name] == nil) && !slices.Contains(refs, r.name) {
					refs = append(refs, r.name)
				}
			}
			if b, ok := e.(binary); ok {
				for _, side := range []expression{b.a, b.b} {
					if l, ok := side.(literal); ok {
						if s, ok := l.v.(string); ok && s != "" && !slices.Contains(values, s) {
							values = append(values, s)
						}
					}
				}
			}
		})
	}
	out := []map[string]any{base}
	// Past this many the values stay unknown, which counts as possibly true.
	const most = 4096
	for _, name := range refs {
		if len(out)*(len(values)+1) > most {
			break
		}
		var next []map[string]any
		for _, env := range out {
			for _, v := range append([]string{""}, values...) {
				m := make(map[string]any, len(env)+1)
				for k, x := range env {
					m[k] = x
				}
				m[name] = v
				next = append(next, m)
			}
		}
		out = next
	}
	return out
}

func possible(cond string, env map[string]any) bool {
	if cond == "" {
		return true
	}
	is, known := truthy(parseExpression(cond).eval(env))
	return is || !known
}

// runs are what each job of w can do, by job id.
func (w *workflow) runs() map[string][]outcome {
	out := map[string][]outcome{}
	var events []event
	events = append(events, w.events()...)
	// A called workflow runs when its caller's job does, with the caller's inputs.
	for _, c := range w.calls {
		j := c.w.jobs[c.job]
		for _, r := range c.w.runs()[c.job] {
			for _, on := range r.runners {
				env := map[string]any{}
				for k, v := range on.env {
					if !strings.HasPrefix(k, "inputs.") {
						env[k] = v
					}
				}
				for name, def := range mapping(mapping(w.on["workflow_call"])["inputs"]) {
					env["inputs."+name] = mapping(def)["default"]
				}
				for name, v := range j.With {
					if s, ok := v.(string); ok && strings.Contains(s, "${{") {
						v = parseExpression(s).eval(on.env)
					}
					env["inputs."+name] = v
				}
				events = append(events, event{r.stage, env})
			}
		}
	}

	// One that only other repositories call is judged with its inputs' defaults.
	if call, ok := w.on["workflow_call"]; ok && len(events) == 0 && len(w.calls) == 0 {
		env := eventContext("workflow_call", "refs/heads/main", "", nil)
		for name, def := range mapping(mapping(call)["inputs"]) {
			env["inputs."+name] = mapping(def)["default"]
		}
		events = append(events, event{"after", env})
	}

	var visit func(id string, seen map[string]bool)
	visit = func(id string, seen map[string]bool) {
		j := w.jobs[id]
		if _, done := out[id]; done || j == nil || seen[id] {
			return
		}
		seen[id] = true
		needs := stringList(j.Needs)
		for _, n := range needs {
			visit(n, seen)
		}
		texts := []string{j.If}
		if s, ok := j.RunsOn.(string); ok {
			texts = append(texts, s)
		}
		for _, s := range j.Steps {
			texts = append(texts, s.If)
		}
		var runs []outcome
		for _, e := range events {
			// A job whose need is skipped is skipped too, unless its if says otherwise.
			skipped := !statusFunction.MatchString(j.If) && slices.ContainsFunc(needs, func(n string) bool {
				return w.jobs[n] != nil && !slices.ContainsFunc(out[n], func(r outcome) bool { return r.stage == e.stage })
			})
			if skipped {
				continue
			}
			r := outcome{stage: e.stage, picked: true}
			for _, env := range assignments(e.context, texts) {
				if !possible(j.If, env) {
					continue
				}
				if j.Uses != "" {
					r.runners = append(r.runners, runner{env: env})
					continue
				}
				sets, ok := labels(j.RunsOn, env)
				if !ok {
					r.picked = false
					r.runners = append(r.runners, runner{env: env})
					continue
				}
				for _, set := range sets {
					r.runners = append(r.runners, runner{set, env})
				}
			}
			if len(r.runners) > 0 {
				runs = append(runs, r)
			}
		}
		out[id] = runs
	}
	for _, id := range w.ids {
		visit(id, map[string]bool{})
	}
	return out
}

func order(stages []string) []string {
	var out []string
	for _, s := range Stages {
		if slices.Contains(stages, s) {
			out = append(out, s)
		}
	}
	return out
}

func stagesOf(runs []outcome, cond string) []string {
	var out []string
	for _, r := range runs {
		if slices.ContainsFunc(r.runners, func(on runner) bool { return possible(cond, on.env) }) {
			out = append(out, r.stage)
		}
	}
	return order(out)
}

// row is one line of a stage table.
type row struct {
	file, job, step string
	stages          []string
}

func (r row) String() string {
	s := r.file + " / " + r.job
	if r.step != "" {
		s += " / " + r.step
	}
	return s
}

var heading = regexp.MustCompile(`(?i)^#{1,6}\s+CI stages\s*$`)

// stageTable reads the first table under a "CI stages" heading. found is false
// where there is none.
func stageTable(text string) (rows []row, bad []string, found bool) {
	inSection, check, stages := false, -1, -1
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			if found {
				break
			}
			inSection = heading.MatchString(line)
			continue
		}
		if !inSection || !strings.HasPrefix(line, "|") {
			if found && line == "" {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(strings.ReplaceAll(cells[i], "`", ""))
		}
		if !found {
			for i, c := range cells {
				switch strings.ToLower(c) {
				case "check":
					check = i
				case "stages":
					stages = i
				}
			}
			found = check >= 0 && stages >= 0
			continue
		}
		if strings.Trim(line, "|-: ") == "" || check >= len(cells) || stages >= len(cells) {
			continue
		}
		parts := strings.SplitN(cells[check], " / ", 3)
		if len(parts) < 2 {
			bad = append(bad, cells[check]+": the check is not \"workflow-file / job-id\"")
			continue
		}
		r := row{file: path.Base(parts[0]), job: parts[1]}
		if len(parts) == 3 {
			r.step = parts[2]
		}
		for _, s := range strings.Split(cells[stages], ",") {
			s = strings.ToLower(strings.TrimSpace(s))
			if !slices.Contains(Stages, s) {
				bad = append(bad, fmt.Sprintf("%s: %q is not a stage", cells[check], s))
				continue
			}
			r.stages = append(r.stages, s)
		}
		rows = append(rows, r)
	}
	return rows, bad, found
}

// extra are the gating stages a check runs on that its rows do not list. A
// check listed for a push also runs on the batch, which is the wider gate.
func extra(runs, listed []string) []string {
	var out []string
	for _, s := range runs {
		if s != stagePush && s != stageBatch && s != stageMain {
			continue
		}
		if !slices.Contains(listed, s) && !(s == stageBatch && slices.Contains(listed, stagePush)) {
			out = append(out, s)
		}
	}
	return out
}

// onMac adds what a step's if can read of the pool's runner, which is a Mac.
func onMac(env map[string]any) map[string]any {
	out := maps.Clone(env)
	out["runner.os"] = "macOS"
	return out
}

// judge compares the workflows with the table. Labels in other name
// self-hosted runners that are not the pool.
func judge(report *Report, workflows []*workflow, instructions []string, other []string, kept Kept, read func(string) (string, bool)) {
	byFile := map[string]*workflow{}
	for _, w := range workflows {
		byFile[w.file] = w
	}
	for _, w := range workflows {
		for _, id := range w.ids {
			used, ok := strings.CutPrefix(w.jobs[id].Uses, "./.github/workflows/")
			if target := byFile[used]; ok && target != nil && target != w {
				target.calls = append(target.calls, caller{w, id})
			} else if w.jobs[id].Uses != "" && target == nil {
				report.Unread = append(report.Unread, Unread{w.file + " / " + id, "calls a workflow this does not read: " + w.jobs[id].Uses})
			}
		}
	}

	var rows []row
	var bad []string
	found := false
	for _, text := range instructions {
		if rows, bad, found = stageTable(text); found {
			break
		}
	}
	if !found {
		report.Misses = append(report.Misses, Miss{"", "no stage table", "no table with Check and Stages columns under a \"CI stages\" heading"})
	}
	for _, b := range bad {
		report.Misses = append(report.Misses, Miss{"", "bad table row", b})
	}

	used := make([]bool, len(rows))
	for _, w := range workflows {
		runs := w.runs()
		for _, id := range w.ids {
			j, check := w.jobs[id], w.file+" / "+id
			job := Job{Check: check, Stages: stagesOf(runs[id], ""), Sizes: map[string][]string{}}
			var unsized, unpicked bool
			pool := map[string][]runner{}
			for _, r := range runs[id] {
				unpicked = unpicked || !r.picked
				for _, on := range r.runners {
					if !slices.Contains(on.labels, "self-hosted") || slices.ContainsFunc(on.labels, func(l string) bool { return slices.Contains(other, l) }) {
						continue
					}
					pool[r.stage] = append(pool[r.stage], on)
					i := slices.IndexFunc(on.labels, func(l string) bool { return slices.Contains(sizes, l) })
					if i < 0 {
						unsized = true
					} else if !slices.Contains(job.Sizes[r.stage], on.labels[i]) {
						job.Sizes[r.stage] = append(job.Sizes[r.stage], on.labels[i])
						slices.Sort(job.Sizes[r.stage])
					}
				}
			}
			report.Jobs = append(report.Jobs, job)
			if unpicked {
				report.Unread = append(report.Unread, Unread{check, "its runs-on could not be worked out, so its size and setup are not judged"})
			}
			if unsized {
				report.Misses = append(report.Misses, Miss{check, "no size label", "a pool runner it can get has none of " + strings.Join(sizes, ", ")})
			}

			var downloads []string
			for _, s := range j.Steps {
				onPool := false
				for _, runners := range pool {
					onPool = onPool || slices.ContainsFunc(runners, func(on runner) bool { return possible(s.If, onMac(on.env)) })
				}
				if !onPool {
					continue
				}
				action, _, _ := strings.Cut(s.Uses, "@")
				what := ""
				if slices.Contains(setupActions, action) && !kept.holds(s.Uses, s.With, read) {
					what = action
				} else if m := installs.FindStringSubmatch(s.Run); m != nil {
					what = m[2]
				}
				if what != "" && !slices.Contains(downloads, what) {
					downloads = append(downloads, what)
				}
			}
			if len(downloads) > 0 {
				report.Misses = append(report.Misses, Miss{check, "tools downloaded per job", strings.Join(downloads, ", ")})
			}

			if !found {
				continue
			}
			listed := false
			for i, r := range rows {
				if r.file != w.file || r.job != id {
					continue
				}
				if r.step == "" {
					used[i], listed = true, true
					if more := extra(job.Stages, r.stages); len(r.stages) > 0 && len(more) > 0 {
						report.Misses = append(report.Misses, Miss{check, "runs on an earlier stage", fmt.Sprintf("%s; the table says %s", strings.Join(more, ", "), strings.Join(order(r.stages), ", "))})
					}
					continue
				}
				for _, s := range j.Steps {
					if s.Name != r.step {
						continue
					}
					used[i] = true
					if more := extra(stagesOf(runs[id], s.If), r.stages); len(r.stages) > 0 && len(more) > 0 {
						report.Misses = append(report.Misses, Miss{r.String(), "runs on an earlier stage", fmt.Sprintf("%s; the table says %s", strings.Join(more, ", "), strings.Join(order(r.stages), ", "))})
					}
				}
			}
			if !listed {
				report.Misses = append(report.Misses, Miss{check, "not in the stage table", "runs on " + strings.Join(job.Stages, ", ")})
			}
		}
	}
	for i, r := range rows {
		if !used[i] {
			report.Stale = append(report.Stale, r.String())
		}
	}
}

// content reads one file of the default branch. A file that is not there is not
// an error.
func (c *Client) content(ctx context.Context, repo, file string) (string, bool, error) {
	var found struct {
		Content string `json:"content"`
	}
	err := c.github(ctx, fmt.Sprintf("repos/%s/contents/%s", repo, file), &found)
	if notFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(found.Content, "\n", ""))
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", file, err)
	}
	return string(raw), true, nil
}

// Audit reads a repository's workflows and stage table and judges them.
func (c *Client) Audit(ctx context.Context, repo string, other []string, kept Kept) Report {
	report := Report{Repo: repo}
	fail := func(what string, err error) { report.Unread = append(report.Unread, Unread{what, err.Error()}) }
	var listing []struct {
		Name string `json:"name"`
	}
	if err := c.github(ctx, "repos/"+repo+"/contents/.github/workflows", &listing); err != nil {
		// A 404 is also what a repository that cannot be seen answers.
		if !notFound(err) {
			fail(repo, err)
			return report
		}
		if err := c.github(ctx, "repos/"+repo, &struct{}{}); err != nil {
			fail(repo, err)
		}
		return report
	}
	var names []string
	for _, f := range listing {
		if ext := path.Ext(f.Name); ext == ".yml" || ext == ".yaml" {
			names = append(names, f.Name)
		}
	}
	slices.Sort(names)
	texts := make([]string, len(names))
	errs := make([]error, len(names))
	each(len(names), func(i int) {
		var ok bool
		texts[i], ok, errs[i] = c.content(ctx, repo, ".github/workflows/"+names[i])
		if errs[i] == nil && !ok {
			errs[i] = fmt.Errorf("listed and then not found")
		}
	})
	var workflows []*workflow
	for i, name := range names {
		var w *workflow
		err := errs[i]
		if err == nil {
			w, err = parseWorkflow(name, texts[i])
		}
		if err != nil {
			fail(repo+" "+name, err)
			continue
		}
		workflows = append(workflows, w)
	}
	var instructions []string
	for _, file := range []string{"AGENTS.md", "CLAUDE.md"} {
		text, ok, err := c.content(ctx, repo, file)
		if err != nil {
			fail(repo+" "+file, err)
			return report
		}
		if ok {
			instructions = append(instructions, text)
		}
	}
	// The version files the setup steps name, each read once.
	files := map[string]*string{}
	read := func(file string) (string, bool) {
		text, seen := files[file]
		if !seen {
			found, ok, err := c.content(ctx, repo, file)
			if err != nil {
				fail(repo+" "+file, err)
			} else if ok {
				text = &found
			}
			files[file] = text
		}
		if text == nil {
			return "", false
		}
		return *text, true
	}
	judge(&report, workflows, instructions, other, kept, read)
	return report
}
