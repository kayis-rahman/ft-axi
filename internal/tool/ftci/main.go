// Package ftci is `ft-axi ci`: what waits for a runner and what free quota is
// left, where a pull request check ran and why, the failing lines of its log,
// and whether a repository's workflows keep to its stage table. It reads only.
package ftci

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/ci"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

var repoFlag = axi.Flag{Name: "repo", Value: "OWNER/NAME", Def: "", Help: "the repository (default: the origin of the folder you are in)"}

// Spec is the tool's command table.
var Spec = axi.Tool{
	Description: "Show what CI waits for and the free quota left, why a pull request check ran where it did, the failing lines of its log, where a repository's workflows miss its stage table, and whether a job runs on this computer now. It reads only.",
	Commands: []*axi.Command{
		{Name: "status", Summary: "print running: true or false, and each job running on this computer under GitHub's runner\nor OpenRunner; the job the command itself runs in does not count",
			Examples: []string{"{} status"}},
		{Name: "why", Args: "<pr> [check]", Summary: "say where each check of a pull request ran and what decided it; name a check for its whole rule", Min: 1, Max: 2,
			Flags:    []axi.Flag{repoFlag},
			Examples: []string{"{} why 12", "{} why 12 tests --repo example/app"}},
		{Name: "logs", Args: "<pr> [check]", Summary: "show only the failing lines of a pull request's failed checks, from GitHub or CircleCI", Min: 1, Max: 2,
			Flags: []axi.Flag{repoFlag,
				{Name: "lines", Value: "N", Def: 30, Help: "most lines per check; 0 shows every failing line"}},
			Examples: []string{"{} logs 12", "{} logs 12 tests --lines 0"}},
		{Name: "audit", Summary: "list what each stage runs and fail on a missing size label, a check back on an earlier stage or a tool downloaded per job",
			Flags:    []axi.Flag{{Name: "repo", Value: "OWNER/NAME", Def: "", Help: "one repository (default: those in the settings file)"}},
			Examples: []string{"{} audit", "{} audit --repo example/app"}},
	},
	Notes: `Alone, {} lists the queued GitHub jobs of the repositories in the settings file's "ci"
section (docs/ci.md) and the free quota left there. why, logs, status and audit --repo need no settings. audit reads each default branch's workflows and the
"CI stages" table in AGENTS.md or CLAUDE.md, and exits 1 on a miss. All but status reads
through the gh and circleci sign-ins. GitHub's quota needs the gh "user" scope. CircleCI's is summed
from a usage export, which is asked for once a day at most, since CircleCI allows ten a day.

status reads the process table. Read its running line, not the exit status: 0 means the answer
was read. A script that must not disturb a job treats anything but "running: false", a failure
included, as running. An OpenRunner still waiting for its job counts as running: it has no
separate process for the job.
`,
}

const (
	// rows is how much of a long queue the home view lists.
	rows = 20
	// logChecks is how many failed checks one call reads the logs of.
	logChecks = 5
	// cell and lineLimit keep one long value from filling the answer.
	cell      = 200
	lineLimit = 240
)

// Main runs the tool on the words after its name.
func Main(args []string) {
	home, err := os.UserHomeDir()
	if err != nil {
		os.Exit(axi.Fail(os.Stdout, err))
	}
	os.Exit(command(context.Background(), ci.New(filepath.Join(home, ".local", "state", "ft-axi")), args, os.Stdout))
}

