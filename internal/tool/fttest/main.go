// Package fttest is ft-axi test, which runs a test command in this Mac's
// heavy-run line and moves it to Colab when the line has not started it.
package fttest

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/colabgpu"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/simlease"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmcolabgpu"
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Description: "Run a test command in the heavy-run line, moving it to Colab when the line has not started it after a wait.",
	Commands: []*axi.Command{
		{Name: "run", Args: "<command>...", Summary: "queue the command in the heavy-run line; after --switch-after unstarted, run it on Colab instead", Passthrough: true, Min: 1, Max: -1,
			Flags: []axi.Flag{
				{Name: "owner", Value: "ID", Def: "", Help: "your task key, for a Colab runtime (required, or set FM_COLAB_OWNER)"},
				{Name: "processors", Value: "N", Def: "", Help: "cores to declare to the line (required)"},
				{Name: "memory-mib", Value: "N", Def: 0, Help: "memory to declare to the line (required)"},
				{Name: "switch-after", Value: "D", Def: colabgpu.LineWait, Help: "how long to wait in line before asking Colab"},
				{Name: "timeout", Value: "D", Def: 2 * time.Hour, Help: "on Colab, give up and stop the runtime after this long"},
				{Name: "stop", Def: false, Help: "stop the Colab runtime as soon as the run ends"},
			},
			Examples: []string{"{} run --owner KEY --processors 2 --memory-mib 1100 -- go test ./...", "{} run --owner KEY --processors 2 --memory-mib 1100 -- 'cd tools && go test ./...'"}},
		{Name: "admitted", Hidden: true, Summary: "what the heavy-run line starts", Passthrough: true, Min: 1, Max: -1,
			Flags: []axi.Flag{{Name: "claim", Value: "FILE", Def: "", Help: "created by whichever of the line and Colab runs the command"}}},
	},
	Notes: `Declare the run's needs here; never put this command inside infinitary-load-axi run.
The command runs once: in the line, or on Colab. It keeps its place in line until Colab has a
runtime, and stays there when Colab cannot take it: an unlisted repository, no settings, the
month's unit cap or account 2's floor. Once sent to Colab it is never run here on its own.
Only use it for a command that Linux can run without git history or .env files, because Colab
gets neither. See docs/colab-gpu.md.
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	// A caller that closes our output must not kill us before the runtime stops.
	signal.Ignore(syscall.SIGPIPE)
	if code := command(ctx, args, os.Stdout); code != 0 {
		os.Exit(code)
	}
}

func command(ctx context.Context, args []string, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var err error
	if call.Command.Name == "admitted" {
		err = colabgpu.Admitted(call.String("claim"), call.Args)
	} else {
		err = run(ctx, call, out)
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func run(ctx context.Context, call *axi.Call, out io.Writer) error {
	owner := call.String("owner")
	if owner == "" {
		owner = os.Getenv("FM_COLAB_OWNER")
	}
	if _, err := colabgpu.OwnerSlug(owner); err != nil {
		return axi.Usagef("%v", err)
	}
	processors, err := strconv.ParseFloat(call.String("processors"), 64)
	memory := call.Int("memory-mib")
	if err != nil || processors <= 0 || memory <= 0 {
		return axi.Usagef("test run needs --processors and --memory-mib, both above zero").With("Run `" + Spec.Name() + " run --help`")
	}
	if os.Getenv("INFINITARY_LOAD_HOLD") != "" {
		return axi.Usagef("test run takes its own turn in the heavy-run line").With("run it without `infinitary-load-axi run`")
	}
	line, err := exec.LookPath(simlease.LineProgram)
	if err != nil {
		return fmt.Errorf("no %s on PATH, so there is no heavy-run line to queue in", simlease.LineProgram)
	}
	self, selfArgs, err := invocation.Command()
	if err != nil {
		return err
	}
	tool, err := colabTool()
	if err != nil {
		return err
	}
	tool.Owner, tool.Stdout = owner, out
	admitted := slices.Concat([]string{self}, selfArgs, []string{"admitted"})
	job := colabgpu.TestJob{Command: call.Args, Timeout: call.Duration("timeout"), Stop: call.Bool("stop")}
	return tool.TestQueued(ctx, job, colabgpu.LineRun{Program: line, Processors: call.String("processors"), MemoryMiB: strconv.Itoa(memory),
		After: call.Duration("switch-after"), Admitted: admitted},
		func() (*settings.ColabTest, colabgpu.Checkout, error) {
			cfg, err := settings.LoadColabTest()
			if err != nil {
				return nil, colabgpu.Checkout{}, err
			}
			dir, err := os.Getwd()
			if err != nil {
				return nil, colabgpu.Checkout{}, err
			}
			checkout, err := colabgpu.FindCheckout(ctx, dir)
			return cfg, checkout, err
		})
}

// colabTool is the Colab tool as this area uses it: the idle timer it detaches
// for a runtime is the colab area's reap, since this area has none.
func colabTool() (*colabgpu.Tool, error) {
	tool, err := fmcolabgpu.NewTool(colabgpu.TestIdle)
	if err != nil {
		return nil, err
	}
	tool.SelfArgs = []string{"colab"}
	return tool, nil
}
