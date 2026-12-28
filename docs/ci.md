# CI checks

`ft-axi ci` answers three questions about CI without opening a web page. It reads only, and uses the GitHub and CircleCI command-line sign-ins; it never handles a token.

| Command | Answers |
|---|---|
| `ft-axi ci` | which GitHub jobs wait for a runner, longest first, and the free quota left |
| `ft-axi ci why <pr> [check]` | where each check of a pull request ran and what decided it |
| `ft-axi ci logs <pr> [check]` | the failing lines of the failed checks, from GitHub Actions or CircleCI |

`why` and `logs` read the repository named by `--repo OWNER/NAME`, or the `origin` of the folder you are in. They need no settings.

## Settings

The bare view needs a `ci` section in the [settings file](settings.md):

```json
"ci": {
  "github_owner": "example",
  "repos": ["app", "site"],
  "github_minutes": 2000,
  "circleci": {"org_id": "00000000-0000-0000-0000-000000000000", "credits": 30000, "reset_day": 5}
}
```

`github_minutes` is the plan's included Actions minutes a month, counted in Linux minutes; leave it or `circleci` out to leave that quota out. `reset_day` is the day of the month, in UTC, that CircleCI's credits renew.

A build of `ft-axi` from before this section existed refuses a settings file that has it, so install first.

## What the figures mean

- **Waiting jobs** are GitHub Actions jobs that are queued, in runs that are queued or running. CircleCI's queue is not listed.
- **GitHub minutes** are this calendar month's Actions minutes of private repositories, each priced at list price and divided by a Linux minute's. The sign-in needs the `user` scope: `gh auth refresh -h github.com -s user`.
- **CircleCI credits** are summed from a usage export since the last `reset_day`. CircleCI allows ten exports a day for the whole organization, shared with anything else that asks, so each computer asks for one a day at most and shows how old the figure is. A refused or failed ask counts as that day's one. The figure is kept in `~/.local/state/ft-axi/ci-circleci.json`.
- **why** shows the job's `runs-on` and `if` as the workflow file has them, and each repository variable they read with its value and when it changed. It does not know why something else, such as a router, chose a variable's value.

Something that could not be read is listed under `unread`, and the command exits 1.
