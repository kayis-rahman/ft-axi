package ftci

// Intent, from the approved plan's part for `ci audit`: for each project read its
// workflows and stage table and fail on a job with no size label, a heavy or
// moved check back on push, or tools downloaded per job on the pool; list what
// runs on each stage. It only reads, and a miss is reported.
//
// The workflows in testdata/audit are real ones with names, paths and ids
// replaced and comments removed. The stage tables are what the plan says of
// them.

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// repository answers the reads of one repository's default branch: its
// workflows, and AGENTS.md unless agents is empty.
func (o *outside) repository(repo, agents string, workflows map[string]string) {
	api := "gh api repos/" + repo + "/contents/"
	var listing []map[string]string
	for name, text := range workflows {
		listing = append(listing, map[string]string{"name": name})
		o.content(api+".github/workflows/"+name, text)
	}
	raw, _ := json.Marshal(listing)
	o.answers[api+".github/workflows"] = string(raw)
	if agents == "" {
		o.fails[api+"AGENTS.md"] = notThere
	} else {
		o.content(api+"AGENTS.md", agents)
	}
	o.fails[api+"CLAUDE.md"] = notThere
}

const notThere = "gh: Not Found (HTTP 404)"

func (o *outside) content(command, text string) {
	o.answers[command] = `{"content":"` + base64.StdEncoding.EncodeToString([]byte(text)) + `"}`
}

// real gives the named testdata workflows.
func real(t *testing.T, names ...string) map[string]string {
	out := map[string]string{}
	for _, n := range names {
		out[n] = file(t, "audit/"+n)
	}
	return out
}

func table(rows ...string) string {
	return "# Notes\n\n## CI stages\n\n| Check | Stages | What it checks |\n|---|---|---|\n" + strings.Join(rows, "\n") + "\n\n## Other\n"
}

const audited = "example/game"

func auditGame(t *testing.T, o *outside) (string, int) {
	t.Helper()
	return o.run("audit", "--repo", audited)
}

func TestAuditFailsAPlatformBuildStillOnThePullRequest(t *testing.T) {
	o := newOutside(t)
	o.repository(audited, table(
		"| `tests.yml / tests` | push, main, nightly, manual | game tests |",
		"| guards.yml / assets | push, main | asset rules |",
		"| guards.yml / leaks | push, main | leaks |",
		"| guards.yml / privacy | push, main | privacy facts |",
		"| platform-builds.yml / ios | nightly | iOS archive |",
		"| platform-builds.yml / android | nightly | Android export |",
	), real(t, "tests.yml", "guards.yml", "platform-builds.yml"))

	out, code := auditGame(t, o)
	if code != 1 {
		t.Errorf("exit %d, want 1:\n%s", code, out)
	}
	want(t, out,
		"count: 2 misses",
		`example/game,platform-builds.yml / ios,runs on an earlier stage,"push, batch; the table says nightly"`,
		`example/game,platform-builds.yml / android,runs on an earlier stage,"push, batch; the table says nightly"`,
		"example/game,push,guards.yml / assets (small); guards.yml / leaks (small); guards.yml / privacy (small); platform-builds.yml / ios (large); platform-builds.yml / android (medium); tests.yml / tests (medium)",
		// The push to main books the small slot, the nightly start by hand the medium one.
		"example/game,main,guards.yml / assets (small); guards.yml / leaks (small); guards.yml / privacy (small); tests.yml / tests (small)",
		"example/game,nightly,tests.yml / tests (medium)")
	// The setup-go and setup-dotnet steps run only on the GitHub-hosted tier.
	unwanted(t, out, "tools downloaded", "no size label", "unread")
}

