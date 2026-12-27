// Package fmstopfolder is fm-stop-folder, which ends what still runs from a task's build folder.
package fmstopfolder

import (
	"fmt"
	"os"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/folderstop"
	"github.com/kayis-rahman/ft-axi/internal/linefree"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-stop-folder",
	Description: "End what still runs from a task's folder under BuildCache. It deletes nothing.",
	Commands: []*axi.Command{
		{Args: "<build folder>", Min: 1, Max: 1,
			Summary: "end every program that works in, runs from or holds a file open in the folder, and their\nchildren: an end request, then a kill after five seconds. An app under /Applications or /System\nthat only holds a file open there is named and left.",
			Flags:   []axi.Flag{{Name: "n", Def: false, Help: "only list them"}},
			Examples: []string{"{} -n \"/Volumes/Extra Disk/BuildCache/TASK-1\"",
				"{} \"/Volumes/Extra Disk/BuildCache/TASK-1\""},
			Hints: map[string]string{"dry-run": "to only list, use -n", "dryrun": "to only list, use -n"}},
	},
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	call, code, done := Spec.Parse(args, os.Stdout)
	if done {
		os.Exit(code)
	}
	listed := call.Bool("n")
	report, err := folderstop.Stop(call.Args[0], listed)
	if report.Folder != "" {
		fmt.Print(render(report, listed))
	}
	if err != nil {
		os.Exit(axi.Fail(os.Stdout, err))
	}
}

func render(r folderstop.Report, listed bool) string {
	rows := func(list []linefree.Proc) [][]any {
		var rows [][]any
		for _, p := range list {
			rows = append(rows, []any{p.PID, p.Name, p.Started})
		}
		return rows
	}
	var d toon.Doc
	d.Field("folder", r.Folder)
	d.Field("count", len(r.Found))
	d.Table("programs", "0 programs to end in this folder", []string{"pid", "name", "started"}, rows(r.Found))
	if len(r.Left) > 0 {
		d.Table("left_running", "", []string{"pid", "name", "started"}, rows(r.Left))
		d.List("note", "left_running are installed apps that only hold a file open there")
	}
	switch {
	case listed && len(r.Found) > 0:
		d.Field("result", "listed only, nothing ended")
		d.List("help", "Run `"+Spec.Name()+" <build folder>` without -n to end them")
	case len(r.Found) > 0:
		d.Field("result", fmt.Sprintf("ended %d of %d programs", r.Ended, len(r.Found)))
	}
	return d.String()
}
