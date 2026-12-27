// Package fmstats is fm-stats, which prints token figures and a project's review
// summary. It reads only, and prints no message or log content.
package fmstats

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/fleetstats"
)

var common = []axi.Flag{
	{Name: "days", Value: "N", Def: 7, Help: "length of the window in days"},
	{Name: "until", Value: "TIME", Def: "", Help: "end of the window, as 2026-12-26 or 2026-12-26T09:00:00Z; a date alone is its midnight UTC (default now)"},
	{Name: "top", Value: "N", Def: 15, Help: "rows in each ranked list"},
	{Name: "scratch", Value: "DIR", Def: "", Help: "where the record writes its rows for a moment: inside the working copy or the task's temporary folder (default $CLAUDE_CODE_TMPDIR, else the working folder)"},
}

// optional names the columns each command leaves out unless asked for.
var optional = map[string][]string{
	"tokens": {"calls", "share"},
	"review": {"closed", "rigor", "red_checks", "failures", "interrupts", "limit_stops"},
}

func fieldsFlag(command string) axi.Flag {
	return axi.Flag{Name: "fields", Value: "a,b", Def: "", Help: "more columns: " + strings.Join(optional[command], ", ")}
}

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-stats",
	Description: "Print token figures and a project's review summary. It reads only, and prints no message or log content.",
	Commands: []*axi.Command{
		{Name: "tokens", Summary: "spend by task and model, the first mate's cost by wake kind, pictures read and reports per task",
			Flags:    append([]axi.Flag{fieldsFlag("tokens"), {Name: "data", Value: "DIR", Def: "", Help: "the app's data folder"}}, common...),
			Examples: []string{"{} tokens --days 14"}},
		{Name: "review", Summary: "a project's merged work, waits, rework and spend",
			Flags:    append([]axi.Flag{{Name: "project", Value: "KEY", Def: "", Help: "the project's key (required)"}, fieldsFlag("review")}, common...),
			Examples: []string{"{} review --project FLT --fields rigor,closed"}},
	},
	Notes: `Both read the record through infinitary-task-axi sql, so run them in a task's shell, and the session
logs on this computer (the first mate's Claude logs, the tasks' Claude and Pi logs).
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(cli(args, os.Stdout))
}

// cli returns the exit status.
func cli(args []string, stdout io.Writer) int {
	call, code, done := Spec.Parse(args, stdout)
	if done {
		return code
	}
	if err := run(call, stdout); err != nil {
		return axi.Fail(stdout, err)
	}
	return 0
}

func run(call *axi.Call, stdout io.Writer) error {
	command := call.Command.Name
	days, top := call.Int("days"), call.Int("top")
	if days < 1 || top < 1 {
		return axi.Usagef("--days and --top are at least 1")
	}
	var extra []string
	if list := call.String("fields"); list != "" {
		extra = strings.Split(list, ",")
	}
	for _, f := range extra {
		if !slices.Contains(optional[command], f) {
			return axi.Usagef("unknown field %q for %s", f, command).With("valid fields: " + strings.Join(optional[command], ", "))
		}
	}
	var project string
	if command == "review" {
		if project = call.String("project"); project == "" {
			return axi.Usagef("review needs --project").With("Run `" + Spec.Name() + " review --project <KEY>`")
		}
	}
	w, err := window(days, call.String("until"), time.Now())
	if err != nil {
		return axi.Usagef("%v", err)
	}
	scratch := call.String("scratch")
	if scratch == "" {
		scratch = os.Getenv("CLAUDE_CODE_TMPDIR")
	}
	if scratch == "" {
		scratch = "."
	}
	rec := fleetstats.AppRecord("infinitary-task-axi", scratch)
	if command == "review" {
		return fleetstats.Review(stdout, rec, project, w, top, extra)
	}
	data := call.String("data")
	if data == "" {
		account, err := user.Current()
		if err != nil {
			return err
		}
		data = filepath.Join(account.HomeDir, "Library", "Application Support", "infinitary")
	}
	// Missing logs would print as no wakes and no pictures.
	if _, err := os.Stat(filepath.Join(data, "crewmates")); err != nil {
		return fmt.Errorf("the data folder has no task logs: %w", err)
	}
	return fleetstats.Tokens(stdout, rec, data, w, top, extra)
}

func window(days int, until string, now time.Time) (fleetstats.Window, error) {
	end := now
	if until != "" {
		t, err := time.Parse(time.RFC3339, until)
		if err != nil {
			t, err = time.Parse("2006-01-02", until)
		}
		if err != nil {
			return fleetstats.Window{}, fmt.Errorf("--until %q is not a date or a time", until)
		}
		end = t
	}
	return fleetstats.Window{Since: end.AddDate(0, 0, -days), Until: end}, nil
}
