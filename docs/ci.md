# CI checks

`ft-axi ci` answers questions about CI without opening a web page. It reads only, and uses the GitHub and CircleCI command-line sign-ins; it never handles a token.

| Command | Answers |
|---|---|
| `ft-axi ci` | which GitHub jobs wait for a runner, longest first, and the free quota left |
| `ft-axi ci why <pr> [check]` | where each check of a pull request ran and what decided it |
| `ft-axi ci logs <pr> [check]` | the failing lines of the failed checks, from GitHub Actions or CircleCI |
| `ft-axi ci audit [--repo OWNER/NAME]` | what each stage runs, and where a repository's workflows miss its stage table |

`why` and `logs` read the repository named by `--repo OWNER/NAME`, or the `origin` of the folder you are in. They and `audit --repo` need no settings.

## Settings

The bare view needs a `ci` section in the [settings file](settings.md):

```json
"ci": {
  "github_owner": "example",
  "repos": ["app", "site"],
  "github_minutes": 2000,
  "circleci": {"org_id": "00000000-0000-0000-0000-000000000000", "credits": 30000, "reset_day": 5},
  "other_runners": ["linux-container"]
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
| `tools downloaded per job` | a step that can run on a self-hosted runner uses a toolchain setup action, `brew install`, `npm install -g` or `pip install` |
| `bad table row` | a row the audit cannot read |

Rows that match no job or step are listed as `rows_matching_nothing` and do not fail the audit.

Heaviness is what the table says: a large job on `push` passes when its row lists `push`.

### What it cannot see

A condition that depends on a step's result counts as possibly true. A script that picks tests by what changed, `paths` filters, what a script downloads and a composite action's own steps and a workflow in another repository are not read; a job that calls one is listed as unread. Name a self-hosted runner that is not the pool in `ci.other_runners`, and its jobs need no size label.

## What the figures mean

- **Waiting jobs** are GitHub Actions jobs that are queued, in runs that are queued or running. CircleCI's queue is not listed.
- **GitHub minutes** are this calendar month's Actions minutes of private repositories, each priced at list price and divided by a Linux minute's. The sign-in needs the `user` scope: `gh auth refresh -h github.com -s user`.
- **CircleCI credits** are summed from a usage export since the last `reset_day`. CircleCI allows ten exports a day for the whole organization, shared with anything else that asks, so each computer asks for one a day at most and shows how old the figure is. A refused or failed ask counts as that day's one. The figure is kept in `~/.local/state/ft-axi/ci-circleci.json`.
- **why** shows the job's `runs-on` and `if` as the workflow file has them, and each repository variable they read with its value and when it changed. It does not know why something else, such as a router, chose a variable's value.

Something that could not be read is listed under `unread`, and the command exits 1.
