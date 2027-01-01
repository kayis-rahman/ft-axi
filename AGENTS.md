# ft-axi: notes for agents

If `fleet/AGENTS.md` exists in this checkout, read it before you start: it holds the owner's own rules.

Go-only tools that help coding agents share one Mac and run model jobs on a rented Google Colab GPU. Never add shell or Python here.

What differs between owners is in `~/.config/ft-axi/settings.json` ([Settings](docs/settings.md)). The program carries no accounts, drives, schedules or models: never add one to the code or its tests.

Every tool follows the AXI rules (github.com/kunchenguid/axi): results and errors are TOON on stdout, exit 0 is done, 1 failed, 2 a wrong command line with nothing done, and `--help` works on each action. [AXI conventions](docs/axi.md) covers what a tool shows run bare and how to build and test a working copy. `skills/ft-axi/SKILL.md` is generated: after changing a command or its summary, regenerate it, or `go test` fails.

**Only `ft-axi install` writes `~/.local/bin/ft-axi`**: never build or copy to it or to an old tool name beside it ([Installing](docs/install.md)). In a checkout installed from, update with `install`, not the build-and-link line, which points `bin`'s names back at an unsigned build. (The update timer installs through the same code.) `install --create-certificate` writes to the login keychain: ask the Mac's owner first. `ft-axi permit` raises a macOS prompt: run it only with them at the screen.

## Rules and consent limits

### Colab GPU jobs and test runs

