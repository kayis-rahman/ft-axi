// Package codespace reads and changes one repository's GitHub codespaces and
// reads the account's codespace usage. It reaches GitHub only through gh-axi,
// so it never handles a token.
package codespace

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// What every codespace is created with. The idle timeout is GitHub's longest,
// and the retention, its longest too, is how long a stopped one is kept.
const (
	Cores            = 2
	IdleMinutes      = 240
	RetentionMinutes = 30 * 24 * 60
)

const (
	commandTimeout = time.Minute
	poll           = 5 * time.Second
	// polls bounds a wait for a state at ten minutes.
	polls = 120
)

// Codespace is what GitHub says of one codespace. A pointer is nil where GitHub
// said nothing, which must not read as zero or false.
type Codespace struct {
	Name       string `json:"name"`
	State      string `json:"state"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Machine *struct {
		CPUs int `json:"cpus"`
	} `json:"machine"`
	IdleTimeoutMinutes     *int   `json:"idle_timeout_minutes"`
	RetentionPeriodMinutes *int   `json:"retention_period_minutes"`
	RetentionExpiresAt     string `json:"retention_expires_at"`
	LastUsedAt             string `json:"last_used_at"`
	PendingOperation       bool   `json:"pending_operation"`
	Git                    *Git   `json:"git_status"`
}

// Git is GitHub's view of the branch checked out in the codespace.
type Git struct {
	Ref         string `json:"ref"`
	Ahead       *int   `json:"ahead"`
	Unpushed    *bool  `json:"has_unpushed_changes"`
	Uncommitted *bool  `json:"has_uncommitted_changes"`
}

// Usage is the account's codespace use in one month, across its repositories.
type Usage struct {
	CoreHours       float64
	StorageGBMonths float64
	// BilledUSD is what GitHub charges after the free allowance.
	BilledUSD float64
}

// Client is how the package reaches the outside. New gives the real one.
type Client struct {
	// Run runs a command and returns what it printed on stdout, also when it
	// failed.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
	Now func() time.Time
	// Pause waits between two looks at a codespace that is changing state.
	Pause func(ctx context.Context) error
}

// New reaches GitHub with the installed gh-axi.
func New() *Client {
	return &Client{
		Run: run,
		Now: time.Now,
		Pause: func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(poll):
				return nil
			}
		},
	}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return out, fmt.Errorf("%s is not installed or not on PATH", name)
	}
	return out, err
}

// call makes one REST request. gh-axi rewrites JSON answers for reading, so a
// wanted answer is asked for as base64, which it passes through as it is.
func (c *Client) call(ctx context.Context, method, path string, into any, extra ...string) error {
	args := append([]string{"api", method, path}, extra...)
	if into != nil {
		args = append(args, "--jq", "tojson|@base64", "--full")
	}
	out, err := c.Run(ctx, "gh-axi", args...)
	if err != nil {
		// gh-axi says what went wrong on stdout.
		for line := range strings.Lines(string(out)) {
			if said, ok := strings.CutPrefix(strings.TrimSpace(line), "error: "); ok {
				return fmt.Errorf("%s %s: %s", method, path, strings.Trim(said, `"`))
			}
		}
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if into == nil {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err == nil {
		err = json.Unmarshal(raw, into)
	}
	if err != nil {
		return fmt.Errorf("%s %s: unreadable answer: %w", method, path, err)
	}
	return nil
}

// List returns the signed-in account's codespaces of repo.
func (c *Client) List(ctx context.Context, repo string) ([]Codespace, error) {
	var page struct {
		Codespaces []Codespace `json:"codespaces"`
	}
	if err := c.call(ctx, "GET", "/user/codespaces?per_page=100", &page); err != nil {
		return nil, err
	}
	var mine []Codespace
	for _, cs := range page.Codespaces {
		if strings.EqualFold(cs.Repository.FullName, repo) {
			mine = append(mine, cs)
		}
	}
	return mine, nil
}

var computeSKU = regexp.MustCompile(`^codespaces_compute_d(\d+)$`)

