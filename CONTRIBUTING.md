# Contributing

This is one person's working tool, shared as is: issues and pull requests are welcome, with no promise of an answer or a merge.

## Report a problem or an idea

Open a [GitHub issue](https://github.com/kayis-rahman/ft-axi/issues). For a problem, say what you ran, what you expected, what it printed, your operating system and `ft-axi --version`. Issues are public: remove tokens, account names and personal paths first.

## What goes where

Everything in this repository, its history included, is public.

| What | Where it goes |
|---|---|
| Code, general docs, tests with made-up values | this repository |
| Drives, schedules, models, profiles and repository lists | the [settings file](docs/settings.md) on each computer |
| Your rules for agents, runbooks and your apps' release actions | a private repository of your own |
| Names of your own apps, projects, computers and accounts | your [private-name list](docs/private-names.md), never here |
| Keys, tokens and passwords | a secret store or each tool's own sign-in, never any repository |

## Send a pull request

`main` takes changes only through a pull request whose `test` check passes. It cannot be force-pushed or deleted.

1. Fork the repository and make a branch from `main`.
2. Make one change per pull request.
3. Run what the `test` check runs, on a Mac:

   ```sh
   gofmt -l .                        # must print nothing
   go vet ./...
   go test ./...
   GOOS=linux go build ./cmd/ft-axi
   ```

   The check also scans every commit of the branch for secrets and fails on one:

   ```sh
   go run github.com/zricethezav/gitleaks/v8@v8.30.1 git --redact --log-opts="-m HEAD" .
   ```

4. Open the pull request against `main`. Commit subjects here read `type(scope): summary`, such as `fix(sim): ...` or `docs: ...`.

## Rules for code

- Go only: no shell or Python.
- No accounts, drives, schedules, models or other personal values in the code or its tests. They belong in the [settings file](docs/settings.md).
- Results and errors are TOON on stdout. Exit 0 is done, 1 failed, 2 a wrong command line with nothing done. `--help` works on each action.
- After changing a command or its summary, run `go run ./cmd/ft-axi skill > skills/ft-axi/SKILL.md`, or the tests fail.
- A tool that creates a cache adds it to the [cache catalog](docs/cache.md#adding-a-new-cache) in the same change.

[AGENTS.md](AGENTS.md) holds the rules and consent limits for coding agents; the how-to for each tool is in the docs it links to.
