// Package ftnames is `ft-axi names`: whether the commits a push would publish
// hold a name from this Mac's private list.
package ftnames

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/privatenames"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Description: "Check the commits a push would publish against this Mac's private-name list.",
	Commands: []*axi.Command{
		{Name: "check", Args: "[ref...]", Summary: "search the commits the remote does not have, and the branch name, for listed names (default: HEAD)", Max: 100,
			Flags:    []axi.Flag{{Name: "remote", Value: "NAME", Def: "", Help: "the remote pushed to (default: the branch's own, else origin)"}},
			Examples: []string{"{} check", "{} check --remote origin my-branch"}},
	},
	Notes: `The list is a file named by the settings file's guard.private_names (docs/settings.md). Where
that section is, {} check fails when the list is missing or empty, and the guard hook runs the
same check before a git push to a listed repository. Where it is not, the check says it did
not run and exits 0. It reads only. It never prints a listed name, only its line in the list.
`,
	Live: live,
}

// rules is this Mac's section, nil where it has none. A settings file that is
// there and cannot be read is an error: it may be the one that asks.
func rules() (*settings.PrivateNames, error) {
	s, err := settings.Load()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Guard.PrivateNames, nil
}

const unset = "no guard.private_names section in the settings file"

// live is nested under one key: the home view of every area shows it too.
func live(d *toon.Doc) { d.Object("private_names", func() { state(d) }) }

func state(d *toon.Doc) {
	r, err := rules()
	if err == nil && r == nil {
		d.Field("check", "off: "+unset)
		return
	}
	var list privatenames.List
	if err == nil {
		err = r.Valid()
	}
	if err == nil {
		list, err = privatenames.Load(r.List)
	}
	if err != nil {
		d.Field("check", "failing: "+err.Error())
		return
	}
	d.Field("check", "on")
	d.Field("names", len(list))
	d.List("repos", r.Repos...)
}

// Main runs the tool on the words after its name.
func Main(args []string) { os.Exit(command(context.Background(), ".", args, os.Stdout)) }

func command(ctx context.Context, dir string, args []string, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var d toon.Doc
	r, err := rules()
	if err != nil {
		return axi.Fail(out, err)
	}
	if r == nil {
		d.Field("check", "not run: "+unset)
		_, err = io.WriteString(out, d.String())
		if err != nil {
			return axi.Fail(out, err)
		}
		return 0
	}
	if err := r.Valid(); err != nil {
		return axi.Fail(out, err)
	}
	list, err := privatenames.Load(r.List)
	if err != nil {
		return axi.Fail(out, err)
	}
	found, commits, err := privatenames.Outgoing(ctx, dir, privatenames.Push{Remote: call.String("remote"), Refs: call.Args}, list)
	if err != nil {
		return axi.Fail(out, err)
	}
	d.Field("commits", commits)
	var table [][]any
	for _, f := range found {
		table = append(table, []any{f.Commit, f.Where, f.Line})
	}
	d.Table("found", "none", []string{"commit", "where", "list_line"}, table)
	if _, err := io.WriteString(out, d.String()); err != nil {
		return axi.Fail(out, err)
	}
	if len(found) > 0 {
		return 1
	}
	return 0
}
