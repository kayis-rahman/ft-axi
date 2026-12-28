package ftci

// Intent, from the approved plan's part for this tool: with no arguments `ci`
// shows the queued checks and the free quota left with totals; `why` shows
// where a pull request check ran and why; `logs` shows only the failing lines
// from GitHub or CircleCI, shortened; empty states are plain, errors are
// structured and every answer names a next step.
//
// The log, CircleCI and usage export files in testdata, and the shapes of the
// answers below, are readings of real runs with names, paths and ids replaced.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/ci"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// outside stands in for gh, circleci and the export's download. A command it
// has no answer for fails the test, so a read nobody expected shows.
type outside struct {
	t       *testing.T
	answers map[string]string
	fails   map[string]string
	ran     []string
	now     time.Time
}

func newOutside(t *testing.T) *outside {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := settingstest.Example()
	s.CI = &settings.CI{GitHubOwner: "example", Repos: []string{"game", "site"}, GitHubMinutes: 2000,
		CircleCI: &settings.CircleCI{OrgID: "org", Credits: 30000, ResetDay: 5}}
	settingstest.Write(t, home, s)
	return &outside{t: t, answers: map[string]string{}, fails: map[string]string{}, now: time.Date(2026, 12, 28, 18, 0, 0, 0, time.UTC)}
}

func (o *outside) client() *ci.Client {
	state := os.Getenv("HOME") + "/state"
	return &ci.Client{
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			line := name + " " + strings.Join(args, " ")
			o.ran = append(o.ran, line)
			if why, ok := o.fails[line]; ok {
				return nil, errors.New(why)
			}
			answer, ok := o.answers[line]
			if !ok {
				o.t.Errorf("unexpected command: %s", line)
				return nil, errors.New("unexpected command")
			}
			return []byte(answer), nil
		},
		Download: func(context.Context, string) ([]byte, error) {
			var b bytes.Buffer
			w := gzip.NewWriter(&b)
			w.Write([]byte(file(o.t, "export.csv")))
			w.Close()
			return b.Bytes(), nil
		},
		Now:   func() time.Time { return o.now },
		Pause: func(context.Context) error { return nil },
		State: state,
	}
}

func (o *outside) run(args ...string) (string, int) {
	var out bytes.Buffer
	code := command(context.Background(), o.client(), args, &out)
	return out.String(), code
}

func file(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// utc makes the days and times in an answer the same on every computer.
func utc(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
}

func want(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("no %q in:\n%s", p, out)
		}
	}
}

func unwanted(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(out, p) {
			t.Errorf("%q should not be in:\n%s", p, out)
		}
	}
}

const (
	export     = "circleci api api/v2/organizations/org/usage_export_job -d " + `{"end":"2026-12-28T18:00:00Z","start":"2026-12-05T00:00:00Z"}`
	exportRead = "circleci api api/v2/organizations/org/usage_export_job/job1"
)

// quotas answers the reads for both free plans: 1284 GitHub minutes used by the
// private repository (the public one and the storage are free) and two export
// files of 48 credits each.
func (o *outside) quotas() {
	o.answers["gh api users/example/settings/billing/usage?year=2026&month=12"] = `{"usageItems":[
		{"product":"actions","sku":"Actions Linux","unitType":"Minutes","grossAmount":3.414,"netAmount":0,"repositoryName":"game"},
		{"product":"actions","sku":"Actions macOS 3-core","unitType":"Minutes","grossAmount":4.286,"netAmount":0,"repositoryName":"game"},
		{"product":"actions","sku":"Actions storage","unitType":"GigabyteHours","grossAmount":5,"netAmount":0,"repositoryName":"game"},
		{"product":"actions","sku":"Actions Linux","unitType":"Minutes","grossAmount":1.836,"netAmount":0,"repositoryName":"site"}]}`
	o.answers["gh api users/example/repos?per_page=100&page=1"] = `[{"name":"site"}]`
	o.answers[export] = `{"usage_export_job_id":"job1","state":"created","download_urls":null}`
	o.answers[exportRead] = `{"usage_export_job_id":"job1","state":"completed","download_urls":["https://files.example/1","https://files.example/2"]}`
}

