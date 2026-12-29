# Update timer

`ft-axi timer update` installs newly merged ft-axi by itself. Every ten minutes it reads the project's `main`, and when that is newer than the installed build and the Mac is idle, it fast-forwards a kept checkout and runs the [signed install](install.md) there.

**Whatever merges into `main` then runs on the Mac without another look.** Turn it on only where that is what you want.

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

## When it installs

Idle means no CI job is running under GitHub's runner or OpenRunner (an OpenRunner still waiting for a job counts) and no other ft-axi tool is running. `fm-guard` does not count, nor does a chat server (`colab chat --api` or `--web`, also what `colab up --api` leaves running), which keeps running the build it started with. While busy, it tries again at the next run, and sends one notification once a newer build has waited a day. Load from other programs is not looked at.

It holds, sends one notification and changes nothing when:

- the checkout is not on `main`, has uncommitted or untracked files, or has commits `main` does not;
- the installed build holds work `main` does not, such as a branch build installed by hand;
- the installed ft-axi is not signed.

It never makes a certificate and never installs unsigned; `ft-axi install` itself refuses to change a signed program's identity. A failed install, including one stopped after ten minutes of waiting on a keychain window, is notified and tried again a day later, or at once for a newer `main`.
