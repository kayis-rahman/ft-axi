# Stores timer

`ft-axi timer stores` (`bin/fm-stores-timer`) saves, once a day from 7:00 in the time zone the [settings file](settings.md) names, what each store says about your apps. A panel or another program reads the file. Nothing is submitted, published or replied to.

## Commands

- `plan`: say when the read is due and where the snapshot is.
- `tick [--dry-run]`: from 7:00, save the snapshot unless one was saved since then. `--dry-run` reads and writes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.stores-timer`, which runs `tick` every five minutes and logs to `~/Library/Logs/fm-stores-timer.log`. `plist` prints it. Install from a kept checkout or the [signed install](install.md), never a task worktree.

`ft-axi outside stores --save` reads the same things right away, for a Refresh button. It waits for a read that is running.

## What is read

| Store | Status | Also read |
|---|---|---|
| App Store | Apple's version state, by `asc` with its API key | customer reviews, TestFlight feedback and crashes (API key); the messages of the latest App Review submission (Apple web session) |
| Google Play | public or not, from the public page | nothing: reviews and track states need a key |
| itch.io | public or not | comments on the first page of the game page, newest first |
| TapTap | public or not | the reviews the public review page publishes |

The App Review messages use only the Apple web session `asc` has cached, asked about first with `asc web auth status`. Every `asc` command runs with `ASC_WEB_NO_AUTO_LOGIN=1`, so nothing ever signs in. When the session has ended, the messages last read stay, marked `stale` with the time they were read, until the account's owner runs `asc web auth login`.

While App Review has open issues, the App Store status says whose turn it is: `reply owed` when the newest message of a thread is Apple's, `waiting on Apple` when it is yours, as in `REJECTED, reply owed`. Without the messages the status stays plain.

## The snapshot

`~/Library/Application Support/fm-stores/`, every file readable by its owner only:

- `snapshot.json`: the latest read.
- `history/YYYY-MM-DD.json`: the last read of each day.
- `seen.json`: when each item was first read.

```json
{
  "saved_at": "2026-01-01T07:00:00Z",
  "stores": [
    {
      "app": "My Game", "store": "App Store", "status": "REJECTED, reply owed", "turn": "reply owed",
      "detail": "version 1.0, submission UNRESOLVED_ISSUES", "read_at": "2026-01-01T07:00:00Z", "url": "https://apps.apple.com/app/id1000000001",
      "sources": [
        {"source": "app review", "state": "read", "read_at": "2026-01-01T07:00:00Z",
         "items": [{"id": "1", "date": "2025-12-31T10:00:00Z", "author": "Apple", "title": "2.1 Performance: App Completeness", "text": "...", "first_seen": "2026-01-01T07:00:00Z", "new": true}]}
      ]
    }
  ]
}
```

- Sources are `reviews`, `testflight feedback`, `testflight crashes`, `app review`, `comments` and, for TapTap, `reviews`. A page that is not public has no source.
- A source with `state` `unread` says why. It keeps the items of its last successful read, with `stale` true and `read_at` that read's time. A listing whose status could not be read is `unread`, never `not public`.
- An item is `new` only in the first snapshot that shows it.
- Email addresses in any text are replaced, and a tester's address is never read from the answer.

## Rules

- A day is done once a snapshot with at least one listing read was saved since 7:00. A Mac with no network yet is tried again at the next tick.
- A failed source does not repeat the day's read; the log says which failed.
- A Mac that was asleep or off reads when it is back that day.
