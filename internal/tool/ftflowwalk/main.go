// Package ftflowwalk is `ft-axi flow walk`, which makes a Google Flow video of a
// walk from a preview of it (internal/flowwalk).
package ftflowwalk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
	"github.com/kayis-rahman/ft-axi/internal/flowwalk"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmbraveprofile"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

var owner = axi.Flag{Name: "owner", Value: "<key>", Def: "", Help: "your task key, which the browser tab is listed under (required)"}

// Spec is the tool's command table. It has no old name.
var Spec = axi.Tool{
	Description: "Make a Google Flow video of a walk from a preview video: restyled stills, clips between them and room names.",
	Commands: []*axi.Command{
		{Name: "plan", Args: "<job.json>", Min: 1, Max: 1,
			Summary: "say what the walk needs and what is made; it opens no browser and costs nothing"},
		{Name: "stills", Args: "<job.json>", Min: 1, Max: 1,
			Summary: "restyle the missing stills in Flow; no credits, within Flow's daily image limit",
			Flags:   []axi.Flag{owner}},
		{Name: "clips", Args: "<job.json>", Min: 1, Max: 1,
			Summary:  "generate the missing clips in Flow; this spends credits, so ask the account's owner first",
			Flags:    []axi.Flag{owner, {Name: "max-credits", Value: "<credits>", Def: 0, Help: "the most this run may approve (required)"}},
			Examples: []string{"{} clips walk.json --owner KEY-1 --max-credits 400"}},
		{Name: "join", Args: "<job.json>", Min: 1, Max: 1,
			Summary: "join the clips to the preview's length, silent, with the room names; costs nothing"},
	},
	Notes: `The job file is described in docs/flow-walk.md. What is made is kept beside it in
<name>.work, so each command goes on from where it stopped.
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, args, os.Stdout, os.Stderr))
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
	verb := call.Command.Name
	if verb == "stills" || verb == "clips" {
		if call.String("owner") == "" {
			return axi.Usagef("--owner is required for `%s %s`", Spec.Name(), verb).With("pass your task key: --owner <key>")
		}
		if verb == "clips" && call.Int("max-credits") < 1 {
			return axi.Usagef("--max-credits is required: the most this run may spend")
		}
	}
	job, err := flowwalk.Load(call.Args[0])
	if err != nil {
		return err
	}
	switch verb {
	case "plan":
		return plan(job, out)
	case "join":
		release, err := job.Lock()
		if err != nil {
			return err
		}
		defer release()
		if err := job.Join(); err != nil {
			return err
		}
		var d toon.Doc
		d.Field("walk", job.Out)
		_, err = io.WriteString(out, d.String())
		return err
	}
	return onFlow(ctx, job, call, out, warn)
}

func plan(job *flowwalk.Job, out io.Writer) error {
	marks, err := job.Marks()
	if err != nil {
		return err
	}
	stills, clips, unpaid := 0, 0, 0
	var rows [][]any
	for i, t := range marks {
		if flowwalk.Exists(job.Styled(i)) {
			stills++
		}
		rows = append(rows, []any{i, fmt.Sprintf("%.2f", t)})
		if i == len(marks)-1 {
			break
		}
		if flowwalk.Exists(job.Clip(i)) {
			clips++
		} else if !flowwalk.Exists(job.Sent(i)) {
			unpaid++
		}
	}
	var d toon.Doc
	d.Field("stills", fmt.Sprintf("%d of %d made", stills, len(marks)))
	if len(job.Stills) != len(marks) {
		d.Field("job_stills", fmt.Sprintf("the job file lists %d, and needs %d", len(job.Stills), len(marks)))
	}
	d.Field("clips", fmt.Sprintf("%d of %d made", clips, len(marks)-1))
	d.Field("credits_to_approve", unpaid*job.Flow.ClipCredits)
	d.Table("marks", "none", []string{"still", "seconds"}, rows)
	_, err = io.WriteString(out, d.String())
	return err
}

// onFlow runs stills or clips on a tab of its own, closed afterwards.
func onFlow(ctx context.Context, job *flowwalk.Job, call *axi.Call, out, warn io.Writer) (err error) {
	release, err := job.Lock()
	if err != nil {
		return err
	}
	defer release()
	b, err := settings.LoadBrowser()
	if err != nil {
		return err
	}
	braveprofile.Use(b)
	brave, err := braveprofile.Start(ctx, job.Flow.Profile, false)
	if err != nil {
		return err
	}
	if brave.Warning != "" {
		fmt.Fprintln(warn, "warning:", brave.Warning)
	}
	owner := call.String("owner")
	keeper := &braveprofile.Keeper{
		Register: fmbraveprofile.RegisterStop,
		Warn:     func(s string) { fmt.Fprintln(warn, "warning:", s) },
	}
	tab, err := keeper.Open(ctx, braveprofile.NewTab{Profile: job.Flow.Profile, Owner: owner}, job.Flow.Project)
	if err != nil {
		return err
	}
	defer func() {
		// An interrupted run still closes its tab.
		if closeErr := keeper.Close(context.WithoutCancel(ctx), owner, tab); closeErr != nil {
			fmt.Fprintln(warn, "warning:", closeErr)
		}
	}()
	browser, err := flowwalk.AgentBrowser(ctx, owner+"-walk", brave.URL, tab)
	if err != nil {
		return err
	}
	runner := &flowwalk.Runner{Job: job, Browser: browser, Note: func(s string) { fmt.Fprintln(warn, s) }}

	var outcomes []flowwalk.Outcome
	spent := 0
	if call.Command.Name == "stills" {
		outcomes, err = runner.Stills(ctx)
	} else {
		outcomes, spent, err = runner.Clips(ctx, call.Int("max-credits"))
	}
	return report(out, call.Command.Name, outcomes, spent, err)
}

// report prints what was made before any failure, so that credits spent are
// never left out.
func report(out io.Writer, what string, outcomes []flowwalk.Outcome, spent int, err error) error {
	var rows [][]any
	unmade := 0
	for _, o := range outcomes {
		rows = append(rows, []any{o.Index, o.Result, o.Detail})
		if o.Result != "made" && o.Result != "kept" {
			unmade++
		}
	}
	var d toon.Doc
	if what == "clips" {
		d.Field("credits_approved", spent)
		d.List("help", "Run `ft-axi flow record <account>` with the balance Flow shows now")
	}
	d.Table(what, "none", []string{"index", "result", "detail"}, rows)
	if _, werr := io.WriteString(out, d.String()); werr != nil {
		return errors.Join(err, werr)
	}
	if err == nil && unmade > 0 {
		err = fmt.Errorf("%d %s are not made", unmade, what)
	}
	return err
}
