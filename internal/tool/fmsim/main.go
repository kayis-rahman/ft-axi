// Package fmsim is fm-sim, which lets runs on this Mac take turns at one booted iOS simulator.
package fmsim

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/simlease"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

var deviceFlag = axi.Flag{Name: "device", Value: "<name|udid>", Def: "iPhone 18 Pro", Help: "simulator"}

// statusLimit cuts the command lines status shows, which can be very long.
const statusLimit = 500

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-sim",
	Description: "Take turns at the one iOS simulator this Mac keeps booted, across runs.",
	Live:        live,
	Commands: []*axi.Command{
		{Name: "run", Args: "<command> [args...]", Min: 1, Max: -1, Passthrough: true,
			Summary: "wait in line for the one lease, shut down any other booted iOS simulator, run the command,\nthen shut the simulator down if it was not booted before. The line serves an urgent run first,\nthen the run that has waited longest.",
			Flags: []axi.Flag{deviceFlag,
				{Name: "urgent", Def: false, Help: "take the lease before every run that is not urgent"}},
			Examples: []string{"{} run -- xcodebuild test -scheme App", "{} run --device \"iPad Pro 13-inch\" --urgent -- make ui-test"}},
		{Name: "temp", Args: "<command> [args...]", Min: 1, Max: -1, Passthrough: true,
			Summary: "take the lease as run does, make an iPad on an installed iOS runtime, run the command,\nthen delete the iPad, whether the command succeeds, fails or is stopped. The command finds\nits udid in FM_SIM_UDID and in place of {udid} in its words. The iPad is not booted for it.\nIf this run is killed outright, the next run or sweep deletes it.",
			Flags: []axi.Flag{
				{Name: "type", Value: "<name|id>", Def: "", Help: "iPad model, as simctl names it (default: the newest)"},
				{Name: "urgent", Def: false, Help: "take the lease before every run that is not urgent"}},
			Examples: []string{"{} temp -- xcodebuild test -scheme App -destination id={udid}",
				"{} temp --type \"iPad (A16)\" -- make ui-test"}},
		{Name: "sweep", Summary: "delete the temporary iPads whose temp run died before deleting them; no other simulator\nis ever deleted", Examples: []string{"{} sweep"}},
		{Name: "shutdown", Summary: "shut the device down only if no run holds the lease and no xcodebuild is using it",
			Flags: []axi.Flag{deviceFlag}, Examples: []string{"{} shutdown"}},
		{Name: "status", Summary: "show who holds the lease and uses the device; changes nothing",
			Flags:    []axi.Flag{deviceFlag, {Name: "full", Def: false, Help: "show long command lines whole"}},
			Examples: []string{"{} status", "{} status --full"}},
	},
	Notes: `The lease covers every device: run anything on any simulator through {} run
or {} temp.
The device defaults to "iPhone 18 Pro". Put infinitary-load-axi run outside:
  infinitary-load-axi run ... -- {} run -- <command>
so the lease is taken only once the heavy run has started. Outside such a run,
{} run refuses infinitary-load-axi run in its command, so two runs never wait
on each other.
`,
}

func lease(urgent bool, log io.Writer) (simlease.Lease, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return simlease.Lease{}, err
	}
	self, err := os.Executable()
	if err == nil {
		// The stand-in links to the program itself, never to a link of it.
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return simlease.Lease{}, err
	}
	return simlease.Lease{
		Admitted: os.Getenv(simlease.HoldEnv) != "",
		Self:     self,
		Sys:      simlease.Mac{},
		Dir:      filepath.Join(home, "Library", "Caches", "fm-sim"),
		Held:     os.Getenv(simlease.HeldEnv),
		Urgent:   urgent,
		Log:      log,
		Poll:     5 * time.Second,
	}, nil
}

