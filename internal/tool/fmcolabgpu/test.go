package fmcolabgpu

import (
	"context"
	"os"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/colabgpu"
	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// repoHere names the caller's repository for the run record, "" when there is none.
func repoHere(ctx context.Context) string {
	c, _ := colabgpu.FindCheckout(ctx, ".")
	return c.Repo
}

func runTest(ctx context.Context, tool *colabgpu.Tool, name string, call *axi.Call) error {
	if name == "test stop" {
		return tool.StopTests(ctx, call.Bool("force"))
	}
	// A run that waits for Colab inside the heavy-run line would hold its turn
	// for work this Mac does not do.
	if (name == "test" || name == "test warm") && os.Getenv("INFINITARY_LOAD_HOLD") != "" {
		if name == "test" {
			tool.RecordRefusal(repoHere(ctx), "inside the heavy-run line")
		}
		return axi.Usagef("colab %s runs outside the heavy-run line", name).With("run it without `infinitary-load-axi run`")
	}
	cfg, err := settings.LoadColabTest()
	if err != nil {
		if name == "test" {
			tool.RecordRefusal(repoHere(ctx), "no usable colab_test settings")
		}
		return err
	}
	// The idle timer started here gets this back through --idle.
	tool.Idle = colabgpu.TestIdle
	switch name {
	case "test status":
		return tool.TestStatus(ctx, cfg)
	case "test warm":
		return tool.Warm(ctx, cfg)
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	checkout, err := colabgpu.FindCheckout(ctx, dir)
	if err != nil {
		tool.RecordRefusal("", "not a git working copy")
		return err
	}
	return tool.Test(ctx, cfg, colabgpu.TestJob{Checkout: checkout, Command: call.Args, Timeout: call.Duration("timeout"), Stop: call.Bool("stop")})
}
