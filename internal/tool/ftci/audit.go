package ftci

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/ci"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

func audit(ctx context.Context, c *ci.Client, call *axi.Call, d *toon.Doc) (int, []ci.Unread, error) {
	var repos, other []string
	var kept ci.Kept
	var unread []ci.Unread
	cfg, err := settings.LoadCI()
	if err == nil {
		other = cfg.OtherRunners
		if cfg.ToolCache != "" {
			found, readErr := readKept(cfg.ToolCache)
			if readErr != nil {
				unread = append(unread, ci.Unread{What: "kept toolchains", Why: readErr.Error()})
			}
			kept = found
		}
	}
	if repo := call.String("repo"); repo != "" {
		if !repoName.MatchString(repo) || strings.Contains(repo, "..") {
			return 0, nil, axi.Usagef("--repo %q is not OWNER/NAME", repo)
		}
		repos = []string{repo}
	} else if err != nil {
		return 0, nil, (&axi.Error{Code: 1, Message: err.Error()}).With("Run `" + Spec.Name() + " audit --repo OWNER/NAME`, which needs no settings")
	} else {
		for _, r := range cfg.Repos {
			repos = append(repos, cfg.GitHubOwner+"/"+r)
		}
	}

	var stages, misses, stale [][]any
	jobs := 0
	for _, repo := range repos {
		r := c.Audit(ctx, repo, other, kept)
		jobs += len(r.Jobs)
		for _, stage := range ci.Stages {
			var checks []string
			for _, j := range r.Jobs {
				if !slices.Contains(j.Stages, stage) {
					continue
				}
				check := j.Check
				if s := j.Sizes[stage]; len(s) > 0 {
					check += " (" + strings.Join(s, " or ") + ")"
				}
				checks = append(checks, check)
			}
			if len(checks) > 0 {
				stages = append(stages, []any{repo, stage, strings.Join(checks, "; ")})
			}
		}
		for _, m := range r.Misses {
			detail, _ := axi.Truncate(m.Detail, cell)
			misses = append(misses, []any{repo, m.Check, m.Miss, detail})
		}
		for _, s := range r.Stale {
			stale = append(stale, []any{repo, s})
		}
		unread = append(unread, r.Unread...)
	}

	seen := plural(jobs, "job") + " in " + plural(len(repos), "repository")
	d.Field("audited", seen)
	d.Table("stages", "no workflow job was found", []string{"repo", "stage", "checks"}, stages)
	// With something unread, "none" would claim more than was seen.
	switch {
	case len(misses) > 0:
		n := fmt.Sprintf("%d misses", len(misses))
		if len(misses) == 1 {
			n = "1 miss"
		}
		d.Field("count", n)
		d.Table("misses", "", []string{"repo", "check", "miss", "detail"}, misses)
	case len(unread) > 0:
		d.Field("misses", "none in what could be read")
	default:
		d.Field("misses", "0 misses")
	}
	if len(stale) > 0 {
		d.Table("rows_matching_nothing", "", []string{"repo", "row"}, stale)
	}
	if len(misses) > 0 {
		d.List("help", fmt.Sprintf("the stage table goes under a \"CI stages\" heading in the project's AGENTS.md (docs/ci.md); `%s audit` only reports", Spec.Name()))
	}
	return len(misses), unread, nil
}

// readKept reads the kept toolchain folder the settings file names.
func readKept(folder string) (ci.Kept, error) {
	if rest, ok := strings.CutPrefix(folder, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		folder = filepath.Join(home, rest)
	}
	return ci.ReadKept(folder)
}