func TestAuditFailsToolsDownloadedOnThePool(t *testing.T) {
	o := newOutside(t)
	o.repository(audited, table(
		"| ci.yml / changes | push, nightly, manual | which jobs run |",
		"| ci.yml / history-guard | push | history |",
		"| ci.yml / verify | push, nightly, manual | app and server |",
		"| ci.yml / e2e | push, nightly, manual | browser flows |",
		"| ci.yml / e2e / Full e2e suite | nightly, manual | every browser flow |",
		"| ci.yml / ci-summary | push, nightly, manual | required check |",
	), real(t, "ci.yml"))

	out, code := auditGame(t, o)
	if code != 1 {
		t.Errorf("exit %d, want 1:\n%s", code, out)
	}
	want(t, out,
		"count: 4 misses",
		"ci.yml / changes,tools downloaded per job,actions/setup-node",
		"ci.yml / history-guard,tools downloaded per job,actions/setup-go",
		`ci.yml / verify,tools downloaded per job,"actions/setup-node, actions/setup-go"`,
		`ci.yml / e2e,tools downloaded per job,"actions/setup-node, actions/setup-go"`)
	// The full suite's if keeps it off the pull request, as its row says.
	unwanted(t, out, "earlier stage", "not in the stage table")
}

func TestAuditFailsAMovedStepBackOnThePush(t *testing.T) {
	o := newOutside(t)
	o.repository(audited, table(
		"| ci.yml / e2e / Smoke test | nightly | sign in |",
	), real(t, "ci.yml"))

	out, _ := auditGame(t, o)
	want(t, out, `ci.yml / e2e / Smoke test,runs on an earlier stage,"push, batch; the table says nightly"`,
		"ci.yml / e2e,not in the stage table")
}

func TestAuditPassesAProjectThatKeepsItsTable(t *testing.T) {
	o := newOutside(t)
	o.repository(audited, table(
		"| packages.yml / test | push, main | all packages |",
	), real(t, "packages.yml"))

	out, code := auditGame(t, o)
	if code != 0 {
		t.Errorf("exit %d, want 0:\n%s", code, out)
	}
	want(t, out, "audited: 1 job in 1 repository", "example/game,batch,packages.yml / test (medium)", "misses: 0 misses")
}

func TestAuditTakesACalledJobsStagesFromItsCaller(t *testing.T) {
	o := newOutside(t)
	workflows := real(t, "testlab-rotation.yml", "ios-testlab.yml")
	// The rotation as a nightly one, so the called jobs get a stage their own
	// file does not have.
	workflows["testlab-rotation.yml"] = strings.Replace(workflows["testlab-rotation.yml"], "on:\n", "on:\n  schedule: [{cron: '0 3 * * *'}]\n", 1)
	o.repository(audited, table(
		"| testlab-rotation.yml / latest | nightly, manual | newest build |",
		"| testlab-rotation.yml / ios | nightly, manual | calls Test Lab |",
		"| ios-testlab.yml / quota | nightly, manual | Test Lab quota |",
		"| ios-testlab.yml / testlab | nightly, manual | real devices |",
	), workflows)

	out, _ := auditGame(t, o)
	want(t, out,
		"example/game,nightly,ios-testlab.yml / quota (small); ios-testlab.yml / testlab (large); testlab-rotation.yml / latest (small); testlab-rotation.yml / ios",
		"ios-testlab.yml / quota,tools downloaded per job,actions/setup-go",
		`ios-testlab.yml / testlab,tools downloaded per job,"actions/setup-go, google-github-actions/setup-gcloud"`)
	unwanted(t, out, "unread")
}

