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
	"path/filepath"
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

// keptFolder lays out the pool's kept toolchains as a runner's tool cache and
// names the folder in the settings file. The versions are the pool's own.
func keptFolder(t *testing.T, versions ...string) {
	t.Helper()
	home := os.Getenv("HOME")
	for _, v := range versions {
		dir := filepath.Join(home, "tool-cache", v)
		if err := os.MkdirAll(filepath.Join(dir, "arm64"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "arm64.complete"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := settingstest.Example()
	s.CI = &settings.CI{GitHubOwner: "example", Repos: []string{"game"}, ToolCache: "~/tool-cache"}
	settingstest.Write(t, home, s)
}

func poolKeeps(t *testing.T) {
	t.Helper()
	keptFolder(t, "go/1.27.4", "go/1.27.5", "node/22.24.0", "node/26.10.0")
}

// Intent, from the task: a setup-go or setup-node step is not a download when
// the pool keeps the version it asks for, and an unkept one is still reported.
func TestAuditPassesKeptVersionsAndStillReportsOtherTools(t *testing.T) {
	o := newOutside(t)
	poolKeeps(t)
	o.repository(audited, "", real(t, "ci.yml", "ios-testlab.yml"))
	o.content("gh api repos/"+audited+"/contents/go.mod", "module example.com/game\n\ngo 1.27.5\n")

	out, _ := auditGame(t, o)
	want(t, out, "ios-testlab.yml / testlab,tools downloaded per job,google-github-actions/setup-gcloud\n")
	unwanted(t, out, "actions/setup-go", "actions/setup-node", "unread")
	if n := strings.Count(strings.Join(o.ran, "\n")+"\n", "/contents/go.mod\n"); n != 1 {
		t.Errorf("go.mod was read %d times, want once", n)
	}
}

func TestAuditReportsOnlyTheUnkeptVersion(t *testing.T) {
	o := newOutside(t)
	poolKeeps(t)
	o.repository(audited, "", real(t, "ci.yml"))
	o.content("gh api repos/"+audited+"/contents/go.mod", "module example.com/game\n\ngo 1.26.3\n")

	out, _ := auditGame(t, o)
	want(t, out, "ci.yml / verify,tools downloaded per job,actions/setup-go\n",
		"ci.yml / e2e,tools downloaded per job,actions/setup-go\n")
	unwanted(t, out, "actions/setup-node")
}

// The steps are the forms the audited projects' workflows use.
func TestAuditReadsTheVersionASetupStepAsksFor(t *testing.T) {
	const goMod = "module example.com/tool\n\ngo 1.26\n\ntoolchain go1.27.5\n"
	for _, c := range []struct {
		name, step  string
		file, holds string
		kept        bool
	}{
		{name: "a minor version", step: `uses: actions/setup-go@v6, with: {go-version: "1.27", cache: false}`, kept: true},
		{name: "an unkept minor", step: `uses: actions/setup-go@v6, with: {go-version: "1.26"}`},
		{name: "a bare major", step: `uses: actions/setup-node@v4, with: {node-version: 22}`, kept: true},
		{name: "a wildcard", step: `uses: actions/setup-node@v4, with: {node-version: 26.x}`, kept: true},
		{name: "an unkept patch", step: `uses: actions/setup-node@v4, with: {node-version: 22.23.0}`},
		{name: "a range", step: `uses: actions/setup-node@v4, with: {node-version: ">=22"}`},
		{name: "an expression", step: `uses: actions/setup-node@v6, with: {node-version: "${{ env.NODE_VERSION || '24' }}"}`},
		{name: "stable", step: `uses: actions/setup-go@v5, with: {go-version: stable}`},
		{name: "no version", step: `uses: actions/setup-go@v5`},
		{name: "check-latest", step: `uses: actions/setup-node@v4, with: {node-version: 22, check-latest: true}`},
		{name: "another architecture", step: `uses: actions/setup-node@v4, with: {node-version: 22, architecture: x64}`},
		{name: "the toolchain line", step: `uses: actions/setup-go@v6, with: {go-version-file: tools/go.mod}`, file: "tools/go.mod", holds: goMod, kept: true},
		{name: "the go line before v6", step: `uses: actions/setup-go@v5, with: {go-version-file: tools/go.mod}`, file: "tools/go.mod", holds: goMod},
		{name: "nvmrc", step: `uses: actions/setup-node@v4, with: {node-version-file: .nvmrc}`, file: ".nvmrc", holds: "v22\n", kept: true},
		{name: "an unkept nvmrc", step: `uses: actions/setup-node@v4, with: {node-version-file: .nvmrc}`, file: ".nvmrc", holds: "24\n"},
		{name: "package.json", step: `uses: actions/setup-node@v4, with: {node-version-file: package.json}`, file: "package.json", holds: `{"engines":{"node":"26.10.0"}}`, kept: true},
		{name: "a missing version file", step: `uses: actions/setup-node@v4, with: {node-version-file: .nvmrc}`, file: ".nvmrc"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := newOutside(t)
			poolKeeps(t)
			o.repository(audited, "", map[string]string{"c.yml": "on: pull_request\njobs:\n  build:\n    runs-on: [self-hosted, small]\n    steps: [{" + c.step + "}]\n"})
			if command := "gh api repos/" + audited + "/contents/" + c.file; c.holds != "" {
				o.content(command, c.holds)
			} else if c.file != "" {
				o.fails[command] = notThere
			}
			out, _ := auditGame(t, o)
			if reported := strings.Contains(out, "tools downloaded per job"); reported == c.kept {
				t.Errorf("reported %v, want %v:\n%s", reported, !c.kept, out)
			}
		})
	}
}

func TestAuditSaysWhenTheKeptFolderCannotBeRead(t *testing.T) {
	o := newOutside(t)
	keptFolder(t)
	o.repository(audited, "", real(t, "ci.yml"))

	out, code := auditGame(t, o)
	if code != 1 {
		t.Errorf("exit %d, want 1:\n%s", code, out)
	}
	want(t, out, "unread", "kept toolchains", `"actions/setup-node, actions/setup-go"`)
}

// Intent, from the task: tools are reported only where a pool job would really
// download, so a step the pool's Mac skips by runner.os is not one.
func TestAuditHonoursAStepsRunnerOS(t *testing.T) {
	o := newOutside(t)
	o.repository(audited, "", map[string]string{"c.yml": `on: pull_request
jobs:
  build:
    runs-on: [self-hosted, macOS, small]
    steps:
      - uses: actions/setup-java@v4
        if: runner.os == 'Linux'
      - run: pip install gcovr
        if: runner.os != 'macOS'
      - uses: google-github-actions/setup-gcloud@v2
        if: runner.os == 'macos'
`})
	out, _ := auditGame(t, o)
	want(t, out, "c.yml / build,tools downloaded per job,google-github-actions/setup-gcloud\n")
	unwanted(t, out, "setup-java", "pip install")
}