- `fm-colab-gpu` mesh, texture, video, music, sfx and chat rent a GPU and spend compute units: run one only with the owner's fresh consent.
- `fm-colab-gpu` jobs run side by side, one runtime each, and a refused job waits and asks again by itself; do not queue them behind one another or wait on a lock file.
- Every Colab job and `sweep` needs `--owner <your task key>` (or `FM_COLAB_OWNER`). It never uses or stops another owner's runtime; `sweep --all` stops every owner's, so use it only after a crash. Run `sweep` after any crash.
- Free checks are `fm-colab-gpu usage` (compute units, read only) and `fm-colab-gpu sweep --owner <key>` (stops only that owner's `fmgpu-*` runtimes).
- `ft-axi colab test` sends only tracked and unignored new files of repositories in the settings file's `colab_test`, never keys or `.env` files (`*.env` files holding a key stay unsent; one with only a version or checksum is sent), and never runs on this Mac. It needs no separate consent for a repository on that list; adding a repository to that list is the owner's call. Which runs to send there is the owner's rule.
- Run `ft-axi test run` directly, never inside `infinitary-load-axi run`. A move to Colab sends files and spends compute units under the `colab test` limits.
- The `colab` CLI keeps its own sign-in: never read, print or copy it. `sfx` also needs a Hugging Face token (`hf auth login`): never print it.

### Claude cloud sessions

- `ft-axi cloud start` uses the weekly Claude allowance. Only the task that owns the work sends it, under its own `--owner` key.
- Send Linux work that needs no secret, device or live data; Mac, Xcode, simulator and Pi work stays local.
- At most two sessions at once, none starting at 20% of the weekly allowance left; do not raise either limit or start a session some other way.
- A session starts from current main; check its branch against main again, test and review it, before the pull request.
- Listing a repository in the settings file's `cloud.repos`, or connecting the Claude GitHub App to it, is the owner's call: a session sees its history and can push to it ([Claude cloud sessions](docs/cloud.md)).

### Simulators

- Run anything that uses any iOS simulator, a temporary iPad included, through `bin/fm-sim run` ([Simulator lease](docs/sim.md)). Use one device per run and never nest runs for two devices.
- Use `bin/fm-sim shutdown` in place of `xcrun simctl shutdown`.
- For a heavy simulator run, give its ask to `fm-sim run` or `temp` (`--processors`, `--memory-mib`) instead of wrapping it in `infinitary-load-axi run`: it then joins the line only once the simulator is free. Outside an admitted run, `fm-sim run` refuses `infinitary-load-axi run` in its command or in a script it runs.
- For a temporary iPad use `bin/fm-sim temp` in place of `run`, never `simctl create`. It deletes only simulators it made and never erases one.
- After changing `fm-sim`'s `simctl` calls, run the real test command named in [Simulator lease](docs/sim.md).

### Timers

- `bin/fm-testlab-timer`: `dispatch` and a live `tick` spend that day's free Test Lab quota: ask first. `plan`, `tick --dry-run` and `plist` are free.
- `ft-axi timer update`: a live `tick` signs with the login keychain certificate; loading it is the Mac owner's call. `plan` and `tick --dry-run` change nothing.
- `bin/fm-nightly-timer`: a live `tick` starts real builds and uploads: ask first. `plan`, `tick --dry-run` and `plist` are free. `plan` reads each run's result and starts, reruns and uploads nothing.
- `bin/fm-stores-timer` (`ft-axi timer stores`) costs nothing and only reads; it never signs in.
- `ft-axi timer privacy`: a live `tick` pushes a branch and opens a pull request on the site the settings name, and never merges; loading it is the Mac owner's call. `plan` and `tick --dry-run` only read ([Privacy timer](docs/privacy-timer.md)).
- `ft-axi timer backup`: `run` and a live `tick` copy the app's real record, private data, to the drive the settings name: that and loading it are the Mac owner's call. `plan` and `tick --dry-run` change nothing ([Backup timer](docs/backup-timer.md)).
- `ft-axi health`: read-only check of the configured timers, GitHub sign-in, Apple web session as the stores timer saved it, ft-axi crashes and unread low-space notices. It never signs in. Its timer posts one Mac notification per change. `ft-axi health install` loads that timer on each Mac ([Health check](docs/health.md)). The existing daily outside-wait check prints the same list; file no second daily automation. No Discord message is sent, and any future webhook stays in Secrets or the owner's secret store, never in settings or logs.

### CI, codespace and releases

- `bin/ft-axi ci` reads only and costs nothing ([CI checks](docs/ci.md)). CircleCI's figure comes from a usage export, asked for once a day at most because an organization's limit of ten a day is shared.
- Scripts that must not disturb a job (a cleanup, a restart) go on only when `ft-axi ci status` reads `running: false`; a failure or no answer means running.
- `ft-axi codespace status` reads only. `create` and `start` use the account's free core-hours, so run them only for that repository's own work, as GitHub's terms require, and `stop` it after. `delete` loses what is on its disk, and it cannot see other branches, stashes or worktrees: ask the account's owner first.
- `ft-axi release` carries no app's name, paths beyond its own layout or credentials. It writes only what `stamp` and `notes` are told to and `candidate`'s store text draft, and asks no store, except `set-xcode-number`: that one uses `asc`'s web session and never signs in, and the number can never be lowered, so ask the account's owner before running it against a real product.

### Flow

- `ft-axi flow record`: whoever has Flow open for work records the balance; make no visit only to read it. It opens no browser and costs nothing.
- `ft-axi flow walk plan` and `join` are free; `stills` uses a kept Flow sign-in and Flow's daily image limit, and `clips` spends Flow credits, up to `--max-credits`: ask the account's owner before either. The job file holds the account's profile, project, models and price.

### Shared caches, memory and read-only checks

- **Shared cache rule (strict):** every regenerable shared cache has one location that every shell, runner and task uses, and a size cap. Where the settings file names extra drives, a cache stays on one of them, and the shell's startup file and the default links must name the same folder. Every cache is registered in `internal/cachetrim/catalog.go`, or for a Linux computer in `linux.go`, and bounded by the hourly `bin/fm-cache` timer ([Shared caches](docs/cache.md)). A new tool that brings its own cache adds it to the catalog and `docs/cache.md` in the same change. A tool that finds its cache by itself gets that default folder linked to the one location by `bin/fm-cache link` (`setup` on Linux), in Go, never by a hand-made link or a second shell setting. The timer never deletes an entry written in the last hour, and clears a whole cache only under a `clear-when-idle` catalog rule while that cache's tools are not running. Never call `go clean -cache` as the standing trim.
- `bin/fm-stop-folder`: register it as a stop when you make a `BuildCache/<task>` folder; it deletes nothing and refuses `BuildCache/home` ([Programs left running from a build folder](docs/stop-folder.md)).
- `bin/fm-sheet` costs nothing and spends no compute units ([Contact sheets](docs/sheet.md)).
- `bin/fm-line-free list` (`ft-axi memory`), `bin/fm-stats` and `bin/fm-outside` read only and cost nothing ([Memory](docs/memory.md), [Stats](docs/stats.md), [Outside checks](docs/outside.md)).

### Private names and the guard hook

- **Never put the private-name list, or a name from it, in this repository: its tests use made-up names.**
- `bin/ft-axi names check` searches the commits a push would publish for the names in this Mac's private list, and `fm-guard` runs the same check before a `git push` to a listed public repository ([Private-name check](docs/private-names.md)).
- `fm-guard` refuses any single `sleep` of 2 minutes or more, and any `asc` call that could sign in to Apple unasked. Where the settings file sets `guard.refuse_python`, it refuses Python that would be kept; a throwaway Python script is still allowed ([The fm-guard hook](docs/guard.md)).
- Every `asc` call must carry `ASC_WEB_NO_AUTO_LOGIN=1` (as `ASC_WEB_NO_AUTO_LOGIN=1 asc …`, or exported earlier in the same call). `asc web auth login` and `asc cloudkit console login` sign in even with it set, so they are refused outright: ask the account's owner, who runs them in their own terminal.
- Install the hook on the search path with `ft-axi install` on every computer that runs crewmates. Use the hook command `fm-guard 2>/dev/null || true`, never a path to the program. In the Infinitary app this goes under Settings, General, Hooks (Add a hook, before a call, matcher `Bash`): crews do not load Claude Code's own settings, and the Hooks setting will not run a file over 1 MiB named by path. A person turns it on; ask before adding it to any user-wide settings.

### Brave profiles and Lightpanda

- Each Mac that runs Brave for a task must let Brave run in the background ([Browser profiles](docs/browser.md)).
- Open your tabs through `bin/fm-brave-profile` and never start a profile by hand (no `open -a`, no Brave command line of your own). It is headless by default; use only `show` and `hide` for windows.
- Use `show` only when a person asks to see that browser, for a task step's own window such as a voice take, or when `start` warns that the browser calls itself HeadlessChrome and the task needs a site that refuses that, such as X; a task step's window is hidden when its task ends, or by the next `tab close-all` that finds it free, and that close-all clears its strays too. A person's asking is their yes to restart it when nothing else is using it; a window opened before any `show` stays a person's. Add `--interrupt` only after they say to. Closing the window by hand closes its tabs, other tasks' included: ask for `hide` instead.
- The port listens on 127.0.0.1 only. Never read, copy or print a profile's cookies, passwords or tokens, and never sign out. Touch only your own tabs, and leave Brave running (never `pkill` it; it is shared). If `start` says the profile is open with no answering debugging port, or that its port is taken by a Brave that does not hold the profile, a Brave you did not start is in the way: report it, do not kill it. This never touches Brave's own default profile or Safari.
- Drive a kept profile's tab with agent-browser instead of `chrome-devtools-axi`. Install 0.45.1 once per computer, and never run `upgrade` or `install`. Never run `tab new`, `tab <another id>`, `close --all`, or anything with `--profile` or `--auto-connect`. Always give screenshots an absolute path in the task's evidence or temporary folder, never a bare or relative file name.
- Lightpanda may replace Brave only for reading trusted public pages ([Read public pages with Lightpanda](docs/lightpanda.md)): set `LIGHTPANDA_DISABLE_TELEMETRY=true` before its session starts, use 1.0.11 or later, no sign-ins, cookies, private data or kept profile, and reading only: never fill forms with it or use it to check what a person sees. When a page reads wrong or a read fails, use Brave.

## How-to docs

Usage, setup, flags and explanation for each tool are in `docs/`:

| What | Doc |
|---|---|
| AXI rules, building and testing the skill file | [AXI conventions](docs/axi.md) |
| Build, signed install, certificate and permit | [Installing](docs/install.md) |
| Settings keys | [Settings](docs/settings.md) |
| Colab 3D, video, audio, chat and test runs | [Colab GPU jobs](docs/colab-gpu.md) |
| Simulator lease and temporary iPads | [Simulator lease](docs/sim.md) |
| Brave profiles, agent-browser and showing a window | [Browser profiles](docs/browser.md) |
| Lightpanda for public pages | [Lightpanda](docs/lightpanda.md) |
| Shared caches and trimming | [Shared caches](docs/cache.md) |
| Programs left running from a build folder | [Build folders](docs/stop-folder.md) |
| Contact sheets | [Contact sheets](docs/sheet.md) |
| Memory held by tasks and programs | [Memory](docs/memory.md) |
| Token and review figures | [Stats](docs/stats.md) |
| Outside checks and store status | [Outside checks](docs/outside.md) |
| Health check of timers and other faults | [Health check](docs/health.md) |
| CI checks, audit and running-job status | [CI checks](docs/ci.md) |
| GitHub codespace | [Codespace](docs/codespace.md) |
| Claude cloud sessions | [Claude cloud sessions](docs/cloud.md) |
| Release numbers, notes and candidate | [Release numbers and notes](docs/release.md) |
| Private-name check | [Private-name check](docs/private-names.md) |
| Guard hook behaviour and install | [The fm-guard hook](docs/guard.md) |
| Flow credit balance | [Flow credit balance](docs/flow.md) |
| Flow walk video | [A walk video with Google Flow](docs/flow-walk.md) |
| Timers: backup, nightly, privacy, Test Lab, stores, update | [backup](docs/backup-timer.md), [nightly](docs/nightly-timer.md), [privacy](docs/privacy-timer.md), [Test Lab](docs/testlab-timer.md), [stores](docs/stores-timer.md), [update](docs/update-timer.md) |
