package ftupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// checkName is the job of .github/workflows/test.yml that main requires.
const checkName = "test"

// A held commit is read again only this much later: GitHub allows 60 requests
// an hour without a sign-in, shared by every computer behind one address.
const askHeldAfter = time.Hour

// rateLimited is GitHub refusing until reset.
type rateLimited struct{ reset time.Time }

func (r rateLimited) Error() string {
	return "GitHub's limit for reads without a sign-in is used up until " + r.reset.Format("15:04")
}

// get reads one answer of the public API. It sends no sign-in.
func get(ctx context.Context, url string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ft-axi")
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		reset, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64)
		if err == nil && res.Header.Get("X-RateLimit-Remaining") == "0" {
			return rateLimited{time.Unix(reset, 0)}
		}
		return fmt.Errorf("GitHub answered %s", res.Status)
	}
	if err := json.NewDecoder(res.Body).Decode(into); err != nil {
		return fmt.Errorf("GitHub's answer could not be read: %w", err)
	}
	return nil
}

// outcome is what a commit's check runs say together.
type outcome int

const (
	missing outcome = iota // no run of the check is listed
	running
	passed
	failed
	unrun // cancelled, or no runner ever took it
)

func checkOf(ctx context.Context, api, commit string) (outcome, error) {
	var answer struct {
		Runs []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			App        struct {
				Slug string `json:"slug"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	if err := get(ctx, api+"/commits/"+commit+"/check-runs?check_name="+checkName+"&filter=latest&per_page=100", &answer); err != nil {
		return missing, err
	}
	var seen []outcome
	for _, run := range answer.Runs {
		// Another app may post a check of the same name.
		if run.Name != checkName || run.App.Slug != "github-actions" {
			continue
		}
		switch {
		case run.Status != "completed":
			seen = append(seen, running)
		case run.Conclusion == "success":
			seen = append(seen, passed)
		case run.Conclusion == "cancelled":
			seen = append(seen, unrun)
		case run.Conclusion == "failure":
			// A job refused before it started, as for a spending limit, also
			// ends in failure. A GitHub Actions check run has its job's id.
			var job struct {
				ID       int64             `json:"id"`
				RunnerID int64             `json:"runner_id"`
				Steps    []json.RawMessage `json:"steps"`
			}
			if err := get(ctx, api+"/actions/jobs/"+strconv.FormatInt(run.ID, 10), &job); err != nil {
				return missing, err
			}
			if job.ID == run.ID && job.RunnerID == 0 && len(job.Steps) == 0 {
				seen = append(seen, unrun)
			} else {
				seen = append(seen, failed)
			}
		default:
			seen = append(seen, failed)
		}
	}
	for _, o := range []outcome{failed, running, passed, unrun} {
		if slices.Contains(seen, o) {
			return o, nil
		}
	}
	return missing, nil
}

// verdict is whether a commit of main may be installed. It may when why is "".
// A held one waits for a change; otherwise its check is still to come.
type verdict struct {
	why  string
	held bool
}

// checked reads the check of commit, which dir has fetched from source.
func checked(ctx context.Context, dir, source, commit string) (verdict, error) {
	api, err := apiURL(source)
	if err != nil {
		return verdict{}, err
	}
	got, err := checkOf(ctx, api, commit)
	if err != nil {
		return verdict{}, err
	}
	name := "the " + checkName + " check of " + short(commit)
	switch got {
	case passed:
		return verdict{}, nil
	case failed:
		return verdict{name + " failed", true}, nil
	case running:
		return verdict{why: name + " has not finished"}, nil
	case missing:
		return verdict{why: name + " is not listed yet"}, nil
	}
	// It never ran on main. The pull request's run stands in only for the very
	// same files.
	var pulls []struct {
		Number   int        `json:"number"`
		MergedAt *time.Time `json:"merged_at"`
		MergeSHA string     `json:"merge_commit_sha"`
		Head     struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := get(ctx, api+"/commits/"+commit+"/pulls", &pulls); err != nil {
		return verdict{}, err
	}
	name += " never ran, and "
	for _, pull := range pulls {
		if pull.MergedAt == nil || pull.MergeSHA != commit || pull.Base.Ref != "main" {
			continue
		}
		if _, err := git(ctx, dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", source, "refs/pull/"+strconv.Itoa(pull.Number)+"/head"); err != nil {
			return verdict{}, err
		}
		trees, err := git(ctx, dir, "rev-parse", commit+"^{tree}", pull.Head.SHA+"^{tree}")
		if err != nil {
			return verdict{}, err
		}
		if merged, head, _ := strings.Cut(trees, "\n"); merged != head {
			return verdict{name + "its pull request was checked on other files", true}, nil
		}
		got, err := checkOf(ctx, api, pull.Head.SHA)
		if err != nil {
			return verdict{}, err
		}
		if got != passed {
			return verdict{name + "its pull request's check did not pass", true}, nil
		}
		return verdict{}, nil
	}
	return verdict{name + "no merged pull request names it", true}, nil
}

// publicAPI is the API of the public repository at source.
func publicAPI(source string) (string, error) {
	path, ok := strings.CutPrefix(source, "https://github.com/")
	if !ok {
		return "", errors.New(source + " is not a GitHub repository, so its checks cannot be read")
	}
	return "https://api.github.com/repos/" + path, nil
}
