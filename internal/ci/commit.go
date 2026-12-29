package ci

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var (
	remote   = regexp.MustCompile(`github\.com[:/]([^/]+/[^/]+?)(\.git)?/?$`)
	repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// FromRemote is the OWNER/NAME a GitHub remote's address names, "" for none.
func FromRemote(address string) string {
	if m := remote.FindStringSubmatch(strings.TrimSpace(address)); m != nil {
		return m[1]
	}
	return ""
}

// IsRepo reports whether s is OWNER/NAME and safe to put in an API path.
func IsRepo(s string) bool { return repoName.MatchString(s) && !strings.Contains(s, "..") }

// NotPassed says which of the named checks did not pass on a commit and how
// each reads, "" when all passed. A name passes when something of that name
// succeeded and nothing of it did anything else, a skipped run aside.
func (c *Client) NotPassed(ctx context.Context, repo, sha string, names []string) (string, error) {
	var status struct {
		Total    int `json:"total_count"`
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
		} `json:"statuses"`
	}
	err := c.github(ctx, fmt.Sprintf("repos/%s/commits/%s/status?per_page=%d", repo, sha, pageSize), &status)
	if err != nil {
		return "", err
	}
	if status.Total > len(status.Statuses) {
		return "", fmt.Errorf("%d commit statuses, more than the %d this reads", status.Total, pageSize)
	}
	var failed []string
	for _, name := range names {
		var runs struct {
			Total int `json:"total_count"`
			Runs  []struct {
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"check_runs"`
		}
		path := fmt.Sprintf("repos/%s/commits/%s/check-runs?check_name=%s&filter=latest&per_page=%d", repo, sha, url.QueryEscape(name), pageSize)
		if err := c.github(ctx, path, &runs); err != nil {
			// GitHub's answer for a commit that was never pushed.
			if strings.Contains(err.Error(), "HTTP 422") {
				return "not on GitHub", nil
			}
			return "", err
		}
		if runs.Total > len(runs.Runs) {
			return "", fmt.Errorf("%d check runs named %q, more than the %d this reads", runs.Total, name, pageSize)
		}
		var results []string
		for _, r := range runs.Runs {
			if r.Conclusion == "" {
				results = append(results, r.Status)
			} else {
				results = append(results, r.Conclusion)
			}
		}
		for _, s := range status.Statuses {
			if s.Context == name {
				results = append(results, s.State)
			}
		}
		slices.Sort(results)
		results = slices.Compact(results)
		ran := slices.DeleteFunc(slices.Clone(results), func(r string) bool { return r == "skipped" })
		switch {
		case len(results) == 0:
			failed = append(failed, name+" did not run")
		case !slices.Equal(ran, []string{"success"}):
			if len(ran) == 0 {
				ran = results
			}
			failed = append(failed, name+" is "+strings.Join(ran, " and "))
		}
	}
	return strings.Join(failed, ", "), nil
}
