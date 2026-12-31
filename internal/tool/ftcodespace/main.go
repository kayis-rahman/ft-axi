// Package ftcodespace is `ft-axi codespace`: create, start, stop, delete and
// show the one codespace of the repository the settings file names.
package ftcodespace

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/codespace"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Spec is the tool's command table. It has no old name.
var Spec = axi.Tool{
	Description: "Create, start, stop, delete and show the one GitHub codespace of the settings file's repository.",
	Commands: []*axi.Command{
		{Name: "status", Summary: "show the codespace and this month's core-hours, storage and billed amount",
			Examples: []string{"{} status"}},
		{Name: "create", Summary: fmt.Sprintf("create it when there is none: %d cores, stopped after %d idle minutes, deleted after %d days\nstopped; refused unless the $0 budget was checked and nothing is billed this month",
			codespace.Cores, codespace.IdleMinutes, codespace.RetentionMinutes/(24*60)),
			Examples: []string{"{} create"}},
		{Name: "start", Summary: "start it and wait until it is available", Examples: []string{"{} start"}},
		{Name: "stop", Summary: "stop it and wait until it is shut down; its disk is kept", Examples: []string{"{} stop"}},
		{Name: "delete", Args: "<name>", Min: 1, Max: 1,
			Summary:  "delete the codespace of that name; refused while GitHub reports uncommitted or unpushed\nwork, or reports nothing about it",
			Examples: []string{"{} delete fuzzy-space"}},
	},
	Notes: `The settings file's "codespace" section names the repository and the day its $0 budget was checked
(docs/codespace.md). It reaches GitHub through gh-axi, whose sign-in needs the "codespace" and "user" scopes.
GitHub reports only the checked-out branch: before delete, push other branches, stashes and worktrees.
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(command(context.Background(), codespace.New(), args, os.Stdout))
}

func command(ctx context.Context, c *codespace.Client, args []string, out io.Writer) int {
	// The bare view is the codespace, not the command list Parse would give.
	if len(args) == 0 {
		args = []string{"status"}
	}
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	cfg, err := settings.LoadCodespace()
	if err != nil {
		return axi.Fail(out, err)
	}
	found, err := c.List(ctx, cfg.Repo)
	if err != nil {
		return axi.Fail(out, explain(err))
	}
	var d toon.Doc
	switch call.Command.Name {
	case "status":
		err = status(ctx, c, cfg, found, &d)
	case "create":
		err = create(ctx, c, cfg, found, &d)
	case "start":
		err = start(ctx, c, cfg.Repo, found, &d)
	case "stop":
		err = stop(ctx, c, cfg.Repo, found, &d)
	case "delete":
		err = remove(ctx, c, cfg.Repo, call.Args[0], found, &d)
	}
	// What was read or made is shown also when a later step failed.
	if _, werr := io.WriteString(out, d.String()); werr != nil {
		return 1
	}
	if err != nil {
		return axi.Fail(out, explain(err))
	}
	return 0
}

// explain adds the one fix a refused sign-in has.
func explain(err error) error {
	if strings.Contains(err.Error(), "Insufficient permissions") {
		return (&axi.Error{Code: 1, Message: err.Error()}).With("the GitHub sign-in needs the codespace scope; docs/codespace.md says how its owner adds it")
	}
	return err
}

var fields = []string{"name", "state", "cores", "idle_minutes", "expires", "branch", "unpushed", "uncommitted", "last_used"}

func show(d *toon.Doc, found ...codespace.Codespace) {
	var rows [][]any
	for _, cs := range found {
		cores, idle := any("unknown"), any("unknown")
		if cs.Machine != nil {
			cores = cs.Machine.CPUs
		}
		if cs.IdleTimeoutMinutes != nil {
			idle = *cs.IdleTimeoutMinutes
		}
		branch, unpushed, uncommitted := "unknown", any("unknown"), any("unknown")
		if g := cs.Git; g != nil {
			branch = g.Ref
			if g.Unpushed != nil {
				unpushed = *g.Unpushed
			}
			if g.Uncommitted != nil {
				uncommitted = *g.Uncommitted
			}
		}
		rows = append(rows, []any{cs.Name, cs.State, cores, idle, cs.RetentionExpiresAt, branch, unpushed, uncommitted, cs.LastUsedAt})
	}
	d.Table("codespace", "0 codespaces", fields, rows)
}

func round(f float64) float64 { return math.Round(f*100) / 100 }

func status(ctx context.Context, c *codespace.Client, cfg *settings.Codespace, found []codespace.Codespace, d *toon.Doc) error {
	d.Field("repo", cfg.Repo)
	show(d, found...)
	u, err := c.Usage(ctx)
	if err != nil {
		return fmt.Errorf("usage was not read: %w", err)
	}
	d.Field("month", c.Now().UTC().Format("2006-01"))
	d.Field("core_hours", round(u.CoreHours))
	d.Field("storage_gb_months", round(u.StorageGBMonths))
	d.Field("billed_usd", round(u.BilledUSD))
	return nil
}

// one is the codespace start and stop act on. Two would leave the choice to
// chance.
func one(repo string, found []codespace.Codespace) (codespace.Codespace, error) {
	switch len(found) {
	case 0:
		return codespace.Codespace{}, (&axi.Error{Code: 1, Message: repo + " has no codespace"}).With("Run `" + Spec.Name() + " create`")
	case 1:
		return found[0], nil
	}
	var names []string
	for _, cs := range found {
		names = append(names, cs.Name)
	}
	return codespace.Codespace{}, (&axi.Error{Code: 1, Message: fmt.Sprintf("%s has %d codespaces, and only one is kept: %s", repo, len(found), strings.Join(names, ", "))}).
		With("Delete the extra one with `" + Spec.Name() + " delete <name>`")
}

func create(ctx context.Context, c *codespace.Client, cfg *settings.Codespace, found []codespace.Codespace, d *toon.Doc) error {
	if len(found) > 0 {
		d.Field("unchanged", "a codespace is already there")
		show(d, found...)
		return nil
	}
	if cfg.BudgetChecked == "" {
		return fmt.Errorf("nothing was created: the settings file has no budget_checked day; check the $0 Codespaces budget that stops usage, then record the day (docs/codespace.md)")
	}
	u, err := c.Usage(ctx)
	if err != nil {
		return fmt.Errorf("usage was not read, so nothing was created: %w", err)
	}
	if u.BilledUSD > 0 {
		return fmt.Errorf("nothing was created: GitHub bills %.2f USD of codespace use this month, so the budget is not $0", u.BilledUSD)
	}
	cs, err := c.Create(ctx, cfg.Repo)
	if err != nil {
		return err
	}
	cs, err = c.Wait(ctx, cs, "Available")
	d.Field("created", cs.Name)
	show(d, cs)
	if err != nil {
		return err
	}
	// An organization or account limit can shorten what was asked for.
	if cs.IdleTimeoutMinutes == nil || *cs.IdleTimeoutMinutes != codespace.IdleMinutes ||
		cs.RetentionPeriodMinutes == nil || *cs.RetentionPeriodMinutes != codespace.RetentionMinutes {
		return fmt.Errorf("the codespace was created, but GitHub did not give it a %d minute idle timeout and %d minute retention", codespace.IdleMinutes, codespace.RetentionMinutes)
	}
	return nil
}

func start(ctx context.Context, c *codespace.Client, repo string, found []codespace.Codespace, d *toon.Doc) error {
	cs, err := one(repo, found)
	if err != nil {
		return err
	}
	switch cs.State {
	case "Available":
		d.Field("unchanged", "it is already available")
		show(d, cs)
		return nil
	case "Created", "Queued", "Provisioning", "Awaiting", "Starting":
		// Already on its way up.
	default:
		// GitHub refuses to start one that is still shutting down.
		if cs.State == "ShuttingDown" {
			if cs, err = c.Wait(ctx, cs, "Shutdown"); err != nil {
				return err
			}
		}
		if err := c.Start(ctx, cs.Name); err != nil {
			return err
		}
		cs.State = "Starting"
	}
	cs, err = c.Wait(ctx, cs, "Available")
	show(d, cs)
	return err
}

func stop(ctx context.Context, c *codespace.Client, repo string, found []codespace.Codespace, d *toon.Doc) error {
	cs, err := one(repo, found)
	if err != nil {
		return err
	}
	switch cs.State {
	case "Shutdown", "Archived":
		d.Field("unchanged", "it is already stopped")
		show(d, cs)
		return nil
	case "ShuttingDown":
	default:
		if err := c.Stop(ctx, cs.Name); err != nil {
			return err
		}
		cs.State = "ShuttingDown"
	}
	cs, err = c.Wait(ctx, cs, "Shutdown")
	show(d, cs)
	return err
}

// unsaved says why deleting cs could lose work, or "" when GitHub reports none.
func unsaved(cs codespace.Codespace) string {
	g := cs.Git
	switch {
	case cs.PendingOperation:
		return "GitHub is still changing it"
	case g == nil || g.Unpushed == nil || g.Uncommitted == nil || g.Ahead == nil:
		return "GitHub did not say whether it holds unpushed work"
	case *g.Uncommitted:
		return "it holds uncommitted changes on " + g.Ref
	case *g.Unpushed || *g.Ahead > 0:
		return "it holds unpushed commits on " + g.Ref
	}
	return ""
}

func remove(ctx context.Context, c *codespace.Client, repo, name string, found []codespace.Codespace, d *toon.Doc) error {
	for _, cs := range found {
		if cs.Name != name {
			continue
		}
		if why := unsaved(cs); why != "" {
			show(d, cs)
			return (&axi.Error{Code: 1, Message: "not deleted: " + why}).With("Start it and push the work, then delete it")
		}
		if err := c.Delete(ctx, name); err != nil {
			return err
		}
		d.Field("deleted", name)
		return nil
	}
	d.Field("unchanged", fmt.Sprintf("%s has no codespace named %s", repo, name))
	show(d, found...)
	return nil
}
