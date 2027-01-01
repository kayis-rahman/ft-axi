# ft-axi

Command-line tools that help coding agents share one Mac, in Go, built into one program. Results and errors are [TOON](https://github.com/toon-format/toon) on stdout, following the [AXI](https://github.com/kunchenguid/axi) principles.

| Area | What it does |
|---|---|
| `ft-axi sim` | keeps at most one iOS simulator booted and shares it between runs |
| `ft-axi browser` | starts Brave on a kept sign-in profile and closes each task's tabs when it ends, and stray tabs in hidden profiles nobody is using; restarts a hidden one as a window for a person to see |
| `ft-axi colab` | 3D, video, music and sound jobs, a chat with your own model on a rented Google Colab GPU, and test runs on a Colab machine without one |
| `ft-axi test` | a test run that waits in the heavy-run line and moves to Colab when the line has not started it after 30 minutes |
| `ft-axi cache` | keeps shared build caches under size caps, on an hourly timer, on a Mac or Linux; on a Mac it can also delete old build folders, temporary files, Claude history and, when the disk is low, idle working copies’ packages and build output, and warn of low space or a large task folder |
| `ft-axi memory` | lists what holds memory and why |
| `ft-axi stop-folder` | ends what still runs from a build folder |
| `ft-axi names` | checks the commits a push would publish against your own [private-name list](docs/private-names.md) |
| `ft-axi sheet` | puts pictures, or a video's frames, on one contact sheet |
| `ft-axi outside` | prints what changed in App Store review and timed GitHub workflows, and your apps' status on each store; `--save` adds reviews, feedback, messages, comments and the App Store's and Google Play's nightly and production versions |
| `ft-axi flow` | keeps the Google Flow credit balance you saw for an account; it opens no browser |
| `ft-axi flow walk` | makes a Google Flow video of a walk from a preview video: restyled stills, clips between them and room names ([docs/flow-walk.md](docs/flow-walk.md)) |
| `ft-axi release` | gives an app's builds one version and build number on iOS and Android, refuses an unsafe upload, sets Xcode Cloud's next build number, gathers release notes and prepares a release candidate ([docs/release.md](docs/release.md)) |
| `ft-axi ci` | shows the jobs waiting for a runner and the free CI quota left, why a pull request check ran where it did, the failing lines of its log, and where workflows miss a project's stage table; `ci status` says whether a job is running under GitHub's runner or OpenRunner ([docs/ci.md](docs/ci.md)) |
| `ft-axi codespace` | creates, starts, stops, deletes and shows the one GitHub codespace of a repository ([docs/codespace.md](docs/codespace.md)) |
| `ft-axi cloud` | sends a task's coding to a Claude Code cloud session and fetches the branch it pushes ([docs/cloud.md](docs/cloud.md)) |
| `ft-axi stats` | token and review figures for agent tasks |
| `ft-axi health` | read-only check of the timers, GitHub sign-in, Apple web session, ft-axi crashes and unread low-space notices; its timer posts one Mac notification per change ([docs/health.md](docs/health.md)) |
| `ft-axi timer backup` | makes a daily checked copy of the Infinitary app's record on another drive |
| `ft-axi timer nightly` | starts GitHub workflows at 4:00 in your time zone |
| `ft-axi timer privacy` | opens one site pull request per app whose privacy text changed, never merges it, and checks the live page after the release |
| `ft-axi timer testlab` | starts one repository's device test workflow a day |
| `ft-axi timer stores` | saves what each store says about your apps once a day, for a panel to read |
| `ft-axi timer update` | installs newly merged ft-axi that passed its check from a kept checkout while the Mac is idle |
| `ft-axi guard` | a tool-call hook that refuses long sleeps and commands that would sign in unasked |

`ft-axi <area> --help` lists an area's actions, and `skills/ft-axi/SKILL.md` lists them all for an agent.

## Install

macOS, with Go 1.24 or later. Only `ft-axi cache` also runs on Linux ([docs/cache.md](docs/cache.md#on-linux)).

```sh
git clone https://github.com/kayis-rahman/ft-axi
cd ft-axi
go run ./cmd/ft-axi install --unsigned
```

This builds the program into `~/.local/bin`; put that folder on your `PATH`, then run `ft-axi --help`. [docs/install.md](docs/install.md) covers updating, removing and the signed install, which keeps macOS permissions across updates.

## What each area needs

| Area | Also needs |
|---|---|
| `sim` | Xcode |
| `browser` | Brave in `/Applications`, and a `browser` section in the settings. Tabs close by themselves at task end only under the Infinitary app; elsewhere run `ft-axi browser tab close-all` |
| `colab` | the `colab` CLI, signed in. `sfx` also needs a Hugging Face token, `chat` and `test` a settings section |
| `sheet` | `ffmpeg`, for video only |
| `flow walk` | a signed-in Flow browser profile, `agent-browser` and `ffmpeg` |
| `outside` | `asc` for the App Store, `gh` for workflows |
| `timer nightly`, `timer testlab` | `gh`, signed in, and their settings sections |
| `timer stores` | `asc` for the App Store, and a `stores` section |
| `timer privacy` | `gh`, signed in, Go, and a `privacy` section |
| `timer backup` | the Infinitary app's data folder, another drive and a `backup` section |
| `timer update` | Git, a kept checkout and a [signed install](docs/install.md#signed-install) |
| `health` | `launchctl`; `gh-axi` for the GitHub sign-in check; run `ft-axi health install` once on each Mac |
| `release` | Git; `candidate` also needs [`gh`](https://cli.github.com), `set-xcode-number` also needs [`asc`](https://github.com/rorkai/App-Store-Connect-CLI). It also runs in CI without installing ([docs/release.md](docs/release.md)) |
| `ci` | `gh`, signed in; `circleci`, signed in, for CircleCI; a `ci` settings section for the bare view |
| `codespace` | `gh-axi`, signed in with the `codespace` and `user` scopes; a `codespace` settings section |
| `cloud` | `claude`, signed in with a claude.ai account, and `git`; a `cloud` settings section |

## More docs

- [Installing](docs/install.md), [settings](docs/settings.md) and [AXI conventions](docs/axi.md)
- [Shared caches](docs/cache.md), [Colab GPU jobs](docs/colab-gpu.md), [release numbers](docs/release.md), [CI checks](docs/ci.md), [walk videos](docs/flow-walk.md), [Flow credit balance](docs/flow.md), [codespace](docs/codespace.md), [Claude cloud sessions](docs/cloud.md)
- [Simulator lease](docs/sim.md), [browser profiles](docs/browser.md), [Lightpanda](docs/lightpanda.md)
- [Contact sheets](docs/sheet.md), [memory](docs/memory.md), [stats](docs/stats.md), [health check](docs/health.md), [outside checks](docs/outside.md), [fm-guard hook](docs/guard.md), [private names](docs/private-names.md)
- Timers: [backup](docs/backup-timer.md), [nightly](docs/nightly-timer.md), [privacy](docs/privacy-timer.md), [Test Lab](docs/testlab-timer.md), [stores](docs/stores-timer.md), [update](docs/update-timer.md)
- [Programs left running from a build folder](docs/stop-folder.md)
- [Contributing](CONTRIBUTING.md): report issues and send pull requests

## Settings

The program carries no accounts, drives, schedules or models of its own. What differs from one owner to another is in `~/.config/ft-axi/settings.json`; [docs/settings.md](docs/settings.md) shows it. A timer, the browser tool and the chat stop with an error when their section is missing.

## Before you use it

- `colab` rents Google Colab GPUs and spends compute units. It needs the official `colab` CLI, signed in.
- `stats` and parts of `memory` read the data of the Infinitary desktop app and are of little use without it.
- This is one person's working tool, shared as is. There are no releases, builds to download or promises of support.

## Licence

MIT, see [LICENSE](LICENSE). Jobs download their models and tools at run time under their own licences; [docs/colab-gpu.md](docs/colab-gpu.md) lists them.
