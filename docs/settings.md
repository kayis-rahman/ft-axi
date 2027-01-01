# Settings

`~/.config/ft-axi/settings.json` holds what differs from one owner's Mac to another's. There is one file per Mac. An unknown key is an error, so a misspelt one never turns something off in silence.

`ft-axi install` never changes a file that is there. When there is none and the checkout holds `fleet/settings.json`, install copies that one.

```json
{
  "browser": {
    "cache_dir": "/Volumes/Extra/offload",
    "profiles": {
      "work": {"port": 9301, "label": "Work", "colour": "#1A73E8", "colour_name": "blue"}
    }
  },
  "cache": {"work_drive": "/Volumes/Work", "tools_drive": "/Volumes/Extra", "build_unused_hours": 24, "temp_days": 3, "free_floor_gb": 50},
  "nightly": {
    "github_owner": "example",
    "time_zone": "Europe/London",
    "jobs": [
      {"repo": "app", "workflow": "ci.yml"},
      {"repo": "app", "workflow": "ui-tests.yml", "after": "ci.yml"}
    ]
  },
  "testlab": {
    "github_owner": "example",
    "rotation": {
      "sunday": "app", "monday": "app", "tuesday": "other", "wednesday": "app",
      "thursday": "other", "friday": "app", "saturday": "other"
    }
  },
  "chat": {
    "model": "my-model",
    "loaded_mib": 10000,
    "server_args": ["--temp", "1.0"],
    "api_owner": "chat-api",
    "builds": [
      {"min_gpu_mib": 20000, "context": 65536, "files": ["https://example.com/large.gguf"]},
      {"min_gpu_mib": 0, "context": 16384, "files": ["https://example.com/small.gguf"]}
    ]
  },
  "colab_test": {
    "first_account": "2",
    "monthly_units": 30,
    "account2_floor": 25,
    "repos": [
      {
        "repo": "example/app",
        "apt": ["libfontconfig1"],
        "tools": [{"name": "go", "url": "https://example.com/go.linux-amd64.tar.gz", "sha256": "0000000000000000000000000000000000000000000000000000000000000000"}],
        "env": {"PATH": "$TOOLS/go/go/bin:$PATH"}
      }
    ]
  },
  "stores": {
    "time_zone": "Europe/London",
    "apps": [
      {"name": "My Game", "app_store_id": "1000000001", "play_package": "com.example.game", "itch_url": "https://example.itch.io/game", "taptap_id": "1000000001"}
    ]
  },
  "guard": {
    "refuse_python": false,
    "private_names": {"list": "~/.config/ft-axi/private-names.txt", "repos": ["example/tool"]}
  },
  "backup": {"source": "~/Library/Application Support/infinitary", "drive": "/Volumes/Extra", "folder": "Backups/infinitary", "keep_days": 7, "hour": 5, "time_zone": "Europe/London"},
  "privacy": {
    "github_owner": "example",
    "site": {"repo": "site", "sources": "src/privacy/sources.json", "sync": "tools/privacysync"},
    "check": {"repo": "release-tools", "dir": "releasekit"},
    "commit_name": "Example",
    "commit_email": "1+example@users.noreply.github.com",
    "apps": [{"name": "My Game", "page": "my-game", "repo": "game"}]
  },
  "codespace": {"repo": "example/app", "budget_checked": "2026-01-02"},
  "cloud": {"repos": ["example/app"], "model": "claude-sonnet-5-6"},
  "ci": {
    "github_owner": "example",
    "repos": ["app", "other"],
    "github_minutes": 2000,
    "circleci": {"org_id": "00000000-0000-0000-0000-000000000000", "credits": 30000, "reset_day": 5}
  }
}
```

| Section | Used by | Without it |
|---|---|---|
| `browser` | `ft-axi browser`, `ft-axi permit` | the browser tool stops with an error |
| `cache` | `ft-axi cache` | the cache tool and its timer stop with an error; `{}` means the standard folders |
| `nightly` | `ft-axi timer nightly` | the timer stops with an error |
| `testlab` | `ft-axi timer testlab` | the timer stops with an error |
| `chat` | `ft-axi colab chat` and `up` | they stop with an error before anything is rented |
| `colab_test` | `ft-axi colab test`, `ft-axi test run` | `colab test` stops with an error and sends nothing; `test run` stays in the heavy-run line |
| `stores` | `ft-axi outside stores`, `ft-axi timer stores` | it stops with an error; `outside check` does not need it |
| `backup` | `ft-axi timer backup` | it stops with an error; the launch job also notifies |
| `privacy` | `ft-axi timer privacy` | the timer stops with an error |
| `guard` | `ft-axi guard`, `ft-axi names` | the Python rule and the private-name check are off |
| `codespace` | `ft-axi codespace` | it stops with an error |
| `cloud` | `ft-axi cloud` | `start`, `fetch` and `drop` stop with an error |
| `ci` | `ft-axi ci` run bare | it stops with an error; `ci why`, `ci logs` and `ci audit --repo` do not need it |