// The shared release workflows take their runner from the caller.
func TestAuditSizesACalledJobByTheRunnerItsCallerNames(t *testing.T) {
	o := newOutside(t)
	shared := `on:
  workflow_call:
    inputs:
      runs-on: {type: string, default: '"ubuntu-latest"'}
jobs:
  play:
    runs-on: ${{ fromJSON(inputs.runs-on) }}
    steps: [{run: make}]
`
	o.repository(audited, table(
		"| release.yml / play | main | calls the shared one |",
		"| shared.yml / play | main | upload |",
	), map[string]string{"shared.yml": shared, "release.yml": `on:
  push: {branches: [main]}
jobs:
  play:
    uses: ./.github/workflows/shared.yml
    with:
      runs-on: '["self-hosted","macOS"]'
`})
	out, _ := auditGame(t, o)
	want(t, out, "count: 1 miss", "shared.yml / play,no size label")

	// Alone, as other repositories call it, it takes the default runner.
	o = newOutside(t)
	o.repository(audited, table("| shared.yml / play | after | upload |"), map[string]string{"shared.yml": shared})
	out, code := auditGame(t, o)
	if code != 0 {
		t.Errorf("exit %d, want 0:\n%s", code, out)
	}
	want(t, out, "example/game,after,shared.yml / play", "misses: 0 misses")
}

// A runner with no size label can take any job, and the pool then books it as medium.
func TestAuditFailsAPoolJobWithNoSizeLabel(t *testing.T) {
	o := newOutside(t)
	s := settingstest.Example()
	s.CI = &settings.CI{GitHubOwner: "example", Repos: []string{"game"}, OtherRunners: []string{"linux-container"}}
	settingstest.Write(t, os.Getenv("HOME"), s)
	o.repository(audited, table(
		"| c.yml / tier | push, batch | by tier |",
		"| c.yml / container | push, batch | container lane |",
		"| c.yml / pi | push, batch | on the Pi |",
		"| c.yml / combined | batch | every test |",
	), map[string]string{"c.yml": `on: pull_request
jobs:
  tier:
    runs-on: ${{ fromJSON(vars.CI_TIER == 'mac_runner' && '["self-hosted","macOS","ARM64"]' || '["ubuntu-latest"]') }}
    steps: [{run: make}]
  container:
    runs-on: [self-hosted, linux-container]
    steps: [{run: make}]
  pi:
    runs-on: pi-light
    steps: [{run: brew install jq}]
  combined:
    if: startsWith(github.head_ref, 'infinitary-batch/')
    runs-on: [self-hosted, macOS, small]
    steps: [{run: "cd web && npm install -g pnpm"}]
`})

	// Run bare of --repo, the audit reads the settings file's repositories.
	out, code := o.run("audit")
	if code != 1 {
		t.Errorf("exit %d, want 1:\n%s", code, out)
	}
	want(t, out, "count: 2 misses", "c.yml / tier,no size label", "c.yml / combined,tools downloaded per job,npm install -g",
		"example/game,push,c.yml / tier; c.yml / container; c.yml / pi")
}

func TestAuditNamesAMissingTableAndAStaleRow(t *testing.T) {
	o := newOutside(t)
	o.repository(audited, "# Notes\n\nNo table yet.\n", real(t, "packages.yml"))
	out, code := auditGame(t, o)
	if code != 1 {
		t.Errorf("exit %d, want 1:\n%s", code, out)
	}
	want(t, out, "count: 1 miss", "no stage table", "example/game,main,packages.yml / test (medium)")
	unwanted(t, out, "not in the stage table")

	o.content("gh api repos/"+audited+"/contents/AGENTS.md", table(
		"| packages.yml / test | push, main | all |",
		"| packages.yml / gone | nightly | removed |",
		"| packages.yml / test | sometimes | typo |",
	))
	out, _ = auditGame(t, o)
	want(t, out, "rows_matching_nothing", "example/game,packages.yml / gone", `\"sometimes\" is not a stage`)
}

func TestAuditDoesNotPassWhatItCouldNotRead(t *testing.T) {
	o := newOutside(t)
	o.fails["gh api repos/"+audited+"/contents/.github/workflows"] = notThere
	o.fails["gh api repos/"+audited] = notThere
	out, code := auditGame(t, o)
	if code != 1 {
		t.Errorf("exit %d, want 1:\n%s", code, out)
	}
	want(t, out, "unread", "misses: none in what could be read")
	unwanted(t, out, "0 misses")
}