// Usage reads this month's codespace use. GitHub counts compute in hours of
// each machine size, so core-hours are hours times cores.
func (c *Client) Usage(ctx context.Context) (Usage, error) {
	var u Usage
	var user struct {
		Login string `json:"login"`
	}
	if err := c.call(ctx, "GET", "/user", &user); err != nil {
		return u, err
	}
	var summary struct {
		Items []struct {
			Product  string  `json:"product"`
			SKU      string  `json:"sku"`
			Quantity float64 `json:"grossQuantity"`
			Net      float64 `json:"netAmount"`
		} `json:"usageItems"`
	}
	now := c.Now().UTC()
	path := fmt.Sprintf("/users/%s/settings/billing/usage/summary?year=%d&month=%d", user.Login, now.Year(), now.Month())
	if err := c.call(ctx, "GET", path, &summary); err != nil {
		// GitHub answers 404, not 403, to a sign-in that may not read billing. That
		// the scope is what was missing is not confirmed, so the hint says likely.
		if strings.Contains(err.Error(), "HTTP 404") {
			err = fmt.Errorf("%w; the GitHub sign-in likely lacks the user scope, add it with: gh auth refresh -h github.com -s user", err)
		}
		return u, err
	}
	for _, item := range summary.Items {
		if !strings.EqualFold(item.Product, "Codespaces") {
			continue
		}
		u.BilledUSD += item.Net
		if item.SKU == "codespaces_storage" {
			u.StorageGBMonths += item.Quantity
			continue
		}
		m := computeSKU.FindStringSubmatch(item.SKU)
		if m == nil {
			// Prebuild storage and the like are billed but are not compute.
			if !strings.HasPrefix(item.SKU, "codespaces_compute") {
				continue
			}
			return u, fmt.Errorf("unknown codespace usage %q, so core-hours cannot be counted", item.SKU)
		}
		cores, err := strconv.Atoi(m[1])
		if err != nil {
			return u, err
		}
		u.CoreHours += item.Quantity * float64(cores)
	}
	return u, nil
}

// Create makes repo's codespace from its default branch.
func (c *Client) Create(ctx context.Context, repo string) (Codespace, error) {
	var cs Codespace
	var list struct {
		Machines []struct {
			Name string `json:"name"`
			CPUs int    `json:"cpus"`
		} `json:"machines"`
	}
	if err := c.call(ctx, "GET", "/repos/"+repo+"/codespaces/machines", &list); err != nil {
		return cs, err
	}
	machine := ""
	for _, m := range list.Machines {
		if m.CPUs == Cores {
			machine = m.Name
			break
		}
	}
	if machine == "" {
		return cs, fmt.Errorf("%s offers no %d-core machine", repo, Cores)
	}
	err := c.call(ctx, "POST", "/repos/"+repo+"/codespaces", &cs,
		"--raw-field", "machine="+machine,
		"--field", fmt.Sprintf("idle_timeout_minutes=%d", IdleMinutes),
		"--field", fmt.Sprintf("retention_period_minutes=%d", RetentionMinutes))
	return cs, err
}

// Start asks GitHub to start a stopped codespace.
func (c *Client) Start(ctx context.Context, name string) error {
	return c.call(ctx, "POST", "/user/codespaces/"+name+"/start", nil)
}

// Stop asks GitHub to stop a codespace.
func (c *Client) Stop(ctx context.Context, name string) error {
	return c.call(ctx, "POST", "/user/codespaces/"+name+"/stop", nil)
}

// Delete removes a codespace and everything in it.
func (c *Client) Delete(ctx context.Context, name string) error {
	return c.call(ctx, "DELETE", "/user/codespaces/"+name, nil)
}

// Wait looks at a codespace until it is in the wanted state. On an error it
// returns the last reading it got.
func (c *Client) Wait(ctx context.Context, cs Codespace, state string) (Codespace, error) {
	for range polls {
		if cs.State == state {
			return cs, nil
		}
		if cs.State == "Failed" {
			return cs, fmt.Errorf("codespace %s failed", cs.Name)
		}
		if err := c.Pause(ctx); err != nil {
			return cs, err
		}
		var next Codespace
		if err := c.call(ctx, "GET", "/user/codespaces/"+cs.Name, &next); err != nil {
			return cs, err
		}
		cs = next
	}
	return cs, fmt.Errorf("codespace %s is still %s after %s", cs.Name, cs.State, polls*poll)
}
