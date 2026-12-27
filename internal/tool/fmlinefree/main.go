// Package fmlinefree is fm-line-free, which lists what holds memory on this Mac and why each
// program is kept. It reads only, signals nothing, and takes no options.
package fmlinefree

import (
	"encoding/json"
	"os"
	"os/user"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/linefree"
)

// listMinBytes is 256 MiB of resident memory: smaller programs are not listed.
const listMinBytes = 256 << 20

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-line-free",
	Description: "List what holds memory on this Mac and why each program is kept. It reads only.",
	Commands: []*axi.Command{
		{Name: "list", Summary: "print JSON of finished tasks' kept programs, the stops they kept, each heavy-run line run\nwith its memory, and each program of 256 MiB or more with its resident memory and the reason it is kept",
			Examples: []string{"{} list"}},
	},
	Notes: "It closes nothing and signals nothing. list prints JSON, not TOON: the app's line panel reads it.\n",
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	_, code, done := Spec.Parse(args, os.Stdout)
	if done {
		os.Exit(code)
	}
	// The home folder comes from the account, not from the environment.
	account, err := user.Current()
	if err != nil {
		os.Exit(axi.Fail(os.Stdout, err))
	}
	rep := linefree.Gather(account.HomeDir, linefree.RunOS, listMinBytes)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		os.Exit(axi.Fail(os.Stdout, err))
	}
}
