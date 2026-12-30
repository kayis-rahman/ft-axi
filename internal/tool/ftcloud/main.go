// Package ftcloud is `ft-axi cloud`, which sends a task's coding to a Claude
// Code cloud session and fetches the branch that session pushes.
package ftcloud

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/cloud"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

var (
	owner = axi.Flag{Name: "owner", Value: "<task key>", Def: "", Help: "the task whose work this is (default: $FM_CLOUD_OWNER)"}
	repo  = axi.Flag{Name: "repo", Value: "<folder>", Def: ".", Help: "a checkout of the repository"}
)

// Spec is the tool's command table. It has no old name.
var Spec = axi.Tool{
	Description: "Send a task's coding to a Claude Code cloud session, and fetch the branch it pushes.",
	Commands: []*axi.Command{
		{Name: "start", Summary: "start a session from the default branch as it is now; it uses the weekly Claude\nallowance, and the session can push to the repository",
			Flags: []axi.Flag{owner, repo,
				{Name: "task", Value: "<text>", Def: "", Help: "what the session is to do"},
				{Name: "task-file", Value: "<file>", Def: "", Help: "the same, read from a file"},
			},
			Examples: []string{"{} start --owner APP-12 --task-file task.md"}},
		{Name: "fetch", Args: "<id>", Min: 1, Max: 1,
			Summary:  "fetch the session's branch into a checkout, show its report once it is done, and\ncompare it with the default branch as it is now",
			Flags:    []axi.Flag{owner, repo},
			Examples: []string{"{} fetch 1a2b3c4d --owner APP-12"}},
		{Name: "drop", Args: "<id>", Min: 1, Max: 1,
			Summary: "forget a session that will not finish, freeing its slot; it does not stop the session",
			Flags:   []axi.Flag{owner}},
	},
	Notes: `Use it only for the task's own Linux work that needs no secret, device or live data:
Mac, Xcode, simulator and Pi work stays on this computer.
Check the fetched branch against the default branch before its pull request.
To send a session more words: claude -p "<words>" --cloud <session>
The settings file's cloud section names the repositories (docs/cloud.md).
`,
	Live: live,
}

var fields = []string{"id", "owner", "repo", "state", "session"}

func state(s cloud.Session) string {
	if s.Done {
		return "done"
	}
	return "open"
}

func row(s cloud.Session) []any {
	return []any{s.ID, s.Owner, s.Repo, state(s), s.URL}
}

func live(d *toon.Doc) {
	sessions, err := cloud.Sessions()
	if err != nil {
		d.Field("sessions", "unreadable: "+err.Error())
		return
	}
	var rows [][]any
	for _, s := range sessions {
		rows = append(rows, row(s))
	}
	d.Table("sessions", "0 started", fields, rows)
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(command(context.Background(), args, os.Stdout))
}

func command(ctx context.Context, args []string, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var d toon.Doc
	if err := act(ctx, call, &d); err != nil {
		return axi.Fail(out, err)
	}
	if _, err := io.WriteString(out, d.String()); err != nil {
		return 1
	}
	return 0
}

func task(call *axi.Call) (string, error) {
	text, file := call.String("task"), call.String("task-file")
	if (text == "") == (file == "") {
		return "", axi.Usagef("give one of --task and --task-file")
	}
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		text = string(data)
	}
	if strings.TrimSpace(text) == "" {
		return "", axi.Usagef("the task is empty")
	}
	return text, nil
}

func act(ctx context.Context, call *axi.Call, d *toon.Doc) error {
	who := call.String("owner")
	if who == "" {
		who = os.Getenv("FM_CLOUD_OWNER")
	}
	if who == "" {
		return axi.Usagef("--owner is required: only the task that owns the work sends or follows it")
	}
	var text string
	if call.Command.Name == "start" {
		var err error
		if text, err = task(call); err != nil {
			return err
		}
	}
	c, err := cloud.New()
	if err != nil {
		return err
	}
	name := call.Tool.Name()
	switch call.Command.Name {
	case "start":
		s, err := c.Start(ctx, who, call.String("repo"), text)
		if err != nil {
			return err
		}
		d.Table("started", "", fields, [][]any{row(s)})
		d.Field("branch", s.Branch)
		d.Field("from", s.Default+" at "+s.Base)
		d.List("help", "Run `"+name+" fetch "+s.ID+" --owner "+who+"` later; give it 10 minutes or more")
	case "drop":
		s, err := c.Drop(who, call.Args[0])
		if err != nil {
			return err
		}
		d.Field("dropped", s.ID)
		d.Field("still_on_claude_ai", s.URL)
	case "fetch":
		r, err := c.Fetch(ctx, who, call.Args[0], call.String("repo"))
		if err != nil {
			return err
		}
		report(d, name, who, r)
	}
	return nil
}

func report(d *toon.Doc, name, who string, r cloud.Result) {
	s := r.Session
	d.Field("state", r.State)
	d.Field("session", s.URL)
	d.Field(s.Default+"_commits_since_start", r.Moved)
	if r.Head == "" {
		d.Field("running_for", time.Since(s.Started).Round(time.Minute).String())
		d.List("help", "Fetch again later; if nothing arrives, open the session's page, or run `"+name+" drop "+s.ID+" --owner "+who+"`")
		return
	}
	d.Field("branch", "origin/"+s.Branch)
	d.Field("head", r.Head)
	d.Field("commits", r.Commits)
	d.List("conflicts_with_"+s.Default, r.Conflicts...)
	if r.State != "done" {
		d.List("help", "The session has not reported yet; fetch again later")
		return
	}
	d.Field("report", r.Report)
	d.List("help", "Bring origin/"+s.Branch+" up to date with origin/"+s.Default+", test it here and review it before its pull request")
}
