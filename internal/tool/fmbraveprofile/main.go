// Package fmbraveprofile is fm-brave-profile, which starts Brave on a kept sign-in profile with
// its own remote-debugging port, or reuses the one already running, and keeps
// the list of which owner opened each tab.
package fmbraveprofile

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(run(context.Background(), args, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, out, warn io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	if err := act(ctx, call, out, warn); err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func act(ctx context.Context, call *axi.Call, out, warn io.Writer) error {
	var d toon.Doc
	print := func() { fmt.Fprint(out, d.String()) }
	if err := use(); err != nil {
		return err
	}
	switch call.Command.Name {
	case "url":
		if err := known(call.Args[0]); err != nil {
			return err
		}
		u, err := braveprofile.URL(ctx, call.Args[0])
		if err != nil {
			return err
		}
		fmt.Fprintln(out, u)
	case "start":
		if err := known(call.Args[0]); err != nil {
			return err
		}
		r, err := braveprofile.Start(ctx, call.Args[0], call.Bool("headed"))
		if err != nil {
			return err
		}
		if r.Warning != "" {
			fmt.Fprintln(warn, "warning:", r.Warning)
		}
		state := "started"
		if r.Reused {
			state = "reused"
		}
		d.Field("profile", r.Profile)
		d.Field("state", state)
		d.Field("url", r.URL)
		help := []string{"Run `" + Spec.Name() + " tab open " + r.Profile + " <url> --owner <key>` for a tab of your own"}
		if call.Bool("headed") && braveprofile.Mode(ctx, r.Profile) == "hidden" {
			d.Field("window", "hidden")
			help = append(help, "It was already running hidden; `"+Spec.Name()+" show "+r.Profile+" --owner <key>` restarts it as a window")
		}
		d.List("help", help...)
		print()
	case "show", "hide":
		return switchWindow(ctx, call, out, warn)
	case "label":
		return label(call, out)
	case "status":
		st := braveprofile.Status(ctx)
		var rows [][]any
		for _, n := range braveprofile.Names() {
			s, mode := "down", ""
			if st[n].Up {
				s, mode = "up", braveprofile.Mode(ctx, n)
			}
			var unlisted any = 0
			sites, err := braveprofile.UnlistedSites(ctx, n)
			switch {
			case err != nil:
				unlisted = "unreadable"
				fmt.Fprintf(warn, "warning: unlisted tabs of %s not read: %v\n", n, err)
			case len(sites) > 0:
				unlisted = len(sites)
			}
			rows = append(rows, []any{n, st[n].Port, s, mode, unlisted, counted(sites)})
		}
		d.Field("count", len(rows))
		d.Table("profiles", "no profiles", []string{"name", "port", "state", "window", "unlisted", "sites"}, rows)
		print()
	default:
		return tab(ctx, call, out, warn)
	}
	return nil
}

// counted writes each name of a sorted list once, with how often it is there.
func counted(sorted []string) string {
	var parts []string
	for i := 0; i < len(sorted); {
		j := i
		for j < len(sorted) && sorted[j] == sorted[i] {
			j++
		}
		part := sorted[i]
		if j-i > 1 {
			part += fmt.Sprintf(" x%d", j-i)
		}
		parts = append(parts, part)
		i = j
	}
	return strings.Join(parts, ", ")
}

func label(call *axi.Call, out io.Writer) error {
	names := call.Args
	for _, n := range names {
		if err := known(n); err != nil {
			return err
		}
	}
	if len(names) == 0 {
		names = braveprofile.Names()
	}
	root, err := braveprofile.ProfileRoot()
	if err != nil {
		return err
	}
	var rows [][]any
	for _, n := range names {
		l := braveprofile.Profiles[n]
		if l.Label == "" {
			rows = append(rows, []any{n, "skipped", "no label in the settings file"})
			continue
		}
		if err := braveprofile.ApplyLabel(filepath.Join(root, n), l); err != nil {
			why, _ := axi.Truncate(err.Error(), 200)
			rows = append(rows, []any{n, "skipped", why})
			continue
		}
		rows = append(rows, []any{n, "labelled", l.Label + " (" + l.ColourName + ")"})
	}
	var d toon.Doc
	d.Field("count", len(rows))
	d.Table("profiles", "no profiles", []string{"name", "result", "detail"}, rows)
	fmt.Fprint(out, d.String())
	return nil
}
