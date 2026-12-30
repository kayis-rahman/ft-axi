# Backup timer

`ft-axi timer backup` copies the Infinitary app's record to another drive once a day and checks the copy. The [settings file](settings.md) says from where, to which drive, at what hour and how many days to keep.

```json
"backup": {"source": "~/Library/Application Support/infinitary", "drive": "/Volumes/Extra", "folder": "Backups/infinitary", "keep_days": 7, "hour": 5, "time_zone": "Europe/London"}
```

| Key | What it is |
|---|---|
| `source` | the app's data folder, a whole path or one under `~/` |
| `drive` | the mount point of the drive that takes the copies |
| `folder` | where they go within that drive |
| `keep_days` | how many days' copies are kept |
| `hour`, `time_zone` | the clock hour the day's copy is due at |

## Commands

- `plan`: say when the copy is due, from where and to where.
- `run`: make today's copy now. One already made today is replaced once the new one passes.
- `tick [--dry-run]`: from the set hour, make today's copy unless it is made. `--dry-run` writes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.backup-timer`, which runs `tick` every five minutes and logs to `~/Library/Logs/ft-backup-timer.log`. `plist` prints it. Install from a kept checkout or the [signed install](install.md), never a task worktree.

The launch job needs macOS's Removable Volumes permission for an external drive: run `ft-axi permit --volume <drive>` once, with a person at the screen.

## What is copied

| Copied | How |
|---|---|
| `firstmate.db`, `knowledge/knowledge.db` | through SQLite's backup, while the app may be writing |
| `attachments`, `saved-card-files` | file by file; links are left out |

Nothing else in the data folder is read, so secrets, sign-ins and working folders stay where they are. A restore brings back the history, not the secrets.

A day's folder, such as `Backups/infinitary/2026-01-31`, holds these and `manifest.json`, the row count of each table and the number and size of the files.

## Checks

- Each database's row counts and its copy are read from one SQLite read transaction, so they show the same moment.
- The stored copy must then pass `PRAGMA integrity_check` and hold exactly those row counts.
- The day is built in a `.tmp-` folder and takes its date's name only after every check. Only then are the days past `keep_days` dropped, oldest first. Days are counted as copies, so failed days never leave fewer. Other names in the folder are left alone.
- The check does not start the app from the copy.

## Failures

A failed copy or check, unusable settings or a drive that is not mounted raises a macOS notification and exits 1. The launch job tries again an hour later and notifies once a day; `run` notifies each time. Nothing is ever written on the disk that holds the record: `drive` must be a mounted drive other than that one.

The copies are not encrypted by this tool, and a drive mounted `noowners` lets every account on the Mac read them. [Cache trimming](cache.md) has no rule that reaches a `Backups` folder.

## Restore

Quit the app, keep its current data folder aside, and copy a day's databases and folders back into it, removing any `-wal` and `-shm` files left beside the databases first.
