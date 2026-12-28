// The intent under test, as asked of fm-outside: read a list of outside waits,
// check store review status with asc and scheduled workflow runs with gh-axi,
// print only what changed since the last run, and read only.
//
// testdata holds readings captured from asc 7.19.2, with account identifiers
// replaced, and from gh-axi 0.1.53 and, in the wrapped files, 0.1.35, both
// reading the public cli/cli repository.
package fmoutside

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
)

// TestMain also answers as asc and gh-axi: the test links both names to this
// binary, which prints the answer file of that name and logs its arguments.
func TestMain(m *testing.M) {
	name := filepath.Base(os.Args[0])
	if name != "asc" && name != "gh-axi" {
		os.Exit(m.Run())
	}
	dir := os.Getenv("FM_OUTSIDE_STAND_IN")
	log, err := os.OpenFile(filepath.Join(dir, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(log, name, strings.Join(os.Args[1:], " "))
	log.Close()
	if name == "asc" {
		signIn, err := os.OpenFile(filepath.Join(dir, "sign-in"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			panic(err)
		}
		fmt.Fprintln(signIn, "ASC_WEB_NO_AUTO_LOGIN="+os.Getenv("ASC_WEB_NO_AUTO_LOGIN"))
		signIn.Close()
	}
	// The words before the first flag, and the word after --app, name a file
	// that answers for that command, or for that command and app.
	answer := func(stream string) ([]byte, error) {
		var words []string
		for _, a := range os.Args[1:] {
			if strings.HasPrefix(a, "-") {
				break
			}
			words = append(words, a)
		}
		command := name + "_" + strings.Join(words, "_")
		if i := slices.Index(os.Args, "--app"); i > 0 {
			if own, err := os.ReadFile(filepath.Join(dir, command+"_"+os.Args[i+1]+"."+stream)); err == nil {
				return own, nil
			}
		}
		if own, err := os.ReadFile(filepath.Join(dir, command+"."+stream)); err == nil {
			return own, nil
		}
		if len(os.Args) > 4 {
			if own, err := os.ReadFile(filepath.Join(dir, name+"-"+os.Args[4]+"."+stream)); err == nil {
				return own, nil
			}
		}
		return os.ReadFile(filepath.Join(dir, name+"."+stream))
	}
	// gh-axi fails with its error on stdout.
	if name == "gh-axi" {
		if msg, err := os.ReadFile(filepath.Join(dir, "gh-axi.fail")); err == nil {
			os.Stdout.Write(msg)
			os.Exit(1)
		}
		if strings.Contains(os.Args[2], "/actions/workflows?") {
			list, err := os.ReadFile(filepath.Join(dir, "gh-axi-workflows.stdout"))
			if err != nil {
				panic(err)
			}
			os.Stdout.Write(list)
			os.Exit(0)
		}
	}
	if msg, err := answer("stderr"); err == nil {
		os.Stderr.Write(msg)
		os.Exit(1)
	}
	out, err := answer("stdout")
	if err != nil {
		panic(err)
	}
	os.Stdout.Write(out)
	os.Exit(0)
}

const list = `{"waits":[
 {"name":"App review","kind":"asc-review","app":"1000000001","version":"1.0"},
 {"name":"Deploy","kind":"gh-schedule","repo":"owner/app","workflow":"deploy.yml"}
]}`

type fixture struct {
	t         *testing.T
	dir, list string
}

func setup(t *testing.T) fixture {
	t.Helper()
	f := fixture{t: t, dir: t.TempDir()}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"asc", "gh-axi"} {
		if err := os.Symlink(self, filepath.Join(f.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	// Only the stand-ins are on PATH, so no real command can be reached.
	t.Setenv("PATH", f.dir)
	t.Setenv("FM_OUTSIDE_STAND_IN", f.dir)
	f.list = filepath.Join(f.dir, "waits.json")
	f.write("waits.json", list)
	f.write("asc.stdout", captured(t, "asc-review-status.json"))
	f.write("gh-axi.stdout", captured(t, "gh-axi-runs.tsv"))
	f.write("gh-axi-workflows.stdout", captured(t, "gh-axi-workflows.tsv"))
	return f
}

func captured(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../outside/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// edit changes one value of a captured reading.
func edit(t *testing.T, reading, old, new string) string {
	t.Helper()
	if !strings.Contains(reading, old) {
		t.Fatalf("captured reading has no %q", old)
	}
	return strings.Replace(reading, old, new, 1)
}

func (f fixture) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) check(wantCode int) string {
	f.t.Helper()
	var out strings.Builder
	if code := command([]string{"check", "--list", f.list}, &out); code != wantCode {
		f.t.Fatalf("exit %d, want %d; printed: %s", code, wantCode, out.String())
	}
	return out.String()
}

// changed is the output of a check that found these rows in two waits.
func changed(rows ...string) string {
	out := fmt.Sprintf("count: %d changes in 2 waits\nchanges[%d]{name,now,was}:\n", len(rows), len(rows))
	for _, r := range rows {
		out += "  " + r + "\n"
	}
	return out
}

func equal(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got:\n%swant:\n%s", got, want)
	}
}

const (
	reviewLine = "version 1.0 REJECTED, submission UNRESOLVED_ISSUES submitted 2026-12-20T21:47:22.917Z"
	newestRun  = "scheduled run 52355870470 success, created 2026-12-28T18:15:03Z"
	runsQuery  = "/runs?event=schedule&per_page=100 --full --jq .workflow_runs[] | [.id, .status, .conclusion, .created_at, .run_attempt] | @tsv\n"
)

func (f fixture) calls() string {
	f.t.Helper()
	calls, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(calls)
}

func TestPrintsEverythingOnceThenNothing(t *testing.T) {
	f := setup(t)
	out := f.check(0)
	equal(t, out, changed(`App review,"`+reviewLine+`",""`, `Deploy,"`+newestRun+`",""`))
	out = f.check(0)
	equal(t, out, "")
}

func TestRunsOnlyTheTwoReadCommands(t *testing.T) {
	f := setup(t)
	f.check(0)
	equal(t, f.calls(), "asc review status --app 1000000001 --output json --version 1.0\n"+
		"gh-axi api repos/owner/app/actions/workflows/deploy.yml"+runsQuery)
}

// gh run list took a workflow's display name, so lists written that way must
// still read. The API takes only an ID or a file name.
func TestReadsAWorkflowByItsName(t *testing.T) {
	f := setup(t)
	f.write("waits.json", edit(t, list, `"deploy.yml"`, `"acceptance tests"`))
	f.check(0)
	equal(t, f.calls(), "asc review status --app 1000000001 --output json --version 1.0\n"+
		"gh-axi api repos/owner/app/actions/workflows?per_page=100 --full --jq .workflows[] | [.id, .state, .name] | @tsv --paginate\n"+
		"gh-axi api repos/owner/app/actions/workflows/354871894"+runsQuery)
}

// The installed gh-axi differs between computers, and 0.1.35 wraps what it
// prints.
func TestReadsWhatAnOlderGHAxiWraps(t *testing.T) {
	f := setup(t)
	f.write("waits.json", edit(t, list, `"deploy.yml"`, `"Triage Scheduled Tasks"`))
	f.write("gh-axi.stdout", captured(t, "gh-axi-wrapped-runs.txt"))
	f.write("gh-axi-workflows.stdout", captured(t, "gh-axi-wrapped-workflows.txt"))
	equal(t, f.check(0), changed(`App review,"`+reviewLine+`",""`, `Deploy,"scheduled run 52376318337 success, created 2026-12-28T20:11:55Z",""`))

	f.write("gh-axi.stdout", captured(t, "gh-axi-wrapped-no-runs.txt"))
	if out := f.check(0); !strings.Contains(out, "no scheduled run") {
		t.Errorf("printed: %s", out)
	}
}

// "Go" is in the captured list, disabled.
func TestSaysANameWithNoActiveWorkflowIsUnread(t *testing.T) {
	f := setup(t)
	f.write("waits.json", edit(t, list, `"deploy.yml"`, `"Go"`))
	out := f.check(1)
	if !strings.Contains(out, `0 active workflows named \"Go\"`) {
		t.Errorf("printed: %s", out)
	}
}

func TestSaysWhyGHAxiFailed(t *testing.T) {
	f := setup(t)
	f.write("gh-axi.fail", captured(t, "gh-axi-not-found.txt"))
	out := f.check(1)
	if !strings.Contains(out, `Deploy,"gh-axi: error: \"gh: Not Found (HTTP 404)\""`) {
		t.Errorf("printed: %s", out)
	}
}

func TestPrintsOnlyTheWaitThatChanged(t *testing.T) {
	f := setup(t)
	f.check(0)
	f.write("asc.stdout", edit(t, captured(t, "asc-review-status.json"), `"state": "REJECTED"`, `"state": "PENDING_DEVELOPER_RELEASE"`))
	out := f.check(0)
	equal(t, out, changed(`App review,"`+strings.Replace(reviewLine, "REJECTED", "PENDING_DEVELOPER_RELEASE", 1)+`","`+reviewLine+`"`))
}

// Intent: asked through ft-axi, a check with nothing new says so instead of
// printing nothing.
func TestSaysThereAreNoChangesWhenRunThroughTheCommand(t *testing.T) {
	f := setup(t)
	f.check(0)
	invocation.Set(false, []string{"outside"})
	t.Cleanup(func() { invocation.Set(false, nil) })
	equal(t, f.check(0), "changes: 0 changes in 2 waits since the last check\n")
}

// A daily check must not lose a failed run that a later success followed.
func TestPrintsAFailedRunBehindTheNewestOne(t *testing.T) {
	f := setup(t)
	all := captured(t, "gh-axi-runs.tsv")
	// The earlier list: the captured one before its two newest runs.
	f.write("gh-axi.stdout", all[strings.Index(all, "52345109551"):])
	f.check(0)

	// The second newest run failed on its second attempt.
	f.write("gh-axi.stdout", edit(t, all, "success\t2026-12-28T17:42:09Z\t1", "failure\t2026-12-28T17:42:09Z\t2"))
	out := f.check(0)
	equal(t, out, changed(`Deploy,"`+newestRun+`","scheduled run 52345109551 success, created 2026-12-28T17:13:55Z"`,
		`Deploy,"scheduled run 52350111379 failure, created 2026-12-28T17:42:09Z, attempt 2",""`))

	out = f.check(0)
	equal(t, out, "")
}

func TestAFailedReadKeepsTheEarlierReading(t *testing.T) {
	f := setup(t)
	f.check(0)
	f.write("asc.stderr", captured(t, "asc-unknown-app.txt"))
	out := f.check(1)
	equal(t, out, "unread[1]{name,why}:\n"+
		`  App review,"asc: Error: review status: fetch app store versions: The specified resource does not exist: There is no resource of type 'apps' with id '1'"`+"\n"+
		"error: 1 of 2 waits not read\n")

	if err := os.Remove(filepath.Join(f.dir, "asc.stderr")); err != nil {
		t.Fatal(err)
	}
	out = f.check(0)
	equal(t, out, "")
}

func TestRefusesAMisspelledFieldBeforeReading(t *testing.T) {
	f := setup(t)
	f.write("waits.json", edit(t, list, `"version"`, `"verison"`))
	out := f.check(1)
	if !strings.Contains(out, `unknown field \"verison\"`) {
		t.Errorf("printed: %s", out)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "calls")); !os.IsNotExist(err) {
		t.Errorf("a command ran: %v", err)
	}
}