func command(ctx context.Context, c *ci.Client, args []string, out io.Writer) int {
	// The bare view is what CI holds now, not the command list Parse would give.
	if len(args) == 0 {
		return overview(ctx, c, out)
	}
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var err error
	var d toon.Doc
	var unread []ci.Unread
	missed := 0
	switch call.Command.Name {
	case "status":
		err = status(&d)
	case "why":
		unread, err = why(ctx, c, call, &d)
	case "logs":
		unread, err = logs(ctx, c, call, &d)
	case "audit":
		missed, unread, err = audit(ctx, c, call, &d)
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	if code := finish(out, &d, unread); code != 0 || missed == 0 {
		return code
	}
	return 1
}

// finish writes the answer, and exits 1 when part of it could not be read.
func finish(out io.Writer, d *toon.Doc, unread []ci.Unread) int {
	if len(unread) > 0 {
		var table [][]any
		for _, u := range unread {
			why, _ := axi.Truncate(u.Why, cell)
			table = append(table, []any{u.What, why})
		}
		d.Table("unread", "", []string{"what", "why"}, table)
	}
	if _, err := io.WriteString(out, d.String()); err != nil {
		return axi.Fail(out, err)
	}
	if len(unread) > 0 {
		return 1
	}
	return 0
}

func overview(ctx context.Context, c *ci.Client, out io.Writer) int {
	name := Spec.Name()
	cfg, err := settings.LoadCI()
	if err != nil {
		return axi.Fail(out, (&axi.Error{Code: 1, Message: err.Error()}).With(
			`add "ci":{"github_owner":"OWNER","repos":["NAME"]} to the settings file`,
			"Run `"+name+" why <pr> --repo OWNER/NAME`, which needs no settings"))
	}
	jobs, unread := c.Queue(ctx, cfg.GitHubOwner, cfg.Repos)
	var d toon.Doc
	d.Field("bin", axi.Bin())
	d.Field("description", Spec.Description)
	own, waitingRepos := 0, map[string]bool{}
	var table [][]any
	for _, j := range jobs {
		waitingRepos[j.Repo] = true
		for _, l := range j.Labels {
			if l == "self-hosted" {
				own++
				break
			}
		}
		if len(table) < rows {
			table = append(table, []any{j.Repo, j.Check, strings.Join(j.Labels, " "), age(c.Now().Sub(j.Since)), j.Ref})
		}
	}
	// With a repository unread, "none" would claim more than was seen.
	seen := "in " + plural(len(cfg.Repos), "repository")
	if len(unread) > 0 {
		seen = "in what could be read"
	}
	if len(jobs) == 0 {
		d.Field("queued", "0 jobs "+seen)
	} else {
		d.Field("queued", fmt.Sprintf("%s %s: %d self-hosted, %d GitHub-hosted, in %d of them", plural(len(jobs), "job"), seen, own, len(jobs)-own, len(waitingRepos)))
		d.Table("jobs", "", []string{"repo", "check", "runner", "waiting", "ref"}, table)
		if len(jobs) > rows {
			d.Field("shown", fmt.Sprintf("the %d waiting longest of %d", rows, len(jobs)))
		}
	}

	var quotas [][]any
	add := func(q ci.Quota, err error) {
		left, used, read := any("unknown"), any("unknown"), "never"
		if q.Known {
			left, used, read = q.Left(), q.Used, age(c.Now().Sub(q.Read))+" ago"
		}
		quotas = append(quotas, []any{q.Place, left, used, q.Limit, q.Unit, q.Resets.Format("2 Jan"), read})
		if err != nil {
			unread = append(unread, ci.Unread{What: q.Place + " quota", Why: err.Error()})
		}
	}
	if cfg.GitHubMinutes > 0 {
		add(c.GitHubQuota(ctx, cfg.GitHubOwner, cfg.GitHubMinutes))
	}
	if p := cfg.CircleCI; p != nil {
		add(c.CircleQuota(ctx, p.OrgID, p.Credits, p.ResetDay))
	}
	d.Table("quota", "no free plan is set in the settings file", []string{"place", "left", "used", "limit", "unit", "resets", "read"}, quotas)
	d.List("help",
		"Run `"+name+" why <pr> --repo "+cfg.GitHubOwner+"/<repo>` for where a pull request's checks ran",
		"Run `"+name+" logs <pr> --repo "+cfg.GitHubOwner+"/<repo>` for why one failed")
	return finish(out, &d, unread)
}

// plural counts a noun whose plural adds s, or turns a final y to ies.
func plural(n int, noun string) string {
	if n != 1 {
		if stem, y := strings.CutSuffix(noun, "y"); y {
			noun = stem + "ies"
		} else {
			noun += "s"
		}
	}
	return fmt.Sprintf("%d %s", n, noun)
}

func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under 1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	remote   = regexp.MustCompile(`github\.com[:/]([^/]+/[^/]+?)(\.git)?/?$`)
)

// pull reads the pull request the arguments name, and the checks they match.
func pull(ctx context.Context, c *ci.Client, call *axi.Call) (ci.Pull, []ci.Check, string, error) {
	var none ci.Pull
	number, err := strconv.Atoi(strings.TrimPrefix(call.Args[0], "#"))
	if err != nil || number < 1 {
		return none, nil, "", axi.Usagef("%q is not a pull request number", call.Args[0]).With("Run `" + Spec.Name() + " " + call.Command.Name + " <pr> [check]`")
	}
	repo := call.String("repo")
	if repo == "" {
		url, err := c.Run(ctx, "git", "remote", "get-url", "origin")
		m := remote.FindStringSubmatch(strings.TrimSpace(string(url)))
		if err != nil || m == nil {
			return none, nil, "", axi.Usagef("no GitHub origin in this folder").With("add --repo OWNER/NAME")
		}
		repo = m[1]
	}
	if !repoName.MatchString(repo) || strings.Contains(repo, "..") {
		return none, nil, "", axi.Usagef("--repo %q is not OWNER/NAME", repo)
	}
	p, err := c.Checks(ctx, repo, number)
	if err != nil {
		return none, nil, "", (&axi.Error{Code: 1, Message: fmt.Sprintf("%s PR %d: %v", repo, number, err)}).
			With("check the number and --repo")
	}
	want := ""
	if len(call.Args) > 1 {
		want = call.Args[1]
	}
	checks := ci.Match(p.Checks, want)
	if want != "" && len(checks) == 0 {
		names := make([]string, len(p.Checks))
		for i, x := range p.Checks {
			names[i] = x.Name
		}
		list := "it has no checks"
		if len(names) > 0 {
			list = "its checks: " + strings.Join(names, ", ")
		}
		return none, nil, "", axi.Usagef("PR %d has no check matching %q", number, want).With(list)
	}
	// The hints repeat --repo only when it was needed.
	suffix := ""
	if call.Given("repo") {
		suffix = " --repo " + repo
	}
	return p, checks, suffix, nil
}