// queue answers for two repositories: one run with a job waiting and one
// running, and a repository with nothing.
func (o *outside) queue() {
	runs := "gh api repos/example/%s/actions/runs?status=%s&per_page=100"
	line := func(repo, state string) string {
		return strings.Replace(strings.Replace(runs, "%s", repo, 1), "%s", state, 1)
	}
	o.answers[line("game", "queued")] = `{"total_count":1,"workflow_runs":[{"id":2,"name":"Tests","head_branch":"topic","pull_requests":[{"number":12}]}]}`
	o.answers[line("game", "in_progress")] = `{"total_count":1,"workflow_runs":[{"id":1,"name":"Builds","head_branch":"main","pull_requests":[]}]}`
	o.answers[line("site", "queued")] = `{"total_count":0,"workflow_runs":[]}`
	o.answers[line("site", "in_progress")] = `{"total_count":0,"workflow_runs":[]}`
	o.answers["gh api repos/example/game/actions/runs/2/jobs?per_page=100"] = `{"jobs":[{"id":21,"name":"tests","status":"queued","labels":["ubuntu-latest"],"created_at":"2026-12-28T17:56:00Z"}]}`
	o.answers["gh api repos/example/game/actions/runs/1/jobs?per_page=100"] = `{"jobs":[
		{"id":11,"name":"export","status":"in_progress","labels":["self-hosted","mac-pool"],"created_at":"2026-12-28T15:00:00Z"},
		{"id":12,"name":"archive","status":"queued","labels":["self-hosted","mac-pool","large"],"created_at":"2026-12-28T16:00:00Z"}]}`
}

func TestTheBareViewShowsTheQueueAndTheQuotaLeft(t *testing.T) {
	o := newOutside(t)
	o.queue()
	o.quotas()
	out, code := o.run()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out,
		`queued: "2 jobs in 2 repositories: 1 self-hosted, 1 GitHub-hosted, in 1 of them"`,
		// The longest waiting is first, and the running job is not listed.
		"jobs[2]{repo,check,runner,waiting,ref}:\n  game,archive,self-hosted mac-pool large,2h,main\n  game,tests,ubuntu-latest,4m,PR 12\n",
		"github-actions,716,1284,2000,linux minutes,1 Jan,",
		"circleci,29904,96,30000,credits,5 Jan,",
		" why <pr> --repo example/")
}

// A router reads the same organization with most of CircleCI's ten exports a
// day, so this computer asks for one a day, however often it is looked at.
func TestAUsageExportIsAskedForOnceADay(t *testing.T) {
	o := newOutside(t)
	o.queue()
	o.quotas()
	o.run()
	delete(o.answers, export)
	o.now = o.now.Add(23 * time.Hour)
	out, code := o.run()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out, "circleci,29904,96,30000,credits,5 Jan,23h ago")
}

func TestAReadThatFailedIsNeverShownAsNothing(t *testing.T) {
	o := newOutside(t)
	o.queue()
	o.quotas()
	for _, state := range []string{"queued", "in_progress"} {
		o.answers["gh api repos/example/game/actions/runs?status="+state+"&per_page=100"] = `{"workflow_runs":[]}`
	}
	o.fails["gh api repos/example/site/actions/runs?status=queued&per_page=100"] = "gh: HTTP 502"
	o.fails[export] = "circleci: 429 Too Many Requests"
	out, code := o.run()
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	want(t, out, "queued: 0 jobs in what could be read", "circleci,unknown,unknown,30000,credits,5 Jan,never",
		"unread[2]{what,why}:\n  site,\"gh: HTTP 502\"\n  circleci quota,")
	// The refused ask counts: looking again must not spend another.
	before := len(o.ran)
	out, _ = o.run()
	for _, line := range o.ran[before:] {
		if strings.Contains(line, "usage_export_job") {
			t.Errorf("asked again: %s", line)
		}
	}
	want(t, out, "circleci,unknown,unknown,30000", "no reading this period")
}

// Intent: when GitHub refuses the billing read, say the likely cause and the
// command that fixes it. The 404 is the answer a live run recorded; another
// failure must not blame the sign-in.
func TestARefusedBillingReadSaysHowToFixIt(t *testing.T) {
	const (
		billing = "gh api users/example/settings/billing/usage?year=2026&month=12"
		fix     = "gh auth refresh -h github.com -s user"
	)
	o := newOutside(t)
	o.queue()
	o.quotas()
	o.fails[billing] = "gh: Not Found (HTTP 404)"
	out, code := o.run()
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	want(t, out, "github-actions,unknown,unknown,2000", "likely lacks the user scope", fix)

	o.fails[billing] = "gh: HTTP 502"
	out, _ = o.run()
	want(t, out, "gh: HTTP 502")
	unwanted(t, out, fix)
}

