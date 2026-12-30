# CI checks

`ft-axi ci` answers questions about CI without opening a web page. It reads only. All but `status` use the GitHub and CircleCI command-line sign-ins; it never handles a token.

| Command | Answers |
|---|---|
| `ft-axi ci` | which GitHub jobs wait for a runner, longest first, and the free quota left |
| `ft-axi ci why <pr> [check]` | where each check of a pull request ran and what decided it |
| `ft-axi ci logs <pr> [check]` | the failing lines of the failed checks, from GitHub Actions or CircleCI |
| `ft-axi ci status` | whether a CI job is running on this computer now |
| `ft-axi ci audit [--repo OWNER/NAME]` | what each stage runs, and where a repository's workflows miss its stage table |

`why` and `logs` read the repository named by `--repo OWNER/NAME`, or the `origin` of the folder you are in. They and `audit --repo` need no settings.

## A running job

`status` prints `running: true` or `running: false`, and each running job with its runner (`github` or `openrunner`). It reads the process table: a `Runner.Worker`, or `openrunner run`. The job the command itself runs in does not count, so a cleanup job can ask about the others.

A script that must not disturb a job goes on only when it reads `running: false`; a failure or no answer means running. An OpenRunner still waiting for its job counts as running, since it has no separate process for the job. `internal/cijob` owns what a runner and a job look like, and `memory` uses it too.

## Settings

The bare view needs a `ci` section in the [settings file](settings.md):

```json
"ci": {
  "github_owner": "example",
  "repos": ["app", "site"],
  "github_minutes": 2000,
  "circleci": {"org_id": "00000000-0000-0000-0000-000000000000", "credits": 30000, "reset_day": 5},
  "other_runners": ["linux-container"],
  "tool_cache": "~/ci/tool-cache"
}
```

`github_minutes` is the plan's included Actions minutes a month, counted in Linux minutes; leave it or `circleci` out to leave that quota out. `reset_day` is the day of the month, in UTC, that CircleCI's credits renew.

A build of `ft-axi` from before this section existed refuses a settings file that has it, so install first.

## The audit

`ft-axi ci audit` reads the workflows and the stage table on each default branch and changes nothing. Without `--repo` it reads every repository in the `ci` section. It exits 1 on a miss, or when something could not be read.

### The stage table

A project keeps the table in its `AGENTS.md`, or `CLAUDE.md`, under a `CI stages` heading:

```markdown
## CI stages

| Check | Stages | What it checks |
|---|---|---|
| tests.yml / tests | push, main, nightly, manual | game tests |
| platform-builds.yml / ios | nightly | iOS archive |
| ci.yml / e2e / Full e2e suite | nightly, manual | every browser flow |
```

`Check` is `workflow-file / job-id`, and every job has a row; a reusable workflow's jobs are listed under their own file. A third part names one step, for a check that moved without its job. `Stages` lists every stage the check may run on:

| Stage | Started by |
|---|---|
| `push` | a pull request |
| `batch` | a pull request from an `infinitary-batch/` branch |
| `main` | a push to a branch |
| `nightly` | a schedule, or a start by hand with a `nightly` input set |
| `release` | a tag push or a release |
| `manual` | any other start by hand |
| `after` | another workflow finishing, or a call from another repository |

A called workflow runs on its caller's stages, with its caller's inputs.

### Misses

| Miss | Meaning |
|---|---|
| `no stage table` | neither file has one |
| `not in the stage table` | a job has no row |
| `runs on an earlier stage` | a job or listed step can run on `push`, `batch` or `main` and its row does not say so; a row with `push` allows `batch` |
| `no size label` | a self-hosted runner the job can get has no `small`, `medium` or `large` label |
| `tools downloaded per job` | a step that can run on a self-hosted runner uses a toolchain setup action, `brew install`, `npm install -g` or `pip install`; a `setup-go` or `setup-node` step is left out when its version is kept (below) |
| `bad table row` | a row the audit cannot read |

### Kept toolchains

Where the pool gives each job a copy of one folder of toolchains, name that folder as `ci.tool_cache`. It is laid out as a runner's tool cache, `go/<version>/arm64` and `node/<version>/arm64`, each beside an `arm64.complete` file. The audit reads it on the computer it runs on, so where the setting is left out every setup step is reported, and a folder that cannot be read is also listed under `unread`.

A step's version is its `go-version` or `node-version`, or what its version file holds on the default branch. It is kept when the folder has that version, or one starting with it: `22` and `22.x` take a kept 22.24.0, and `go 1.27` a kept 1.27.5. These are still reported:

- no version named, `stable`, `lts/*`, `latest` or a range such as `^22` or `>=22`
- a version or version file given by an expression, such as a matrix value
- `check-latest: true`
- an `architecture` the folder does not hold (`arm64` when the step names none)

The audit does not check the folder against the pool's pinned digest, so a folder the pool refuses still counts.

Rows that match no job or step are listed as `rows_matching_nothing` and do not fail the audit.

Heaviness is what the table says: a large job on `push` passes when its row lists `push`.

### What it cannot see

A step whose `if` rules out macOS by `runner.os` downloads nothing on the pool. A condition that depends on a step's result counts as possibly true. A script that picks tests by what changed, `paths` filters, what a script downloads and a composite action's own steps and a workflow in another repository are not read; a job that calls one is listed as unread. Name a self-hosted runner that is not the pool in `ci.other_runners`, and its jobs need no size label.

## What the figures mean

- **Waiting jobs** are GitHub Actions jobs that are queued, in runs that are queued or running. CircleCI's queue is not listed.
- **GitHub minutes** are this calendar month's Actions minutes of private repositories, each priced at list price and divided by a Linux minute's. The sign-in needs the `user` scope: `gh auth refresh -h github.com -s user`.
- **CircleCI credits** are summed from a usage export since the last `reset_day`. CircleCI allows ten exports a day for the whole organization, shared with anything else that asks, so each computer asks for one a day at most and shows how old the figure is. A refused or failed ask counts as that day's one. The figure is kept in `~/.local/state/ft-axi/ci-circleci.json`.
- **why** shows the job's `runs-on` and `if` as the workflow file has them, and each repository variable they read with its value and when it changed. It does not know why something else, such as a router, chose a variable's value.

Something that could not be read is listed under `unread`, and the command exits 1.
