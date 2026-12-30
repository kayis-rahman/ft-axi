// Package fmoutside is fm-outside, which checks the things you wait on from others and
// prints only what changed since its last run, and reads what each store says about your
// apps. It reads only.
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
	Description: "Check what you wait on from others (App Store reviews, timed workflow runs), warn as GitHub allowances run out, or read your apps' status on each store. It reads only.",
	Commands: []*axi.Command{
		{Name: "check", Summary: `read each wait in the list with "asc review status" or "gh-axi api" and say what changed since the last check`,
			Flags: []axi.Flag{
				{Name: "list", Value: "<file>", Def: "", Help: "the waits to read (required)"},
				{Name: "state", Value: "<file>", Def: "", Help: "what the last check read (default: the list's path + \".state.json\")"},
			},
			Examples: []string{"{} check --list waits.json"}},
		{Name: "stores", Summary: "read each app in the settings file on each store it is on, and say when each was read",
			Flags: []axi.Flag{
				{Name: "json", Def: false, Help: "print JSON, for a panel or another program"},
				{Name: "save", Def: false, Help: "also read reviews, tester feedback, App Review messages, comments, versions and numbers, and save the snapshot"},
			},
			Examples: []string{"{} stores", "{} stores --json", "{} stores --save"}},
	},
	Notes: `The list is {"waits":[
  {"name":"App review","kind":"asc-review","app":"APP_ID","version":"1.0"},
  {"name":"Deploy","kind":"gh-schedule","repo":"OWNER/REPO","workflow":"deploy.yml"},
  {"name":"GitHub allowance","kind":"gh-usage","owner":"OWNER","minutes":2000,"storage_gb":0.5}
]}
workflow is its ID, file name or name. gh-axi must be on the search path.
gh-schedule reads the workflow's scheduled, dispatched and follow-on (workflow_run) runs, never
its push or pull request runs.
gh-usage reads OWNER's billing usage of this month (UTC): the Actions minutes of private repositories,
in Linux minutes of their price, and the storage of Actions artifacts and Packages in GB-hours.
minutes and storage_gb are the plan's included amounts; storage_gb held all month is its GB-hour
allowance. It says each allowance once when it passes 50% and once when it passes 80% in a month,
with the repository using most, and nothing below 50%. The gh sign-in needs the user scope.
A first check reports every other wait. An unchanged check prints nothing when run as fm-outside, and says
there are 0 changes when run through ft-axi. It sends and submits nothing.
Exits 1 if any wait could not be read (its earlier reading is kept), 2 on a wrong command line.

stores takes no list: the settings file's "stores" section names the apps (docs/settings.md). It
reads the App Store with "asc review status" (the stored API key, with automatic web sign-in off)
and Google Play, itch.io and TapTap from their public pages, with no sign-in or key. Only --save
uses a Play key. A row's status
is Apple's version state, "public", "not public", or "unread" with why in its detail. A public page
shows nothing about review or testing tracks. --json prints
{"stores":[{"app","store","status","detail","read_at","url"}]}, read_at in UTC.
It exits 1 if any row is unread; every row is still printed, and --json adds no other text.

stores --save also reads, for each app on the App Store, its customer reviews, TestFlight feedback
and crashes (the API key) and the messages of its latest App Review submission ("asc web review
show", only while "asc web auth status" says the cached Apple session is live; it never signs in),
and the comments of an itch.io page and reviews of a public TapTap page. It also reads each App
Store app's nightly (the newest processed, unexpired iOS build in TestFlight) and production (the
iOS version on sale) with "asc builds list" and "asc versions list" (the API key). With
"play_key_file" in the settings it also reads, for each app on Google Play, the releases of its
production, open, closed and internal tracks, from them its nightly (the published testing release
with the highest version code) and production (the same on the production track), and the reviews in the account's monthly reports ("play_reports_bucket"), which
Google writes 3 to 7 days late. It also saves counts: for Google Play, the new devices and
store page visitors of 28 days and the installed active devices, from the account's installs and
store performance reports; for the App Store, the testers who have the app installed from
TestFlight, as ours (internal testers and "our_testers" in the settings) and others. Without the key Google Play versions are "pending", which is not
unread. It only reads and posts no reply. It saves all of it in
~/Library/Application Support/fm-stores/: snapshot.json, one history/DAY.json a day and seen.json,
readable by the owner only. An item is "new" in the first read that shows it. A listing status,
its versions, its numbers or a source that cannot be read has state "unread" and keeps what it last showed,
marked stale. No tester email address is kept. With --json it prints the snapshot. It exits 1 if anything is unread;
the snapshot is saved all the same. "ft-axi timer stores" runs it daily and reads again after 5, 30
and 120 minutes what failed, here or in its own read.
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
		if call.Bool("save") {
			return saveStores(call.Bool("json"), out)
		}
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

func saveStores(asJSON bool, out io.Writer) int {
	snap, keeper, err := save()
	if err != nil {
		return axi.Fail(out, err)
	}
	if asJSON {
		if err := json.NewEncoder(out).Encode(snap); err != nil {
			return axi.Fail(out, err)
		}
		// The unread sources say why, and more text would not parse.
		if snap.Unread() > 0 {
			return 1
		}
		return 0
	}
	var d toon.Doc
	var stores, sources, versions, numbers [][]any
	for _, l := range snap.Stores {
		detail, _ := axi.Truncate(l.Detail, 300)
		why, _ := axi.Truncate(l.Why, 300)
		stores = append(stores, []any{l.App, l.Store, l.Status, detail, l.State, why})
		if v := l.Versions; v != nil {
			why, _ := axi.Truncate(v.Why, 300)
			versions = append(versions, []any{l.App, l.Store, v.State, v.Nightly.String(), v.Production.String(), why})
		}
		if n := l.Numbers; n != nil {
			why, _ := axi.Truncate(n.Why, 300)
			var ours, others any = "", ""
			if t := n.Testers; t != nil {
				ours, others = t.Ours, t.Others
			}
			numbers = append(numbers, []any{l.App, l.Store, n.State, value(n.NewDevices), value(n.PageVisitors), value(n.ActiveDevices), ours, others, why})
		}
		for _, s := range l.Sources {
			fresh := 0
			for _, it := range s.Items {
				if it.New {
					fresh++
				}
			}
			why, _ := axi.Truncate(s.Why, 300)
			sources = append(sources, []any{l.App, l.Store, s.Source, s.State, len(s.Items), fresh, why})
		}
	}
	d.Field("saved", axi.Tilde(keeper.Path()))
	d.Table("stores", "none", []string{"app", "store", "status", "detail", "state", "why"}, stores)
	d.Table("versions", "none", []string{"app", "store", "state", "nightly", "production", "why"}, versions)
	d.Table("numbers", "none", []string{"app", "store", "state", "new_devices", "page_visitors", "active_devices", "testers_ours", "testers_others", "why"}, numbers)
	d.Table("sources", "none", []string{"app", "store", "source", "state", "items", "new", "why"}, sources)
	if _, err := io.WriteString(out, d.String()); err != nil {
		return axi.Fail(out, err)
	}
	if n := snap.Unread(); n > 0 {
		return axi.Fail(out, fmt.Errorf("%d reads failed", n))
	}
	return 0
}

// value is the number of a count, "" for none.
func value(c *outside.Count) any {
	if c == nil {
		return ""
	}
	return c.Value
}

func save() (outside.Snapshot, outside.Keeper, error) {
	cfg, err := settings.LoadStores()
	if err != nil {
		return outside.Snapshot{}, outside.Keeper{}, err
	}
	keeper, err := outside.NewKeeper(cfg)
	if err != nil {
		return outside.Snapshot{}, keeper, err
	}
	unlock, err := keeper.Lock(true)
	if err != nil {
		return outside.Snapshot{}, keeper, err
	}
	defer unlock()
	snap, err := keeper.Save(context.Background())
	return snap, keeper, err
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