func head(d *toon.Doc, p ci.Pull) {
	d.Field("repo", p.Repo)
	d.Field("pr", p.Number)
	d.Field("head", p.SHA[:min(len(p.SHA), 10)])
}

func why(ctx context.Context, c *ci.Client, call *axi.Call, d *toon.Doc) ([]ci.Unread, error) {
	p, checks, suffix, err := pull(ctx, c, call)
	if err != nil {
		return nil, err
	}
	head(d, p)
	if len(checks) == 0 {
		d.Field("checks", "0 checks on this head")
		return nil, nil
	}
	explained, unread := c.Why(ctx, p.Repo, checks)
	failed := 0
	table := make([][]any, len(checks))
	for i, x := range checks {
		if x.Failed() {
			failed++
		}
		text, _ := axi.Truncate(explained[i].Why, cell)
		table[i] = []any{x.Name, x.Result, explained[i].RanOn, text}
	}
	d.Field("count", fmt.Sprintf("%s, %d failed", plural(len(checks), "check"), failed))
	d.Table("checks", "", []string{"check", "result", "ran_on", "why"}, table)
	name := Spec.Name()
	var help []string
	if e := explained[0]; len(checks) == 1 && e.File != "" {
		d.Object("rule", func() {
			d.Field("file", e.File)
			d.Field("runs_on", e.RunsOn)
			d.Field("if", e.If)
			d.Field("runner", e.Runner)
		})
		var vars [][]any
		for _, v := range e.Vars {
			value, set := "unset", "never"
			if v.Set {
				value, set = v.Value, v.Updated.Local().Format("2 Jan 15:04")
			}
			vars = append(vars, []any{v.Name, value, set})
		}
		d.Table("variables", "the rule reads none", []string{"name", "value_now", "changed"}, vars)
	} else if len(checks) > 1 {
		help = append(help, "Run `"+name+" why "+call.Args[0]+" <check>"+suffix+"` for one check's whole rule")
	}
	if failed > 0 {
		help = append(help, "Run `"+name+" logs "+call.Args[0]+suffix+"` for the failing lines")
	}
	if len(help) > 0 {
		d.List("help", help...)
	}
	return unread, nil
}

func logs(ctx context.Context, c *ci.Client, call *axi.Call, d *toon.Doc) ([]ci.Unread, error) {
	most := call.Int("lines")
	if most < 0 {
		return nil, axi.Usagef("--lines is 0 or more")
	}
	p, checks, suffix, err := pull(ctx, c, call)
	if err != nil {
		return nil, err
	}
	head(d, p)
	var failed []ci.Check
	for _, x := range checks {
		if x.Failed() {
			failed = append(failed, x)
		}
	}
	d.Field("count", fmt.Sprintf("%d of %s failed", len(failed), plural(len(checks), "check")))
	name := Spec.Name()
	if len(failed) == 0 {
		d.List("help", "Run `"+name+" why "+call.Args[0]+suffix+"` for where each check ran")
		return nil, nil
	}
	var summary, lines [][]any
	var unread []ci.Unread
	cut := false
	for _, x := range failed[:min(len(failed), logChecks)] {
		f, err := c.Logs(ctx, p.Repo, x)
		if err != nil {
			unread = append(unread, ci.Unread{What: x.Name, Why: err.Error()})
			continue
		}
		shown := ci.Shorten(f.Lines, most)
		kept := len(f.Lines)
		if len(shown) < len(f.Lines) {
			cut, kept = true, most
		}
		summary = append(summary, []any{x.Name, f.Step, kept, len(f.Lines)})
		for _, l := range shown {
			l, _ = axi.Truncate(l, lineLimit)
			lines = append(lines, []any{x.Name, l})
		}
	}
	d.Table("failed", "none could be read", []string{"check", "step", "shown", "failing_lines"}, summary)
	d.Table("lines", "no line was printed", []string{"check", "line"}, lines)
	var help []string
	if len(failed) > logChecks {
		help = append(help, fmt.Sprintf("the first %d failed checks are read; name a check to read another", logChecks))
	}
	if cut {
		help = append(help, "Run `"+name+" logs "+call.Args[0]+" <check>"+suffix+" --lines 0` for every failing line")
	}
	help = append(help, "Run `"+name+" why "+call.Args[0]+suffix+"` for where each check ran")
	d.List("help", help...)
	return unread, nil
}
