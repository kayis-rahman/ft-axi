package ci

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// pageSize is GitHub's largest page. One page of a repository's waiting runs is
// more than a queue an agent would act on.
const pageSize = 100

type workflowRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	HeadSHA    string `json:"head_sha"`
	HeadBranch string `json:"head_branch"`
	Pulls      []struct {
		Number int `json:"number"`
	} `json:"pull_requests"`
}

type job struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	Labels      []string  `json:"labels"`
	RunnerName  string    `json:"runner_name"`
	RunnerGroup string    `json:"runner_group_name"`
	Created     time.Time `json:"created_at"`
	Steps       []struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

func (c *Client) jobs(ctx context.Context, repo string, runID int64) ([]job, error) {
	var page struct {
		Jobs []job `json:"jobs"`
	}
	err := c.github(ctx, fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=%d", repo, runID, pageSize), &page)
	return page.Jobs, err
}

// Waiting is one job no runner has taken yet.
type Waiting struct {
	Repo, Check string
	Labels      []string
	Since       time.Time
	// Ref is the pull request, or the branch when there is none.
	Ref string
}

// Queue lists the queued GitHub jobs of the repositories, the longest waiting
// first. A job waits inside a run that is queued or already running.
func (c *Client) Queue(ctx context.Context, owner string, repos []string) ([]Waiting, []Unread) {
	states := []string{"queued", "in_progress"}
	type found struct {
		jobs   []Waiting
		unread []Unread
	}
	all := make([]found, len(repos))
	each(len(repos), func(i int) {
		full := owner + "/" + repos[i]
		seen := map[int64]bool{}
		for _, state := range states {
			var page struct {
				Runs []workflowRun `json:"workflow_runs"`
			}
			if err := c.github(ctx, fmt.Sprintf("repos/%s/actions/runs?status=%s&per_page=%d", full, state, pageSize), &page); err != nil {
				all[i].unread = append(all[i].unread, Unread{repos[i], err.Error()})
				return
			}
			for _, r := range page.Runs {
				// A run can start between the two lists.
				if seen[r.ID] {
					continue
				}
				seen[r.ID] = true
				jobs, err := c.jobs(ctx, full, r.ID)
				if err != nil {
					all[i].unread = append(all[i].unread, Unread{fmt.Sprintf("%s run %d", repos[i], r.ID), err.Error()})
					continue
				}
				ref := r.HeadBranch
				if len(r.Pulls) > 0 {
					ref = "PR " + strconv.Itoa(r.Pulls[0].Number)
				}
				for _, j := range jobs {
					if j.Status == "queued" {
						all[i].jobs = append(all[i].jobs, Waiting{repos[i], j.Name, j.Labels, j.Created, ref})
					}
				}
			}
		}
	})
	var jobs []Waiting
	var unread []Unread
	for _, f := range all {
		jobs, unread = append(jobs, f.jobs...), append(unread, f.unread...)
	}
	slices.SortStableFunc(jobs, func(a, b Waiting) int { return a.Since.Compare(b.Since) })
	return jobs, unread
}
