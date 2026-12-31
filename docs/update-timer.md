# Update timer

`ft-axi timer update` installs newly merged ft-axi by itself. Every ten minutes it reads the project's `main`, and when that is newer than the installed build, [passed its check](#which-commits-it-installs) and the Mac is idle, it fast-forwards a kept checkout and runs the [signed install](install.md) there. A build that [does not start](#when-a-build-does-not-start) is switched back.

**Whatever merges into `main` and passes its check then runs on the Mac without another look.** Turn it on only where that is what you want.

## Turn it on

First install signed by hand, as [Installing](install.md#signed-install) describes. The first signing may raise a keychain window; the job cannot answer one. Then, in the kept checkout:

```sh
ft-axi timer update install
```

The checkout must be on `main`, with its own `.git` folder (not a task's worktree). Its `origin` is not used: the job reads `https://` plus the module name in `go.mod`, which needs no sign-in.

## Commands

- `plan`: show the checkout, the installed build, what the job last said and any agent still to be loaded.
- `tick [--dry-run]`: what the job runs. `--dry-run` says what would happen and changes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.update-timer`, which logs to `~/Library/Logs/ft-axi-update.log`.

## Which commits it installs

Only the newest commit of `main`, and only when its `test` check from GitHub Actions passed. Where that check never ran on `main` (it was cancelled, or no runner took it), the merged pull request's check counts instead, when it passed and the pull request's head holds exactly the same files as the commit on `main`.

A failed check, or a check that never ran with no pull request to stand in, holds, sends one notification and is read again hourly, so a rerun that passes is picked up. While the check has not finished, or GitHub does not give a readable answer, the job waits and installs nothing, and sends one notification after a day.

The job reads GitHub's public API with no sign-in, which GitHub limits to 60 reads an hour for one network address. It asks only when `main` is newer than the installed build, remembers a pass, and leaves a used up limit until it resets.

## When it installs

Idle means no CI job is running under GitHub's runner or OpenRunner (an OpenRunner still waiting for a job counts) and no other ft-axi tool is running. `fm-guard` does not count, nor does a chat server (`colab chat --api`, also what `colab up --api` leaves running), which keeps running the build it started with. While busy, it tries again at the next run, and sends one notification once a newer build has waited a day. Load from other programs is not looked at.

It holds, sends one notification and changes nothing when:

- the checkout is not on `main`, has uncommitted or untracked files, or has commits `main` does not;
- the installed build holds work `main` does not, such as a branch build installed by hand;
- the installed ft-axi is not signed;
- the installed build cannot read the settings file.

## When a build does not start

Every install keeps the program it replaced, as `~/.local/bin/.ft-axi.previous`. After installing, the job checks that the new build:

- answers `--version`;
- reads the settings file;
- accepts the command line of every loaded launch agent that starts ft-axi (by running it with `--help`), and launchd can start each one it loaded again.

If any of these fails, the job puts the earlier program back, loads the agents again, sends one notification and never installs that commit again; a newer commit is tried. A run cut short during an install is checked at the next run. The update job itself is loaded only after its run ends, so the helper that loads it does this check for it. An agent with a run under way during the install is loaded later, and only its command line is checked.

It never makes a certificate and never installs unsigned; `ft-axi install` itself refuses to change a signed program's identity. A failed install, including one stopped after ten minutes of waiting on a keychain window, is notified and tried again a day later, or at once for a newer `main`.
