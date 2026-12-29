// Package fmguard is fm-guard, a PreToolUse hook that refuses long sleeps,
// unasked Apple sign-ins and, where the settings ask, kept Python and pushes of
// private names to a public repository.
package fmguard

import (
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/guard"
	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// limit is far below a hook's time limit on purpose: a hook that runs past that
// limit stops the call, so the guard gives up first and lets the call run.
const limit = 5 * time.Second

// Main runs the tool on the words after its name. A hook passes none; anything
// else is refused without reading the call.
func Main(args []string) {
	if len(args) > 0 {
		_, code, _ := Spec.Parse(args, os.Stdout)
		os.Exit(code)
	}
	run(os.Stdin, os.Stdout, limit)
}

// run writes a refusal for the call read from in, or nothing. It never fails:
// input it cannot read, a panic or a stall all let the call run, and it denies
// by JSON with exit status 0. The hook line must end in `|| true`: a Go crash
// exits 2, which a hook reads as a refusal.
func run(in io.Reader, out io.Writer, limit time.Duration) {
	answer := make(chan string, 1)
	go func() {
		reason := ""
		defer func() {
			if recover() != nil {
				reason = ""
			}
			answer <- reason
		}()
		var call struct {
			ToolName  string `json:"tool_name"`
			Cwd       string `json:"cwd"`
			ToolInput struct {
				Command    string `json:"command"`
				Background bool   `json:"run_in_background"`
			} `json:"tool_input"`
		}
		if json.NewDecoder(in).Decode(&call) == nil && call.ToolName == "Bash" {
			// A settings file that is missing or unreadable leaves the optional
			// rules off; the guard must never stop a call over its own setup.
			s, _ := settings.Load()
			reason = guard.Check(call.Cwd, call.ToolInput.Command, call.ToolInput.Background, s.Guard)
		}
	}()
	select {
	case reason := <-answer:
		if reason == "" {
			return
		}
		// A write error leaves no refusal to read, which lets the call run.
		_ = json.NewEncoder(out).Encode(map[string]any{
			"hookSpecificOutput": map[string]string{
				"hookEventName":            "PreToolUse",
				"permissionDecision":       "deny",
				"permissionDecisionReason": reason,
			},
		})
	case <-time.After(limit):
	}
}
