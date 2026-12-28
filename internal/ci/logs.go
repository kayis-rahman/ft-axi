package ci

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Failure is the failing lines of one check.
type Failure struct {
	// Step is the first step that failed.
	Step  string
	Lines []string
}

// Logs reads what a failed check printed and keeps the failing lines.
func (c *Client) Logs(ctx context.Context, repo string, check Check) (Failure, error) {
	switch {
	case check.Job != 0:
		return c.actionsLog(ctx, repo, check.Job)
	case check.Circle != "":
		return c.circleLog(ctx, check.Circle)
	}
	return Failure{}, fmt.Errorf("%s gives its log at %s only", check.App, check.URL)
}

func (c *Client) actionsLog(ctx context.Context, repo string, id int64) (Failure, error) {
	var f Failure
	var j job
	if err := c.github(ctx, fmt.Sprintf("repos/%s/actions/jobs/%d", repo, id), &j); err != nil {
		return f, err
	}
	for _, s := range j.Steps {
		if s.Conclusion == "failure" || s.Conclusion == "timed_out" {
			f.Step = s.Name
			break
		}
	}
	path := fmt.Sprintf("repos/%s/actions/jobs/%d/logs", repo, id)
	// A log holds colour codes, which newer gh prints only when told to.
	raw, err := c.Run(ctx, "gh", "api", path, "--allow-escape-sequences")
	if err != nil && strings.Contains(err.Error(), "unknown flag") {
		raw, err = c.Run(ctx, "gh", "api", path)
	}
	if err != nil {
		return f, err
	}
	f.Lines = Failing(string(raw))
	return f, nil
}

func (c *Client) circleLog(ctx context.Context, url string) (Failure, error) {
	var f Failure
	raw, err := c.Run(ctx, "circleci", "job", "output", "list", url, "--json")
	if err != nil {
		return f, err
	}
	var out struct {
		Steps []struct {
			Name    string `json:"name"`
			Outcome string `json:"outcome"`
			Exit    int    `json:"exit_code"`
			Output  string `json:"output"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return f, fmt.Errorf("circleci output: %w", err)
	}
	for _, s := range out.Steps {
		if s.Outcome != "failed" && s.Exit == 0 {
			continue
		}
		if f.Step == "" {
			f.Step = s.Name
		}
		f.Lines = append(f.Lines, Failing(s.Output)...)
	}
	if len(f.Lines) > 0 {
		return f, nil
	}
	// A job CircleCI never started has no output, only the reason.
	d, err := c.circleData(ctx, url)
	if err != nil {
		return f, err
	}
	for _, m := range d.Errors {
		f.Lines = append(f.Lines, m.Message)
	}
	return f, nil
}

var (
	stamp    = regexp.MustCompile(`^\x{FEFF}?\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z ?`)
	escapes  = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	failLine = regexp.MustCompile(`--- FAIL|\bFAIL(ED|URE)?\b|##\[error\]|(?i:\berror[:\[]|\bfatal:|^panic:|^Traceback|\bassert(ion)? ?(failed|error)|\bnot ok\b|✗|✘)|_test\.go:\d+:|^\S+\.\w+:\d+:\d+: `)
)

const (
	// tail is what is kept of a failed part that has no line saying why.
	tail = 15
	// follow is how many indented lines after a failing line belong to it.
	follow = 2
)

// Failing keeps the lines of a log that say what went wrong. Where GitHub
// marks a step as failed, only that step's lines are looked at.
func Failing(log string) []string {
	var all, part, out []string
	echo := false
	marked := false
	for _, line := range strings.Split(log, "\n") {
		line = stamp.ReplaceAllString(strings.TrimRight(line, "\r"), "")
		line = strings.TrimRight(escapes.ReplaceAllString(line, ""), " ")
		switch {
		case strings.HasPrefix(line, "##[group]Run "):
			// A step's group repeats its script and environment.
			part, echo = part[:0], true
		case strings.HasPrefix(line, "##[endgroup]"):
			echo = false
		case echo || line == "":
		case strings.HasPrefix(line, "##[error]"):
			marked = true
			found := matching(part)
			if len(found) == 0 {
				found = part[max(len(part)-tail, 0):]
			}
			out = append(append(out, found...), strings.TrimPrefix(line, "##[error]"))
			part = part[:0]
		default:
			part = append(part, line)
			all = append(all, line)
		}
	}
	if !marked {
		out = matching(all)
		if len(out) == 0 {
			out = all[max(len(all)-tail, 0):]
		}
	}
	return once(out)
}

func matching(lines []string) []string {
	var out []string
	rest := 0
	for _, l := range lines {
		switch {
		case failLine.MatchString(l):
			out, rest = append(out, l), follow
		case rest > 0 && (l[0] == ' ' || l[0] == '\t'):
			out, rest = append(out, l), rest-1
		default:
			rest = 0
		}
	}
	return out
}

// once drops a line that already showed and says how often it did.
func once(lines []string) []string {
	count := map[string]int{}
	var order []string
	for _, l := range lines {
		if count[l] == 0 {
			order = append(order, l)
		}
		count[l]++
	}
	for i, l := range order {
		if n := count[l]; n > 1 {
			order[i] = fmt.Sprintf("%s (x%d)", l, n)
		}
	}
	return order
}

// Shorten keeps at most n lines: the first third and the end, where a run
// usually says how it failed. n 0 keeps all.
func Shorten(lines []string, n int) []string {
	if n <= 0 || len(lines) <= n {
		return lines
	}
	head := n / 3
	out := slices.Clone(lines[:head])
	out = append(out, fmt.Sprintf("... %d lines left out ...", len(lines)-n))
	return append(out, lines[len(lines)-(n-head):]...)
}
