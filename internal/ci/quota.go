package ci

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Quota is what one free plan has left in its current period.
type Quota struct {
	Place, Unit string
	Used, Limit int
	Resets      time.Time
	Read        time.Time
	// Known is false when there is no reading for this period at all.
	Known bool
}

// Left is never below zero: a plan can report a little over its limit.
func (q Quota) Left() int { return max(q.Limit-q.Used, 0) }

// linuxMinute is the list price of a Linux 2-core minute. GitHub's included
// allowance is a sum of money, so usage counts in Linux minutes of its price.
const linuxMinute = 0.006

// GitHubQuota counts the Actions minutes the owner's private repositories used
// this calendar month. It needs the gh sign-in's "user" scope.
func (c *Client) GitHubQuota(ctx context.Context, owner string, included int) (Quota, error) {
	now := c.Now().UTC()
	q := Quota{Place: "github-actions", Unit: "linux minutes", Limit: included,
		Resets: time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)}
	var report struct {
		Items []struct {
			Product string  `json:"product"`
			Unit    string  `json:"unitType"`
			Gross   float64 `json:"grossAmount"`
			Repo    string  `json:"repositoryName"`
		} `json:"usageItems"`
	}
	if err := c.github(ctx, fmt.Sprintf("users/%s/settings/billing/usage?year=%d&month=%d", owner, now.Year(), int(now.Month())), &report); err != nil {
		// GitHub answers 404, not 403, to a sign-in that may not read billing. That
		// the scope is what was missing is not confirmed, so the hint says likely.
		if notFound(err) {
			err = fmt.Errorf("%w; the gh sign-in likely lacks the user scope, add it with: gh auth refresh -h github.com -s user", err)
		}
		return q, err
	}
	// Public repositories run free. This list holds only public ones, so one that
	// was renamed or is not listed still counts.
	public := map[string]bool{}
	for page := 1; ; page++ {
		var repos []struct {
			Name string `json:"name"`
		}
		if err := c.github(ctx, fmt.Sprintf("users/%s/repos?per_page=%d&page=%d", owner, pageSize, page), &repos); err != nil {
			return q, err
		}
		for _, r := range repos {
			public[r.Name] = true
		}
		if len(repos) < pageSize {
			break
		}
	}
	var dollars float64
	for _, i := range report.Items {
		if strings.EqualFold(i.Product, "actions") && strings.EqualFold(i.Unit, "minutes") && !public[i.Repo] {
			dollars += max(i.Gross, 0)
		}
	}
	// The tolerance takes out float error before rounding up.
	q.Used = int(math.Ceil(dollars/linuxMinute - 1e-6))
	q.Read, q.Known = now, true
	return q, nil
}

// CircleCI allows 10 usage exports a day for the whole organization, and a
// router may be using most of them, so this computer asks for one a day.
const exportEvery = 24 * time.Hour

const exportLooks = 10

// circleState is what the last export on this computer was and showed.
type circleState struct {
	Period    time.Time `json:"period"`
	Requested time.Time `json:"requested"`
	// Job is the export being built, until its figure is read.
	Job  string    `json:"job,omitempty"`
	Used int       `json:"used"`
	Read time.Time `json:"read"`
}

