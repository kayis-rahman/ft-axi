# Privacy timer

`ft-axi timer privacy` keeps a site's copy of each app's privacy text current. A site that republishes app privacy texts records the git blob of each text it holds. When an app's main has a different blob, the timer runs the site's sync tool and opens one pull request on the site for that app. It never merges: merging publishes wording, so that stays the owner's.

## Commands

- `plan`: the site and the apps.
- `tick [--dry-run]`: one round, described below. `--dry-run` reads GitHub and changes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.privacy-timer`, which runs `tick` every 15 minutes and logs to `~/Library/Logs/ft-privacy-timer.log`. `plist` prints it. Install from a kept checkout or the [signed install](install.md), never a task worktree.

## What a tick does

1. **Live check.** For each text the site's main records that has not passed yet, it runs the release kit's `privacy live` action against the app's text as of the recorded commit. For the first hour after a new text appears, a refusal means the site is still releasing. After that it is a failure: one notification, and it is checked again at every tick until it passes.
2. **Compare.** For each app it reads `store/privacy.json` on main, then the blob of the text `page.text` names, and compares it with the blob in the site's sources file.
3. **Pull request.** For each app whose text differs, it runs the sync tool on a fresh copy of the site's main, pushes the branch `privacy-sync-<page>` and opens a pull request, with one notification. Each app has its own, so one text can be published while another waits for a release. There is never a second one for the same app:
   - while it is open and holds the current text, nothing changes;
   - when the text changes again, the same branch is rebuilt, unless it has commits the job did not push, in which case it is left alone and you are told;
   - closed without merging, it is not opened again until the text changes.

[`ft-axi health`](health.md) lists a failed live check, and a pull request that has waited a day.

## What it needs

- The `privacy` section of the [settings file](settings.md).
- The `gh` sign-in on the Mac, used for the API and for git. Nothing signs in.
- `go`, which builds the sync tool and the release kit from their own repositories.
- A site whose sync folder holds a Go program taking `-site`, `-app`, `-repo` and `-commit`, and a check folder holding a Go program that takes `privacy live --root DIR`.

The timer clones what it needs into `~/Library/Application Support/ft-privacy-timer/repos`, without file contents until they are read, and never touches your working copies. `state.json` beside it holds the last check of each app and the open pull requests.

A live `tick` pushes a branch and opens a pull request: loading the timer is the Mac owner's call.