const workflow = `name: Tests
on:
  pull_request:
jobs:
  tests:
    # Follows the CI tier variable.
    if: vars.CI_TIER != 'circleci' && github.event_name != 'push'
    runs-on: ${{ vars.CI_TIER == 'github-hosted' && 'ubuntu-latest' || fromJSON('["self-hosted","mac-pool"]') }}
    steps:
      - run: tools/run_tests.sh
  archive:
    name: Unsigned archive
    runs-on: [self-hosted, mac-pool]
    steps:
      - run: go test ./...
  hosted:
    if: vars.CI_TIER == 'circleci'
    runs-on: ubuntu-latest
  later:
    runs-on: ${{ vars.LATER || 'ubuntu-latest' }}
`

// pullRequest answers for a pull request whose head has four GitHub jobs of one
// run and, with circle, one CircleCI status for a job it never started.
func (o *outside) pullRequest(circle bool) {
	o.answers["gh api repos/example/game/pulls/12"] = `{"head":{"sha":"2a0a6372beac788acf3a6b9496130a1da50eb3e8"}}`
	check := func(name, id, conclusion string) string {
		return `{"name":"` + name + `","status":"completed","conclusion":"` + conclusion + `","details_url":"https://github.com/example/game/actions/runs/1/job/` + id + `","app":{"slug":"github-actions"}}`
	}
	o.answers["gh api repos/example/game/commits/2a0a6372beac788acf3a6b9496130a1da50eb3e8/check-runs?per_page=100"] =
		`{"total_count":4,"check_runs":[` + check("tests", "31", "success") + "," + check("Unsigned archive", "32", "failure") + "," +
			check("hosted", "33", "skipped") + "," + check("later", "34", "success") + `]}`
	statuses := ""
	if circle {
		statuses = `{"context":"ci/circleci: tests","state":"failure","target_url":"https://app.circleci.com/workflow/aaaa/job/bbbb?utm=1"}`
	}
	o.answers["gh api repos/example/game/commits/2a0a6372beac788acf3a6b9496130a1da50eb3e8/status?per_page=100"] = `{"statuses":[` + statuses + `]}`
}

func (o *outside) explained() {
	o.answers["gh api repos/example/game/actions/runs/1"] = `{"id":1,"path":".github/workflows/tests.yml","head_sha":"2a0a6372beac788acf3a6b9496130a1da50eb3e8"}`
	job := func(id, name, conclusion, labels string) string {
		return `{"id":` + id + `,"name":"` + name + `","status":"completed","conclusion":"` + conclusion + `","labels":[` + labels + `],"runner_name":"job-1","created_at":"2026-12-27T02:58:44Z","steps":[{"name":"Set up job","conclusion":"success"}]}`
	}
	o.answers["gh api repos/example/game/actions/runs/1/jobs?per_page=100"] = `{"jobs":[` +
		job("31", "tests", "success", `"self-hosted","mac-pool"`) + "," +
		job("32", "Unsigned archive", "failure", `"self-hosted","mac-pool"`) + "," +
		job("33", "hosted", "skipped", "") + "," +
		job("34", "later", "success", `"ubuntu-latest"`) + `]}`
	o.answers["gh api repos/example/game/contents/.github/workflows/tests.yml?ref=2a0a6372beac788acf3a6b9496130a1da50eb3e8"] =
		`{"content":"` + base64.StdEncoding.EncodeToString([]byte(workflow)) + `"}`
	o.answers["gh api repos/example/game/actions/variables/CI_TIER"] = `{"name":"CI_TIER","value":"mac_runner","updated_at":"2026-12-12T21:46:43Z"}`
	// Changed after the job above was queued, so it is not what chose its runner.
	o.answers["gh api repos/example/game/actions/variables/LATER"] = `{"name":"LATER","value":"macos-latest","updated_at":"2026-12-28T09:00:00Z"}`
}

func (o *outside) circleJob() {
	const url = "https://app.circleci.com/workflow/aaaa/job/bbbb"
	o.answers["circleci job get "+url+" --json"] = file(o.t, "circle-blocked.json")
	o.answers["circleci api api/v2/pipeline/00000000-0000-0000-0000-00000000000a"] = `{"trigger":{"type":"api"}}`
}

