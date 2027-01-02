# Shared caches

`bin/fm-cache` (also `ft-axi cache`) keeps every regenerable shared cache on a Mac or a Linux computer at one location that all shells, runners and tasks use, and under a size cap. This is the strict rule in `AGENTS.md`: a new tool that creates a cache registers it in `internal/cachetrim/catalog.go` and in the table below in the same change. Where the settings file names extra drives, its one location is on one of them.

## Commands

- `status`: print each managed cache, its location, its size and its cap. A cache whose tool's default folder does not lead to that location reads `default not linked`. It reads only.
- `link [--dry-run]`: on a Mac, make each such default folder a link to the location, first moving what it holds. It copies the files, swaps in the link and only then removes the old copy. A folder whose tool is seen running, or that already links somewhere else, is left as it is. pip runs under Python's process name, so it is not checked: what it writes during a move may be downloaded again. `--dry-run` changes nothing and must be spelled exactly.
- `trim [--dry-run]`: trim caches over their cap, oldest entries first. Where a cache's default folder is a link to its location and that folder is missing, it makes the empty folder again so later runs still reach the cache through the link. Where the settings file says so, it then deletes [build folders, temporary files and Claude history](#build-folders-temporary-files-claude-history-and-low-space). `--dry-run` prints what would be removed, makes no folder and deletes nothing; it must be spelled exactly. The hourly launch job runs `trim`.
- `notice`: print the disk space notices not printed before, and mark them printed.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.cache-trim`, which runs `trim` every hour and logs to `~/Library/Logs/fm-cache.log`. `install` refuses a task worktree: build and install `ft-axi` from the kept checkout (`docs/install.md`), then run `ft-axi cache install`.
- `plist`: print the launchd job, or on Linux the systemd units.

On Linux `setup` links the folders instead of `link`; `trim --home` and `status --home` are there too, and the timer is systemd's; see [On Linux](#on-linux).

## One location each

The [settings file](settings.md) may name two extra drives, written `<work>` and `<tools>` below. Where caches live on them, the shell's startup file and the default links must name the same folder:

- Go: `GOCACHE` and `GOMODCACHE` name `<work>/cache/go-build` and `<work>/cache/go-mod`. The default links `~/Library/Caches/go-build` and `~/go/pkg/mod` point at the same folders.
- npm: every shell uses `npm_config_cache=<tools>/offload/npm`, the target of the kept link `~/.npm`.
- Homebrew: `HOMEBREW_CACHE` names `<tools>/offload/homebrew-cache`, the target of `~/Library/Caches/Homebrew`.
- Gradle: `GRADLE_USER_HOME` names `<tools>/offload/gradle`, the target of `~/.gradle`.
- pip, uv, CocoaPods, DerivedData and go-rod's browsers take no shell setting, so every shell, runner and launch job uses the tool's default folder, and `ft-axi cache link` makes that folder a link: `~/Library/Caches/pip` to `<tools>/offload/pip-cache`, `~/Library/Caches/CocoaPods` to `<tools>/offload/cocoapods-cache`, `~/.cache/uv` to `<work>/offload/dot-cache/uv`, `~/.cache/rod/browser` to `<work>/offload/dot-cache/rod/browser` and `~/Library/Developer/Xcode/DerivedData` to `<work>/Xcode/DerivedData`. Where Xcode's derived data location is set, it names the same folder.
- pnpm keeps a store on each volume it installs on. `link` makes `~/Library/pnpm/store` and `<tools>/.pnpm-store` links to the one store, `<work>/offload/.pnpm-store`. Two stores' indexes cannot be merged, so where the one store already holds packages the other copy is dropped, and pnpm downloads again what it misses. A store a program has a file open in is left for a later run. Projects on the work drive link their packages from the store; projects on another volume copy them.

A Mac with no such drive keeps its caches on the internal disk in the standard per-user folders. The catalog resolves those paths when a drive is not named or not mounted, so the same tool and timer apply there.

## Catalog

| Cache | Location with the drives | Rule | Ceiling | Trimmed to |
|---|---|---|---|---|
| `go-build` | `<work>/cache/go-build` | `go-build` | 25 GB | 15 GB |
| `go-mod` | `<work>/cache/go-mod` | `clear-when-idle` | 8 GB | empty |
| `npm` | `<tools>/offload/npm/_cacache` | `files` | 3 GB | 1.5 GB |
| `npx` | `<tools>/offload/npm/_npx` | `entries` | 2 GB | 1 GB |
| `homebrew` | `<tools>/offload/homebrew-cache` | `files` | 4 GB | 2 GB |
| `yarn` | `<tools>/BuildCache/home/Yarn/v6` | `entries` | 2 GB | 1 GB |
| `clang` | `<work>/offload/clang-cache/ModuleCache` | `entries` | 3 GB | 1.5 GB |
| `node` | `<work>/tmp/node-compile-cache` | `files` | 2 GB | 1 GB |
| `pnpm` | `<work>/offload/.pnpm-store` | `files` | 3 GB | 1.5 GB |
| `pip` | `<tools>/offload/pip-cache` | `files` | 2 GB | 1 GB |
| `uv` | `<work>/offload/dot-cache/uv` | `clear-when-idle` | 3 GB | empty |
| `cocoapods` | `<tools>/offload/cocoapods-cache` | `clear-when-idle` | 3 GB | empty |
| `derived-data` | `<work>/Xcode/DerivedData` | `clear-when-idle` | 10 GB | empty |
| `golangci-lint` | `<tools>/BuildCache/home/golangci-lint` | `go-build` | 2 GB | 1 GB |
| `playwright` | `<tools>/BuildCache/home/ms-playwright` | `entries` | 2 GB | 1 GB |
| `remotion` | `<tools>/BuildCache/home/remotion-chrome` | `entries` | 2 GB | 1 GB |
| `swiftpm` | `<tools>/offload/swiftpm-cache` | `clear-when-idle` | 4 GB | empty |
| `cargo` | `<tools>/offload/cargo-registry` | `clear-when-idle` | 2 GB | empty |
| `gradle` | `<tools>/offload/gradle/caches` | `clear-when-idle` | 8 GB | empty |
| `gradle-dists` | `<tools>/offload/gradle/wrapper/dists` | `clear-when-idle` | 2 GB | empty |
| `gradle-jdks` | `<tools>/offload/gradle/jdks` | `clear-when-idle` | 3 GB | empty |
| `m2` | `<tools>/offload/m2/repository` | `clear-when-idle` | 5 GB | empty |
| `nuget` | `<tools>/offload/nuget/packages` | `clear-when-idle` | 5 GB | empty |
| `rod-browser` | `<work>/offload/dot-cache/rod/browser` | `entries`, spared in use | 2 GB | 1 GB |
| `rod-profiles` | `rod/user-data` in `getconf DARWIN_USER_TEMP_DIR` | `entries`, spared in use | 1 GB | 0.5 GB |
| `rod-profiles-work` | `<work>/tmp/rod/user-data` | `entries`, spared in use | 1 GB | 0.5 GB |

GB means the unit `du -sh` prints (powers of 1024).

Clearing `derived-data` removes Xcode's build products, logs and test results there, so keep a result that must last somewhere else.

## How a trim works

- **`go-build`**: copies the Go command's own trim. When the cache is over its ceiling, it removes the oldest entries first until the cache is under its trim level. It touches only files ending `-a` or `-d` inside the 256 two-digit hex folders; `README`, `trim.txt` and anything else is never touched. It never calls `go clean -cache`. Go refreshes an entry's modification time on use at most once an hour, so the 2-hour minimum age (Go's 1-hour margin plus the promised hour) leaves any entry used in the last hour alone. `golangci-lint` uses the same cache layout.
- **`files`** and **`entries`**: delete the oldest whole files or whole child folders first until the cache is under its trim level. Nothing written or changed in the last hour is deleted; dot-prefixed state folders are left alone. Other caches may keep an index pointing at a deleted entry: their tool treats that as a cache miss and downloads it again. Playwright is the exception: it does not download a removed browser by itself, so run `npx playwright install` again.
- Gradle, Maven and NuGet keep settings, some with credentials, beside their downloads. A rule for such a tool names its download folders only, never its home folder.
- **spared in use**: go-rod's downloaded browsers (one folder per revision) and its test profiles (one folder per launch) are trimmed as `entries`, but a folder that a running process names on its command line stays, however old. The trim reads the processes with `ps` before each removal and removes nothing from the cache if it cannot. go-rod downloads a missing browser again by itself. A profile kept somewhere else with `UserDataDir` is not covered.
- **`clear-when-idle`**: clears the whole folder contents when the cache is over its ceiling, and only when none of the processes named in the catalog entry is running (`pgrep -x`). If a tool is running, the timer skips the cache and says so. It keeps the cache root folder and handles Go's read-only module folders.

The timer never waits for an idle gap for the Go build cache, and it never changes a default link. Where a default folder links to a cache's location and a cleanup has removed that folder, the timer makes the empty folder again behind the link so a later run can write there; a link that leads somewhere else is left alone. A cache's root folder stays even when empty, and so do the Go build cache's two-hex folders.

## Build folders, temporary files, Claude history and low space

Five keys in the settings file's `cache` section turn these on. Each is off when absent. `trim` applies them after the size caps, and `trim --dry-run` lists what they would delete.

- `build_unused_hours`: a folder under `BuildCache/` on either drive is deleted once its task is done or dropped, and after this many hours with no file in it written, even while the task is open. A folder is matched to a task by its name, the task's id or key, in the Infinitary app's record, which is only read. Where that record cannot be read, only the unused rule applies to build folders and the run says so. `BuildCache/home` and links are never touched.
- `temp_days`: a file or folder directly in `<work>/tmp` that has not been written for this many days is deleted. A cache from the list above that lives there, such as `node-compile-cache`, stays under its own size cap instead.
- `free_floor_gb`: while a drive has less than this free, build folders that have rested for an hour go, oldest first, except those of open tasks (any status but done or dropped), then each cache on that drive is trimmed to its "trimmed to" level (a whole-cache one is emptied) until the space is back. Where the task record cannot be read, no build folder goes this way and the run says so. A macOS notification names what was deleted (macOS may cut a long list short; `notice` prints it whole), or says that nothing more is safe to delete, which is repeated at most once a day. `notice` prints each once, for something else to pass on. On a Mac whose settings name neither drive, the floor is for the internal disk: there are no build folders to take, so [idle working copies lose their packages and build output](#idle-working-copies), then the caches on it are trimmed early.
- `claude_history_days`: a Claude Code conversation under `~/.claude/projects` (`<id>.jsonl` and the folder `<id>` beside it) is deleted once nothing in it has been written for this many days. **A deleted conversation cannot be resumed.** Each project's `memory` folder, and anything else not named as a conversation, stays. A conversation whose folder holds a video is kept whole: it is neither deleted nor moved.
- `task_temp_warn_gb`: a notification, also printed by `notice`, when one Infinitary task's temporary folder holds more than this, at most once a day for each task. It deletes nothing.

Nothing is deleted that a program has open, works in, runs from or names on its command line, nor a folder with a volume mounted inside or an attached disk image's file. If what programs hold cannot be read, nothing is deleted.

Videos (`.mp4`, `.mov`, `.m4v`, `.mkv`, `.webm`, `.avi`) are never deleted. They move to `build-videos/` or `temp-videos/` in the same drive's archive folder, which nothing empties: `offload/Archive/` on the work drive, whose top folder may be writable by an administrator only, and `Archive/` on the tools drive. Where that folder cannot be made or written, the folder holding the video stays and the run fails.

### Idle working copies

On a Mac that names no extra drive, a run under `free_floor_gb` also deletes `node_modules`, `out`, `target` and `.build` folders in the Infinitary app's working copies (`~/Library/Application Support/infinitary/work/worktrees/`). It takes the longest idle copy first and stops once the space is back. **A task resumed later installs and builds again.**

- A copy counts as idle when nothing in it has been written for 24 hours, and it is left while any program has a file open in it, works in it or names it.
- A folder goes only when git ignores it and it holds no tracked file and no new file git would list. A folder holding a `.git` of its own stays, except in `.build`, where SwiftPM clones dependencies.
- A folder in a copy that is not a git checkout stays. Videos move to `~/Archive/worktree-videos/`.

## Adding a new cache

1. Choose one location for every shell, runner and task, and make `~/.zshenv`, the runner settings and any default link name that same folder. Never split a cache across two paths.
2. Add an entry to `For` in `internal/cachetrim/catalog.go` with its path (the downloads only, never a folder that also holds settings), strategy, ceiling, trim level, minimum age or busy process names. If the tool finds its cache by itself, with no setting that names the path, give its default folder as `Default`, so `link` sets it up and `status` shows when it is not. Add it to the table above.
A cache for a Linux computer goes in `linuxCaches` in `internal/cachetrim/linux.go` instead, and in the table under [On Linux](#on-linux).
3. Run `go test ./...` (the catalog tests require a name, path, cap and valid rule for every entry, and a path on a drive when both drives are there).
4. Install `ft-axi` from the kept checkout and load the timer: `go run ./cmd/ft-axi install`, then `ft-axi cache install`. Run `ft-axi cache link --dry-run`, then `ft-axi cache link`, and check `ft-axi cache status` and `ft-axi cache trim --dry-run`.

## A Mac with no extra drive

Caches stay on its internal disk, each in its tool's standard per-user folder. No shell setting moves them, and `link` has nothing to do there. In a checkout run `go run ./cmd/ft-axi install --unsigned` (no certificate or keychain; `docs/install.md`), then `ft-axi cache install`, and use `ft-axi cache status` to see the folders. Run `install` again after an update; the timer then runs the new program.

The caches in the table above keep their rules and limits, except that `go-build` has a ceiling of 8 GB and is trimmed to 4 GB. Their folders are:

| Cache | Location without the extra drives |
|---|---|
| `go-build`, `go-mod` | `~/Library/Caches/go-build`, `~/go/pkg/mod` |
| `npm`, `npx` | `~/.npm/_cacache`, `~/.npm/_npx` |
| `homebrew`, `yarn` | `~/Library/Caches/Homebrew`, `~/Library/Caches/Yarn/v6` |
| `clang` | `clang/ModuleCache` in `getconf DARWIN_USER_CACHE_DIR` |
| `node` | `node-compile-cache` in `getconf DARWIN_USER_TEMP_DIR` |
| `pnpm` | `~/Library/pnpm/store` |
| `golangci-lint`, `playwright`, `remotion`, `swiftpm` | their folders under `~/Library/Caches` (`swiftpm` is `org.swift.swiftpm`) |
| `cargo` | `~/.cargo/registry` |
| `gradle`, `gradle-dists`, `gradle-jdks` | `~/.gradle/caches`, `~/.gradle/wrapper/dists`, `~/.gradle/jdks` |
| `m2`, `nuget` | `~/.m2/repository`, `~/.nuget/packages` |
| `pip` | `~/Library/Caches/pip` |
| `uv` | `~/.cache/uv` |
| `cocoapods` | `~/Library/Caches/CocoaPods` |
| `derived-data` | `~/Library/Developer/Xcode/DerivedData` |
| `rod-browser` | `~/.cache/rod/browser` |
| `rod-profiles` | `rod/user-data` in `getconf DARWIN_USER_TEMP_DIR` |

A cache created on such a Mac in another folder is added to the catalog the same way.

## On Linux

One shared root, `/var/cache/fm-cache`, holds each cache once. `setup` moves what each named account already holds into it and links the account's default folder there, so every shell, service and job reaches it with no environment setting and no restart. Running services cannot be given a new group without restarting, so each account is given access by ACL (`apt-get install acl`). Docker's build cache is already one per computer: the timer keeps it under its cap with `docker builder prune`, which touches no image, container or volume, and needs no daemon restart.

Everyone who shares a cache can change what the others run from it. Share only between accounts that already trust each other, such as root and an account with `sudo`. Any other account is kept apart: its caches stay in its own folders, under the same caps, trimmed by that account.

| Cache | Folder under `/var/cache/fm-cache` | Linked from, under each home | Rule | Ceiling | Trimmed to |
|---|---|---|---|---|---|
| `npm` | `npm/_cacache` | `.npm/_cacache` | `files` | 2 GB | 1.5 GB |
| `npx` | `npm/_npx` | `.npm/_npx` | `entries` | 1 GB | 0.5 GB |
| `bun` | `bun` | `.bun/install/cache` | `entries` | 1 GB | 0.75 GB |
| `yarn` | `yarn/v6` | `.cache/yarn/v6` | `entries` | 1 GB | 0.5 GB |
| `uv` | `uv` | `.cache/uv`, `.hermes/cache/uv` | `clear-when-idle` | 2 GB | empty |
| `pip` | `pip` | `.cache/pip` | `files` | 1 GB | 0.5 GB |
| `cargo` | `cargo-registry` | `.cargo/registry` | `clear-when-idle` | 1 GB | empty |
| `huggingface` | `huggingface/hub` | `.cache/huggingface/hub` | `entries` (a model whole) | 8 GB | 6 GB |
| `huggingface-xet` | `huggingface/xet` | `.cache/huggingface/xet` | `clear-when-idle` | 2 GB | empty |
| `go-build` | `go-build` | `.cache/go-build` | `go-build` | 2 GB | 1 GB |
| `go-mod` | `go-mod` | `go/pkg/mod` | `clear-when-idle` | 2 GB | empty |
| `gradle` | `gradle/caches` | `.gradle/caches` | `clear-when-idle` | 2 GB | empty |
| `m2` | `m2/repository` | `.m2/repository` | `clear-when-idle` | 1 GB | empty |
| `docker-build` | Docker's own | | `docker-build` | 4 GB | 3 GB |

A tool told to cache elsewhere, by `HF_HOME`, `CARGO_HOME`, `npm_config_cache` or the like, is not covered by the links. A CI runner's tool cache (`_work/_tool`) is the runner's own and is not covered either.

### Set up a Linux computer

It needs no Go: build on a Mac and copy the one program over.

```
GOOS=linux GOARCH=arm64 go build -o ft-axi ./cmd/ft-axi      # in a checkout
scp ft-axi <computer>:/tmp/ft-axi
# then on that computer:
sudo install -m 755 /tmp/ft-axi /usr/local/bin/ft-axi
sudo apt-get install -y acl
sudo ft-axi cache setup --users root,<user> --dry-run         # what would move
sudo ft-axi cache setup --users root,<user>
sudo ft-axi cache install [--apart <user>=<home>]
ft-axi cache status
```

`setup` skips a cache whose tool is running and says so; run it again later. Where two accounts hold the same file, the newer copy is kept. A link a tool wrote inside its cache by the old folder's full path, as bun does, is pointed at the shared folder. Running `setup` again changes nothing already linked, and it is how an account is added.
