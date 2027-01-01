# Nightly timer

`bin/fm-nightly-timer` starts nightly GitHub workflows from a Mac at 4:00 in the time zone the [settings file](settings.md) names (summer and winter), because GitHub's own schedules start them hours late. The jobs are the settings file's; `plan` lists them.

## Commands

- `plan`: print the jobs, when they are due, and tonight's result for each. The result read only sends GET: it does not start, rerun or upload a workflow.
- `tick [--dry-run]`: from 4:00 on, start each job that has not run tonight, on `main` with input `nightly=true`. `--dry-run` reports each job and starts and writes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.nightly-timer`, which runs `tick` every five minutes and logs to `~/Library/Logs/fm-nightly-timer.log`. `plist` prints it. `install` refuses a task worktree: build into the kept checkout (`go run ./cmd/ft-axi install`, see [Signed install](install.md)) and run `bin/fm-nightly-timer install` from there.

## Rules

- A job has run tonight if, since local midnight, its workflow has a scheduled run or a run named `Nightly`. A run started by hand under another name does not count. Having started is not a result.
- After that run exists, its conclusion is read, and so is a run it starts afterwards. That is a workflow it dispatches with `gh workflow run`, a `workflow_run` whose file names this workflow, or, when this workflow's run name depends on `workflow_run.display_title`, a later run of the same workflow. A marker that only skips its jobs stays running until that later run is listed. A dispatch is given 20 minutes after the parent completes to appear; a script that then starts nothing leaves the parent's result. The result is `passed`, `skipped`, `failed`, `running`, `never` (no run tonight), `no_runner` or `unread`.
- `failed` is a step that ran and failed, with that step's name and its first error message. `no_runner` is a check that ended before any step because no runner took it. Those two are not the same.
- A tick reads a `passed` or `skipped` result again once it is 30 minutes old, so a follow-on run that fails later changes it. A `failed` result is not read again.
- `plan`, a bare `ft-axi` (from the last tick's saved reading) and `ft-axi health` show the results. A failure or a check no runner took is a health fault, told once per run, the same way as the other health faults.
- A job with `after` waits for the nightly runs of that workflow to finish, or for 5:00.
- A Mac that was asleep or off starts what is left when it is back that day. After a restart nothing runs until someone logs in.
- If a start still fails at 5:00 or later, one Mac notification is posted that day, with the reason in the log.
- State for the day is kept in `~/Library/Application Support/fm-nightly-timer/`.

## Handing a workflow over

A workflow is handed over when, in one change, it gains a `nightly` input, names those runs `Nightly` (`run-name`), and loses its `schedule:`. Both the input and the run name matter: without the name, a run cannot be recognised as tonight's. Until then GitHub refuses the start (HTTP 422, `Unexpected inputs provided`), the timer leaves the job to the schedule, and that is logged, not notified. A refusal from a workflow with no `schedule:` is a failed start.

## Sign-in

It uses the `gh` sign-in already on the Mac, as the [Test Lab timer](testlab-timer.md) does.