func TestWhySaysWhereEachCheckRanAndWhatDecidedIt(t *testing.T) {
	utc(t)
	o := newOutside(t)
	o.pullRequest(true)
	o.explained()
	o.circleJob()
	out, code := o.run("why", "12", "--repo", "example/game")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out,
		"head: 2a0a6372be\n",
		`count: "5 checks, 2 failed"`,
		"  tests,success,self-hosted (mac-pool),runs-on reads CI_TIER=mac_runner since 12 Dec\n",
		"  Unsigned archive,failure,self-hosted (mac-pool),runs-on is fixed in .github/workflows/tests.yml\n",
		`  hosted,skipped,not run,"skipped: its if is vars.CI_TIER == 'circleci'; CI_TIER=mac_runner since 12 Dec"`,
		"  later,success,GitHub-hosted (ubuntu-latest),\"runs-on reads LATER is macos-latest now, changed 28 Dec after this job was queued\"\n",
		`  "ci/circleci: tests",failure,CircleCI,"its pipeline was started through the API, as a router does; This job has been blocked because no credits`,
		" logs 12 --repo example/game` for the failing lines")
}

func TestWhyOfOneCheckShowsItsWholeRule(t *testing.T) {
	utc(t)
	o := newOutside(t)
	o.pullRequest(false)
	o.explained()
	out, code := o.run("why", "12", "tests", "--repo", "example/game")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out,
		"  if: vars.CI_TIER != 'circleci' && github.event_name != 'push'\n",
		`runs_on: "${{ vars.CI_TIER == 'github-hosted' && 'ubuntu-latest' || fromJSON('[\"self-hosted\",\"mac-pool\"]') }}"`,
		"variables[1]{name,value_now,changed}:\n  CI_TIER,mac_runner,\"12 Dec 21:46\"\n")
}

// Without --repo the folder's origin names the repository.
func TestLogsShowsOnlyTheFailingLines(t *testing.T) {
	o := newOutside(t)
	o.pullRequest(true)
	o.answers["git remote get-url origin"] = "git@github.com:example/game.git\n"
	o.answers["gh api repos/example/game/actions/jobs/32"] = `{"id":32,"steps":[{"name":"Set up job","conclusion":"success"},{"name":"Test the build tool","conclusion":"failure"}]}`
	o.answers["gh api repos/example/game/actions/jobs/32/logs --allow-escape-sequences"] = file(t, "job.log")
	o.answers["circleci job output list https://app.circleci.com/workflow/aaaa/job/bbbb --json"] = file(t, "circle-output.json")
	out, code := o.run("logs", "12")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out,
		"count: 2 of 5 checks failed\n",
		"  Unsigned archive,Test the build tool,6,6\n",
		`  "ci/circleci: tests",Run test batch,4,4`,
		"  Unsigned archive,\"--- FAIL: TestMacEnvHelper (0.05s)\"\n",
		"mac_env_test.go:174: unexpected error output",
		"  Unsigned archive,FAIL (x2)\n",
		"  Unsigned archive,Process completed with exit code 1.\n",
		"main_test.go:231: /home/circleci/project/scenes/creature/Creature.gd:173 [script_too_big] 173 lines > 170")
	// No script echo, environment, timestamp, clean-up or passing output.
	unwanted(t, out, "go -C tools/platform-build", "JOBS: 4", "03:17:12.84", "Post job cleanup", "Node.js", "reimport", "Ran 5 tests")
}

func TestLogsKeepsTheStartAndTheEndOfALongFailure(t *testing.T) {
	o := newOutside(t)
	o.pullRequest(false)
	o.answers["gh api repos/example/game/actions/jobs/32"] = `{"id":32,"steps":[]}`
	// An older gh has no such flag.
	o.fails["gh api repos/example/game/actions/jobs/32/logs --allow-escape-sequences"] = "gh: unknown flag: --allow-escape-sequences"
	o.answers["gh api repos/example/game/actions/jobs/32/logs"] = file(t, "job.log")
	out, code := o.run("logs", "12", "archive", "--repo", "example/game", "--lines", "3")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out, `Unsigned archive,"",3,6`, "lines[4]{check,line}:\n  Unsigned archive,\"--- FAIL: TestMacEnvHelper (0.05s)\"\n  Unsigned archive,... 3 lines left out ...\n",
		"  Unsigned archive,Process completed with exit code 1.\n", "--lines 0` for every failing line")
}

