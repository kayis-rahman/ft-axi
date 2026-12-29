package fmbraveprofile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const stopsTool = "infinitary-stops-axi"

// shellQuote quotes for the shell that runs a task-close stop.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func closeAllCommand(owner string) (string, error) {
	return ownCommand("tab close-all --owner " + shellQuote(owner))
}

// ownCommand is this tool run again with args, for a task-close stop.
func ownCommand(args string) (string, error) {
	exe, words, err := invocation.Command()
	if err != nil {
		return "", err
	}
	return commandLine(exe, words, args), nil
}

func commandLine(exe string, words []string, args string) string {
	command := shellQuote(exe)
	for _, word := range words {
		command += " " + word
	}
	return command + " " + args
}

func registerStop(ctx context.Context, owner string) error {
	cmd, err := closeAllCommand(owner)
	if err != nil {
		return fmt.Errorf("task-close stop not registered: %w", err)
	}
	return addCloseStop(ctx, owner, cmd)
}

// RegisterStop is the task-close stop for a tab another area of ft-axi opens,
// whose own words would not run close-all.
func RegisterStop(ctx context.Context, owner string) error {
	exe, _, err := invocation.Command()
	if err != nil {
		return fmt.Errorf("task-close stop not registered: %w", err)
	}
	return addCloseStop(ctx, owner, commandLine(exe, []string{"browser"}, "tab close-all --owner "+shellQuote(owner)))
}

func addCloseStop(ctx context.Context, owner, cmd string) error {
	return addStop(ctx, "close browser tabs of "+owner, cmd, "close the tabs yourself with: "+cmd)
}

func addStop(ctx context.Context, label, cmd, byHand string) error {
	out, err := exec.CommandContext(ctx, stopsTool, "add", "--label", label, cmd).CombinedOutput()
	if err != nil {
		return fmt.Errorf("task-close stop not registered (%v %s); %s", err, strings.TrimSpace(string(out)), byHand)
	}
	return nil
}

// tab runs one tab verb.
func tab(ctx context.Context, call *axi.Call, out, warn io.Writer) error {
	owner := call.String("owner")
	verb := strings.TrimPrefix(call.Command.Name, "tab ")
	if owner == "" {
		return axi.Usagef("--owner is required for `%s tab %s`", Spec.Name(), verb).With("pass your task key: --owner <key>")
	}
	pos := call.Args
	k := keeper(warn)
	n := braveprofile.NewTab{Owner: owner}
	if verb == "open" || verb == "add" {
		n.Keep, n.PID, n.Profile = call.Bool("keep"), call.Int("pid"), pos[0]
		if err := known(n.Profile); err != nil {
			return err
		}
	}
	var d toon.Doc
	switch verb {
	case "open":
		url := "about:blank"
		if len(pos) == 2 {
			url = pos[1]
		}
		id, err := k.Open(ctx, n, url)
		if err != nil {
			return err
		}
		// The bare id: scripts capture it.
		fmt.Fprintln(out, id)
		return nil
	case "add":
		if err := k.Add(ctx, n, pos[1]); err != nil {
			return err
		}
		d.Field("tab", pos[1]+" listed for "+owner)
	case "keep":
		if err := k.Keep(ctx, owner, pos[0]); err != nil {
			return err
		}
		d.Field("tab", pos[0]+" kept")
	case "close":
		if err := k.Close(ctx, owner, pos[0]); err != nil {
			return err
		}
		d.Field("tab", pos[0]+" closed")
	case "list":
		tabs, err := k.List(ctx, owner)
		if err != nil {
			return err
		}
		var rows [][]any
		for _, t := range tabs {
			mark := "closes"
			if t.Keep {
				mark = "kept"
			}
			rows = append(rows, []any{t.ID, t.Profile, mark})
		}
		d.Field("count", len(rows))
		d.Table("tabs", "0 tabs listed for owner "+owner, []string{"id", "profile", "mark"}, rows)
		if len(rows) > 0 {
			d.List("help", "Run `"+Spec.Name()+" tab close <id> --owner "+owner+"` when a step is done")
		}
	case "close-all":
		// A helper that will not close must not leave the tabs open.
		driver := closeDriver(ctx, owner)
		closed, err := k.CloseAll(ctx, owner)
		if err := errors.Join(driver, err); err != nil {
			return err
		}
		d.Field("tabs", fmt.Sprintf("closed %d of %s", closed, owner))
	}
	fmt.Fprint(out, d.String())
	return nil
}
