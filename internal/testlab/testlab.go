// Package testlab starts the daily Test Lab rotation workflow of one repository.
//
// GitHub's own cron started the last seven scheduled rotation runs 5.1 to
// 21.4 hours late; one was 12 minutes short of spilling into the next free
// quota day. A Mac that polls and catches up replaces it.
package testlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// Label names the Test Lab timer's launch agent.
const Label = "com.fleet-tools.testlab-timer"

const (
	Workflow = "testlab-rotation.yml"
	// StartHour and StartMinute are UTC. The free Test Lab quota resets at a
	// fixed UTC hour, so the start is not shifted by daylight saving.
	// QuotaResetHour starts a quota day; a run created earlier spent the previous day.
	QuotaResetHour = 8
	StartHour      = 10
	StartMinute    = 23
)

// Rotation is the settings file's turns: one repository a weekday.
type Rotation map[time.Weekday]string

// NewRotation reads the settings' rotation.
func NewRotation(t *settings.Testlab) Rotation {
	r := Rotation{}
	for day, name := range settings.Weekdays {
		r[time.Weekday(day)] = t.Rotation[name]
	}
	return r
}

// Repos lists the repositories in the rotation.
func (r Rotation) Repos() []string {
	var repos []string
	for _, repo := range r {
		repos = append(repos, repo)
	}
	slices.Sort(repos)
	return slices.Compact(repos)
}

// RepoFor returns the repository whose turn it is on the UTC day of t.
func (r Rotation) RepoFor(t time.Time) string { return r[t.UTC().Weekday()] }

// DueAt returns the moment the day's rotation becomes due.
func DueAt(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), StartHour, StartMinute, 0, 0, time.UTC)
}

// Client talks to the GitHub REST API.
type Client struct {
	BaseURL string
	// Owner is the account whose repositories are called.
	Owner string
	// Token returns the bearer token. It is read per call and never stored in
	// errors or output.
	Token func(context.Context) (string, error)
	HTTP  *http.Client
}

// GHToken reads the token of the machine's existing gh sign-in.
func GHToken(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, ghPath(), "auth", "token").Output()
	if err != nil {
		return "", errors.New("gh auth token failed: is gh signed in?")
	}
	tok := strings.TrimSpace(string(out))
	if tok == "" {
		return "", errors.New("gh holds no token")
	}
	return tok, nil
}

func ghPath() string {
	for _, p := range []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"} {
		if _, err := exec.LookPath(p); err == nil {
			return p
		}
	}
	return "gh"
}

// NewClient returns a client for api.github.com using the gh sign-in.
func NewClient() *Client {
	return &Client{BaseURL: "https://api.github.com", Token: GHToken, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// Do calls the REST API at path and returns the status and body.
func (c *Client) Do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	tok, err := c.Token(ctx)
	if err != nil {
		return 0, nil, err
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("github request failed: %s", strings.ReplaceAll(err.Error(), tok, "***"))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<24))
	return resp.StatusCode, b, nil
}

// Dispatch starts the rotation workflow of repo on main for both platforms.
func (c *Client) Dispatch(ctx context.Context, repo string) error {
	code, body, err := c.Start(ctx, repo, Workflow, map[string]string{"platforms": "both"})
	if err != nil {
		return err
	}
	if code != http.StatusNoContent {
		return fmt.Errorf("dispatch %s: HTTP %d: %s", repo, code, truncate(string(body), 300))
	}
	return nil
}

// Start asks GitHub to run a workflow of repo on main and returns its answer.
func (c *Client) Start(ctx context.Context, repo, workflow string, inputs map[string]string) (int, []byte, error) {
	path := fmt.Sprintf("/repos/%s/%s/actions/workflows/%s/dispatches", c.Owner, repo, workflow)
	return c.Do(ctx, "POST", path, map[string]any{"ref": "main", "inputs": inputs})
}

// RunsSince counts rotation runs of repo created at or after since, whether
// started by GitHub's schedule or by hand.
func (c *Client) RunsSince(ctx context.Context, repo string, since time.Time) (int, error) {
	q := url.Values{"created": {">=" + since.UTC().Format("2006-01-02T15:04:05Z")}, "per_page": {"1"}}
	path := fmt.Sprintf("/repos/%s/%s/actions/workflows/%s/runs?%s", c.Owner, repo, Workflow, q.Encode())
	code, body, err := c.Do(ctx, "GET", path, nil)
	if err != nil {
		return 0, err
	}
	if code != http.StatusOK {
		return 0, fmt.Errorf("list runs %s: HTTP %d: %s", repo, code, truncate(string(body), 300))
	}
	var r struct {
		Total int `json:"total_count"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return 0, err
	}
	return r.Total, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// Outcome says what Tick did.
type Outcome struct {
	Repo   string
	Action string // "dispatched", "too-early", "already-run", "dry-run"
}

// Tick dispatches today's rotation when it is due and no run of it exists yet
// in this quota day. It is safe to call often: a Mac that slept through 10:23
// catches up at its next tick, and a run GitHub's cron already started counts.
// The guard is one-way: it cannot stop a late cron from running after Tick has
// dispatched, so the schedule: triggers must be removed once a start is proven.
func Tick(ctx context.Context, c *Client, r Rotation, now time.Time, dryRun bool) (Outcome, error) {
	repo := r.RepoFor(now)
	if now.Before(DueAt(now)) {
		return Outcome{repo, "too-early"}, nil
	}
	dayStart := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), QuotaResetHour, 0, 0, 0, time.UTC)
	n, err := c.RunsSince(ctx, repo, dayStart)
	if err != nil {
		return Outcome{repo, ""}, err
	}
	if n > 0 {
		return Outcome{repo, "already-run"}, nil
	}
	if dryRun {
		return Outcome{repo, "dry-run"}, nil
	}
	if err := c.Dispatch(ctx, repo); err != nil {
		return Outcome{repo, ""}, err
	}
	return Outcome{repo, "dispatched"}, nil
}
