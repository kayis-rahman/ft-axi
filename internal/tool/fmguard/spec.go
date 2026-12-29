package fmguard

import "github.com/kayis-rahman/ft-axi/internal/axi"

// Spec is the tool's command table. Run with nothing, it is the hook itself.
var Spec = axi.Tool{
	Old:         "fm-guard",
	Description: "A PreToolUse hook for Bash calls that refuses single sleeps of 2 minutes or more, asc calls that could sign in to Apple and, where the settings file asks, Python that would be kept and a push that would publish a private name.",
	Commands: []*axi.Command{
		{Summary: "read one hook call on stdin and answer it: nothing to let it run, or a denial as hook JSON",
			Examples: []string{"{} 2>/dev/null || true"}},
	},
}