// CircleQuota sums the credits of a usage export since the plan renewed. The
// answer is kept for a day; a failed ask counts as that day's one too.
func (c *Client) CircleQuota(ctx context.Context, org string, credits, resetDay int) (Quota, error) {
	now := c.Now().UTC()
	start := time.Date(now.Year(), now.Month(), resetDay, 0, 0, 0, 0, time.UTC)
	if start.After(now) {
		start = start.AddDate(0, -1, 0)
	}
	q := Quota{Place: "circleci", Unit: "credits", Limit: credits, Resets: start.AddDate(0, 1, 0)}
	path := filepath.Join(c.State, "ci-circleci.json")
	var kept map[string]circleState
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return q, err
	default:
		// A damaged file must not turn into an export on every run.
		if err := json.Unmarshal(raw, &kept); err != nil {
			return q, fmt.Errorf("%s: %w; delete it to read CircleCI again", path, err)
		}
	}
	if kept == nil {
		kept = map[string]circleState{}
	}
	s := kept[org]
	show := func() {
		if s.Period.Equal(start) && !s.Read.IsZero() {
			q.Used, q.Read, q.Known = s.Used, s.Read, true
		}
	}
	keep := func() error {
		kept[org] = s
		return write(path, kept)
	}
	if now.Sub(s.Requested) >= exportEvery {
		s.Requested, s.Job = now, ""
		if !s.Period.Equal(start) {
			s.Period, s.Read, s.Used = start, time.Time{}, 0
		}
		// Kept before asking, so a run that dies here does not ask again.
		if err := keep(); err != nil {
			return q, err
		}
		body, err := json.Marshal(map[string]string{"start": start.Format(time.RFC3339), "end": now.Format(time.RFC3339)})
		if err != nil {
			return q, err
		}
		var made struct {
			ID string `json:"usage_export_job_id"`
		}
		if err := c.circle(ctx, "api/v2/organizations/"+org+"/usage_export_job", &made, "-d", string(body)); err != nil {
			show()
			return q, err
		}
		s.Job = made.ID
		if err := keep(); err != nil {
			return q, err
		}
	}
	if s.Job == "" || !s.Period.Equal(start) {
		show()
		if !q.Known {
			return q, fmt.Errorf("no reading this period; the next export can be asked for after %s", s.Requested.Add(exportEvery).Local().Format("2 Jan 15:04"))
		}
		return q, nil
	}
	used, done, err := c.export(ctx, org, s.Job)
	if err != nil {
		show()
		return q, err
	}
	if !done {
		show()
		return q, errors.New("CircleCI is still building the usage export; run again in a minute")
	}
	s.Used, s.Read, s.Job = used, now, ""
	show()
	return q, keep()
}

// export waits a while for the export and totals its files.
func (c *Client) export(ctx context.Context, org, id string) (used int, done bool, err error) {
	for look := range exportLooks {
		if look > 0 {
			if err := c.Pause(ctx); err != nil {
				return 0, false, err
			}
		}
		var job struct {
			State string   `json:"state"`
			URLs  []string `json:"download_urls"`
		}
		if err := c.circle(ctx, "api/v2/organizations/"+org+"/usage_export_job/"+id, &job); err != nil {
			return 0, false, err
		}
		switch job.State {
		case "created", "processing":
			continue
		case "completed":
		default:
			return 0, false, fmt.Errorf("CircleCI ended the usage export as %q", job.State)
		}
		if len(job.URLs) == 0 {
			return 0, false, errors.New("the usage export has no files")
		}
		var total float64
		for _, url := range job.URLs {
			n, err := c.credits(ctx, url)
			if err != nil {
				return 0, false, err
			}
			total += n
		}
		return int(math.Round(total)), true, nil
	}
	return 0, false, nil
}

// credits sums TOTAL_CREDITS of one gzipped CSV file.
func (c *Client) credits(ctx context.Context, url string) (float64, error) {
	raw, err := c.Download(ctx, url)
	if err != nil {
		return 0, err
	}
	zipped, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return 0, fmt.Errorf("usage export: %w", err)
	}
	r := csv.NewReader(zipped)
	header, err := r.Read()
	if err != nil {
		return 0, fmt.Errorf("usage export: %w", err)
	}
	column := slices.IndexFunc(header, func(h string) bool { return strings.EqualFold(h, "TOTAL_CREDITS") })
	if column < 0 {
		return 0, errors.New("the usage export has no TOTAL_CREDITS column")
	}
	var total float64
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return 0, fmt.Errorf("usage export: %w", err)
		}
		n, err := strconv.ParseFloat(row[column], 64)
		if err != nil {
			return 0, fmt.Errorf("usage export: credits %q are not a number", row[column])
		}
		total += n
	}
}

// write saves v as JSON only its owner reads, whole or not at all.
func write(path string, v any) error {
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