// A step can fail without printing why. Both logs here are the real readings
// with the lines that gave the reason cut out.
func TestLogsShowsTheEndOfAStepThatGaveNoReason(t *testing.T) {
	o := newOutside(t)
	o.pullRequest(true)
	o.answers["gh api repos/example/game/actions/jobs/32"] = `{"id":32,"steps":[]}`
	var quiet []string
	for _, line := range strings.Split(file(t, "job.log"), "\n") {
		if !strings.Contains(line, "FAIL") && !strings.Contains(line, "mac_env_test.go") {
			quiet = append(quiet, line)
		}
	}
	o.answers["gh api repos/example/game/actions/jobs/32/logs --allow-escape-sequences"] = strings.Join(quiet, "\n")
	circle := file(t, "circle-output.json")
	reason, end := strings.Index(circle, "--- FAIL"), strings.Index(circle, "Exited with code")
	o.answers["circleci job output list https://app.circleci.com/workflow/aaaa/job/bbbb --json"] = circle[:reason] + circle[end:]
	out, code := o.run("logs", "12", "--repo", "example/game", "--lines", "0")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	// Two lines of GitHub's failed step, then the last 15 of CircleCI's, of which
	// one is a repeat.
	want(t, out,
		"lines[16]{check,line}:\n  Unsigned archive,\"platform-build: the cached slim ios template does not match",
		"  Unsigned archive,Process completed with exit code 1.\n  \"ci/circleci: tests\",Ran 5 tests in 26.855s\n",
		"  \"ci/circleci: tests\",OK (x2)\n",
		"  \"ci/circleci: tests\",Exited with code exit status 1\n")
	// The step's script and environment are echoed before it runs.
	unwanted(t, out, "go -C tools/platform-build", "JOBS: 4")
}

func TestLogsSaysWhyAJobThatNeverStartedFailed(t *testing.T) {
	o := newOutside(t)
	o.pullRequest(true)
	o.circleJob()
	o.answers["circleci job output list https://app.circleci.com/workflow/aaaa/job/bbbb --json"] = file(t, "circle-blocked-output.json")
	out, code := o.run("logs", "12", "circleci", "--repo", "example/game")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out, "lines[1]{check,line}:\n  \"ci/circleci: tests\",This job has been blocked because no credits are available")
}

func TestNothingToShowIsSaid(t *testing.T) {
	o := newOutside(t)
	o.queue()
	o.quotas()
	for line := range o.answers {
		if strings.Contains(line, "game/actions/runs?") {
			o.answers[line] = `{"workflow_runs":[]}`
		}
	}
	out, code := o.run()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out, "queued: 0 jobs in 2 repositories\n")

	o = newOutside(t)
	o.pullRequest(false)
	out, code = o.run("logs", "12", "tests", "--repo", "example/game")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want(t, out, "count: 0 of 1 check failed\n", " why 12 --repo example/game")
}

func TestWrongAskingIsRefusedWithWhatToDo(t *testing.T) {
	o := newOutside(t)
	o.pullRequest(false)
	o.fails["git remote get-url origin"] = "git: not a git repository"
	for _, c := range []struct {
		args []string
		code int
		want []string
	}{
		{[]string{"why", "main"}, 2, []string{`error: "\"main\" is not a pull request number"`}},
		{[]string{"why", "12"}, 2, []string{"error: no GitHub origin in this folder", "add --repo OWNER/NAME"}},
		{[]string{"logs", "12", "--repo", "../x"}, 2, []string{"is not OWNER/NAME"}},
		{[]string{"why", "12", "nope", "--repo", "example/game"}, 2, []string{`has no check matching \"nope\"`, "its checks: tests, Unsigned archive, hosted, later"}},
	} {
		out, code := o.run(c.args...)
		if code != c.code {
			t.Errorf("%v exited %d: %s", c.args, code, out)
		}
		want(t, out, c.want...)
	}
	settingstest.Write(t, os.Getenv("HOME"), settings.Settings{})
	out, code := o.run()
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	want(t, out, `no \"ci\" section`, "which needs no settings")
}