func live(d *toon.Doc) {
	l, err := lease(false, io.Discard)
	held, waiting := "", 0
	if err == nil {
		held, waiting, err = l.Peek()
	}
	d.Object("sim", func() {
		if err != nil {
			d.Field("lease", "unreadable: "+err.Error())
			return
		}
		if held == "" {
			held = "none"
		}
		held, _ = axi.Truncate(held, 200)
		d.Field("lease", held)
		d.Field("waiting", waiting)
	})
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	call, code, done := Spec.Parse(args, os.Stdout)
	if done {
		os.Exit(code)
	}
	if err := run(context.Background(), call, os.Stdout); err != nil {
		fail(err)
	}
}

func run(ctx context.Context, call *axi.Call, out io.Writer) error {
	var said strings.Builder
	var log io.Writer = os.Stderr
	if call.Command.Name == "shutdown" {
		log = &said
	}
	name := call.Command.Name
	l, err := lease((name == "run" || name == "temp") && call.Bool("urgent"), log)
	if err != nil {
		return err
	}
	var device string
	if name != "temp" && name != "sweep" {
		device = call.String("device")
	}
	var d toon.Doc
	switch name {
	case "run":
		return l.Run(ctx, device, call.Args)
	case "temp":
		return l.Temp(ctx, call.String("type"), call.Args, func() error { return registerSweep(ctx) })
	case "sweep":
		swept, err := l.Sweep(ctx)
		if err != nil {
			return err
		}
		d.Field("count", len(swept))
		if len(swept) > 0 {
			d.List("deleted", swept...)
		} else {
			d.Field("result", "no temporary simulator was left behind (no-op)")
		}
	case "shutdown":
		if err := l.Shutdown(ctx, device); err != nil {
			return err
		}
		result := strings.TrimSpace(strings.TrimPrefix(said.String(), "fm-sim: "))
		if result == "" {
			result = device + " is already shut down (no-op)"
		}
		d.Field("result", result)
	case "status":
		st, err := l.Status(ctx, device)
		if err != nil {
			return err
		}
		cut := false
		text := func(s string) string {
			if s == "" {
				return "none"
			}
			if call.Bool("full") {
				return s
			}
			short, was := axi.Truncate(s, statusLimit)
			cut = cut || was
			return short
		}
		d.Field("device", st.Device.Name)
		d.Field("udid", st.Device.UDID)
		d.Field("state", st.Device.State)
		d.Field("lease", text(st.Lease))
		d.Field("xcodebuild", text(st.Xcodebuild))
		if cut {
			d.List("help", "Run `"+Spec.Name()+" status --full` to see the whole command lines")
		}
	}
	fmt.Fprint(out, d.String())
	return nil
}

const stopsTool = "infinitary-stops-axi"

// registerSweep has a task's close delete what a killed temp run left, where the
// app that runs tasks is there to ask. Without it, the next run still does.
func registerSweep(ctx context.Context) error {
	if _, err := exec.LookPath(stopsTool); err != nil {
		return nil
	}
	exe, words, err := invocation.Command()
	if err != nil {
		return fmt.Errorf("task-close stop not registered: %w", err)
	}
	command := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	for _, word := range words {
		command += " " + word
	}
	command += " sweep"
	out, err := exec.CommandContext(ctx, stopsTool, "add", "--label", "delete leftover temporary simulators", command).CombinedOutput()
	if err != nil {
		return fmt.Errorf("task-close stop not registered (%v %s); if this run is killed, run: %s", err, strings.TrimSpace(string(out)), command)
	}
	return nil
}

// StandIn runs this program under the line program's name, which fm-sim run
// puts on its command's PATH.
func StandIn(args []string) {
	self, err := os.Executable()
	if err == nil {
		err = simlease.StandIn(self, args)
	}
	if err != nil {
		fail(err)
	}
}

// fail exits with the run command's own status, so a failed test still reads as one.
func fail(err error) {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if s, ok := exit.Sys().(syscall.WaitStatus); ok && s.Signaled() {
			os.Exit(128 + int(s.Signal()))
		}
		os.Exit(exit.ExitCode())
	}
	os.Exit(axi.Fail(os.Stdout, err))
}
