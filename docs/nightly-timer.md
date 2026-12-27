# Nightly timer

`bin/fm-nightly-timer` starts nightly GitHub workflows from a Mac at 4:00 in the time zone the [settings file](settings.md) names (summer and winter), because GitHub's own schedules start them hours late. The jobs are the settings file's; `plan` lists them.

## Commands

- `plan`: print the jobs and when they are due.
- `tick [--dry-run]`: from 4:00 on, start each job that has not run tonight, on `main` with input `nightly=true`. `--dry-run` reports each job and starts and writes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.nightly-timer`, which runs `tick` every five minutes and logs to `~/Library/Logs/fm-nightly-timer.log`. `plist` prints it. `install` refuses a task worktree: build into the kept checkout (`go run ./cmd/ft-axi install`, see [Signed install](install.md)) and run `bin/fm-nightly-timer install` from there.

## Rules

- A job is done for the night if, since local midnight, its workflow has a scheduled run or a run named `Nightly`. A run started by hand under another name does not count.
- A job with `after` waits for the nightly runs of that workflow to finish, or for 5:00.
- A Mac that was asleep or off starts what is left when it is back that day. After a restart nothing runs until someone logs in.
- If a start still fails at 5:00 or later, one Mac notification is posted that day, with the reason in the log.
- State for the day is kept in `~/Library/Application Support/fm-nightly-timer/`.

## Handing a workflow over

A workflow is handed over when, in one change, it gains a `nightly` input, names those runs `Nightly` (`run-name`), and loses its `schedule:`. Both the input and the run name matter: without the name, a run cannot be recognised as tonight's. Until then GitHub refuses the start (HTTP 422, `Unexpected inputs provided`), the timer leaves the job to the schedule, and that is logged, not notified. A refusal from a workflow with no `schedule:` is a failed start.

## Sign-in

It uses the `gh` sign-in already on the Mac, as the [Test Lab timer](testlab-timer.md) does.