- `ft-axi health` checks only the timers whose settings section exists (`cache`, `nightly`, `privacy`, `stores`, `testlab` and `backup`); the update timer needs none. It adds no settings keys and never signs in. See [Health check](health.md).
- `browser`: each profile needs its own `port`. With a `label` it also needs a `colour`, and no two profiles share either. `cache_dir` is a folder for profile caches on another drive; while it is missing, profiles cache inside themselves.
- `cache`: `work_drive` holds `cache/`, `offload/`, `tmp/` and `Xcode/` folders, `tools_drive` holds `offload/` and `BuildCache/home/` folders. A drive that is not mounted is left out. The other five keys are off unless set; see [what they do](cache.md#build-folders-temporary-files-claude-history-and-low-space): `build_unused_hours` deletes a task's build folder under `BuildCache/`, `temp_days` empties old entries of the work drive's `tmp/`, `free_floor_gb` deletes early when a drive runs low (the internal disk where neither drive is named, idle working copies' packages and build output included), `claude_history_days` deletes old Claude Code conversations, and `task_temp_warn_gb` warns, deleting nothing, when one Infinitary task's temporary folder passes that size. A copy of ft-axi built before these keys refuses a file that has them, so install first and add them after.
- `nightly`: jobs start in the order listed. A job with `after` waits for that workflow of the same repository, or for 5:00. A job that has started is not done until its run's conclusion, and a run it starts afterwards, have been read. See [Nightly timer](nightly-timer.md).
- `testlab`: all seven days are required.
- `guard`: `refuse_python` turns on the Python rule. `private_names` turns on the [private-name check](private-names.md): `list` is the file of names (a whole path or `~/…`) and `repos` the public repositories, by `owner/name`. An older build refuses a file that has `private_names`, so install first.
- `backup`: every key is required. An older build refuses a file that has this section, so install first. See [backup timer](backup-timer.md).
- `privacy`: `github_owner` owns every repository named here. `site.sources` is the site's record of each text's blob, `site.sync` the folder of its sync tool, and `check` where the `privacy live` program is. Each app has a `name` for notices, a `page` that is its key in the sources file and a `repo`. `commit_name` and `commit_email` sign the commits. An older build refuses a file that has this section, so install first. See [Privacy timer](privacy-timer.md).
- `codespace`: `repo` is the `owner/name` whose codespace is kept. `budget_checked` is the day someone saw the account's $0 Codespaces budget that stops usage; `create` refuses without it. See [codespace](codespace.md). An older build refuses a file that has this section, so install first.
- `cloud`: `repos` are the `owner/name` a cloud session may be started for, each connected to Claude by its owner. `model`, `max_sessions` (2) and `keep_percent` (20) may be left out. See [Claude cloud sessions](cloud.md). An older build refuses a file that has this section, so install first.
- `ci`: `github_owner` and `repos` are required; `other_runners` are labels of self-hosted runners `ci audit` asks no size label of. See [CI checks](ci.md) for the rest; an older build refuses a file that has this section, so install first.
- `chat`: `files` are one build's downloads, a split model's first part first. The build with the highest `min_gpu_mib` the GPU reaches is used; one build must have `0`. `loaded_mib` is graphics memory the smallest build fills, used to tell that the model is on the GPU.
- `colab_test`: `repos` are the only repositories whose files `colab test` and `test run` may send, by the `owner/name` of their `origin` on GitHub. `first_account` (`"1"` or `"2"`) is asked first, `monthly_units` caps a calendar month and `account2_floor` is the balance left on the second account. Each tool is a `.zip` or tar archive unpacked into `$TOOLS/<name>` once per runtime after its `sha256` or `sha512` is checked; `apt` names Ubuntu packages; `env` values may name `$TOOLS` and `$PATH`. An older build refuses a file with this section, so install first.
- `stores`: apps are listed in this order. Each needs a `name` and at least one of `app_store_id` (read with `asc` and its stored API key), `play_package`, `itch_url` and `taptap_id` (read from the public page). `time_zone` is whose 7:00 the [stores timer](stores-timer.md) is due at; only the timer needs it. `play_key_file` is a Google service account key file (a whole path or `~/…`, readable by its owner only) and `play_reports_bucket` the developer account's report bucket, such as `pubsite_…`; see [Google Play with a key](stores-timer.md#google-play-with-a-key). `our_testers` is a list of addresses that count as ours, beside internal testers, in the [TestFlight tester count](stores-timer.md#numbers). The key settings and `our_testers` belong to one Mac's file, and an older build refuses a file that has them, so install first.
