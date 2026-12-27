# Test Lab timer

`bin/fm-testlab-timer` starts a daily real-device rotation (the workflow `testlab-rotation.yml`) from a Mac, one repository a day, because GitHub's own cron can start runs many hours late. The [settings file](settings.md) says which repository runs on each UTC weekday.

A day's run is due at 10:23 UTC (after the 08:00 UTC quota reset; UTC, so it does not move with daylight saving).

## Commands

Only the forms below are accepted. Anything else, such as a mistyped `--dryrun`, prints an error, exits 2 and does nothing. Run with nothing, it shows whether the job is installed and whose turn it is.

- `plan`: print the weekday table and today's turn.
- `tick [--dry-run]`: if today's run is due and no `testlab-rotation.yml` run of that repository was created since 08:00 UTC, dispatch it on `main` with `platforms=both`. Safe to call often; a Mac that slept through 10:23 catches up at the next tick, and a run a person already started counts.
- `dispatch <repo>`: start one rotation now. Spends that day's free Test Lab quota; ask first.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.testlab-timer`, which runs `tick` every five minutes and logs to `~/Library/Logs/fm-testlab-timer.log`. `plist` prints it. `install` records the path of the running binary and refuses a task worktree (deleted when the task closes): build into the kept checkout (`go run ./cmd/ft-axi install`, see [Signed install](install.md)) and run `bin/fm-testlab-timer install` from there. A failing tick (expired sign-in, offline Mac) only shows in that log, so check it if a rotation is missing.

## Sign-in

It uses the `gh` sign-in already on the Mac (`gh auth token`, `repo` scope covers workflow dispatch). The token is read per call and never printed or stored; launchd runs as the signed-in user, so the Keychain-held token is reachable.

## No GitHub schedule

Let this timer be the only thing that starts the rotations: each `testlab-rotation.yml` workflow takes `workflow_dispatch` only. Do not add a `schedule:` trigger back. The "already ran" check is one-way: it cannot stop GitHub's cron, which fires hours late, from starting the same repository again after this timer has. A day on which that Mac stays off or offline past the next 00:00 UTC has no rotation.
