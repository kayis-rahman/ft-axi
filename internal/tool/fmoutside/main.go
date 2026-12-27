// Package fmoutside is fm-outside, which checks the things you wait on from others and
// prints only what changed since its last run, and reads your apps' status on each store. It
// reads only.
package fmoutside

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/outside"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-outside",
	Description: "Check what you wait on from others (App Store reviews, scheduled workflow runs) and say what changed, or read your apps' status on each store. It reads only.",
	Commands: []*axi.Command{
		{Name: "check", Summary: `read each wait in the list with "asc review status" or "gh run list" and say what changed since the last check`,
			Flags: []axi.Flag{
				{Name: "list", Value: "<file>", Def: "", Help: "the waits to read (required)"},
				{Name: "state", Value: "<file>", Def: "", Help: "what the last check read (default: the list's path + \".state.json\")"},
			},
			Examples: []string{"{} check --list waits.json"}},
		{Name: "stores", Summary: "read each app in the settings file on each store it is on, and say when each was read",
			Flags:    []axi.Flag{{Name: "json", Def: false, Help: "print JSON, for a panel or another program"}},
			Examples: []string{"{} stores", "{} stores --json"}},
	},
	Notes: `The list is {"waits":[
  {"name":"App review","kind":"asc-review","app":"APP_ID","version":"1.0"},
  {"name":"Deploy","kind":"gh-schedule","repo":"OWNER/REPO","workflow":"deploy.yml"}
]}
A first check reports every wait. An unchanged check prints nothing when run as fm-outside, and says
there are 0 changes when run through ft-axi. It sends and submits nothing.
Exits 1 if any wait could not be read (its earlier reading is kept), 2 on a wrong command line.

stores takes no list: the settings file's "stores" section names the apps (docs/settings.md). It
reads the App Store with "asc review status" (the stored API key, with automatic web sign-in off)
and Google Play, itch.io and TapTap from their public pages, with no sign-in or key. A row's status
is Apple's version state, "public", "not public", or "unread" with why in its detail. A public page
shows nothing about review or testing tracks. --json prints
{"stores":[{"app","store","status","detail","read_at","url"}]}, read_at in UTC.
It exits 1 if any row is unread; every row is still printed, and --json adds no other text.
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(command(args, os.Stdout))
}

func command(args []string, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	if call.Command.Name == "stores" {
		return stores(call.Bool("json"), out)
	}
	list, state := call.String("list"), call.String("state")
	if list == "" {
		return axi.Fail(out, axi.Usagef("--list is required").With("Run `"+Spec.Name()+" check --list <file>`"))
	}
	if state == "" {
		state = list + ".state.json"
	}
	waits, err := outside.ReadList(list)
	if err == nil {
		err = outside.Check(context.Background(), waits, state, func(r outside.Report) error {
			_, err := io.WriteString(out, render(r))
			return err
		})
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func stores(asJSON bool, out io.Writer) int {
	cfg, err := settings.LoadStores()
	if err != nil {
		return axi.Fail(out, err)
	}
	all, unread := outside.Stores(context.Background(), cfg.Apps)
	if asJSON {
		if err := json.NewEncoder(out).Encode(map[string]any{"stores": all}); err != nil {
			return axi.Fail(out, err)
		}
		// The unread rows say why, and more text would not parse.
		if unread != nil {
			return 1
		}
		return 0
	}
	var d toon.Doc
	rows := make([][]any, len(all))
	for i, s := range all {
		detail, _ := axi.Truncate(s.Detail, 300)
		rows[i] = []any{s.App, s.Store, s.Status, detail, s.ReadAt, s.URL}
	}
	d.Table("stores", "none", []string{"app", "store", "status", "detail", "read_at", "url"}, rows)
	if _, err := io.WriteString(out, d.String()); err != nil {
		return axi.Fail(out, err)
	}
	if unread != nil {
		return axi.Fail(out, unread)
	}
	return 0
}

// render is empty for an unchanged check under the old name, which scheduled
// checks take as nothing to do.
func render(r outside.Report) string {
	var d toon.Doc
	var changes, unread [][]any
	for _, c := range r.Changes {
		changes = append(changes, []any{c.Name, c.Now, c.Was})
	}
	for _, u := range r.Unread {
		why, _ := axi.Truncate(u.Why, 300)
		unread = append(unread, []any{u.Name, why})
	}
	if len(changes) > 0 {
		d.Field("count", fmt.Sprintf("%d changes in %d waits", len(changes), r.Waits))
		d.Table("changes", "", []string{"name", "now", "was"}, changes)
	} else if len(unread) == 0 && invocation.Name("fm-outside") != "fm-outside" {
		d.Field("changes", fmt.Sprintf("0 changes in %d waits since the last check", r.Waits))
	}
	if len(unread) > 0 {
		d.Table("unread", "", []string{"name", "why"}, unread)
	}
	return d.String()
}
