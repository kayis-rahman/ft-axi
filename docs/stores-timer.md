# Stores timer

`ft-axi timer stores` (`bin/fm-stores-timer`) saves, once a day from 7:00 in the time zone the [settings file](settings.md) names, what each store says about your apps and how many use them, and reads again what failed. A panel or another program reads the file. Nothing is submitted, published or replied to.

## Commands

- `plan`: say when the read is due and where the snapshot is.
- `tick [--dry-run]`: from 7:00, save the snapshot unless one was saved since then; otherwise make the [retries](#retries) that are due. `--dry-run` reads and writes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.stores-timer`, which runs `tick` every five minutes and logs to `~/Library/Logs/fm-stores-timer.log`. `plist` prints it. Install from a kept checkout or the [signed install](install.md), never a task worktree.

`ft-axi outside stores --save` reads the same things right away, for a Refresh button. It waits for a read that is running.

## What is read

| Store | Status | Also read |
|---|---|---|
| App Store | Apple's version state, by `asc` with its API key | customer reviews, TestFlight feedback and crashes (API key); the messages of the latest App Review submission (Apple web session) |
| Google Play | public or not, from the public page | with a [Play key](#google-play-with-a-key): release states and reviews; without one, nothing |
| itch.io | public or not | comments on the first page of the game page, newest first |
| TapTap | public or not | the reviews the public review page publishes |

The App Review messages use only the Apple web session `asc` has cached, asked about first with `asc web auth status`. Every `asc` command runs with `ASC_WEB_NO_AUTO_LOGIN=1`, so nothing ever signs in. When the session has ended, the messages last read stay, marked `stale` with the time they were read, until the account's owner runs `asc web auth login`. Whose turn it was stays in the status for as long as Apple's version and submission are unchanged.

## Versions

Each App Store and Google Play listing also has `versions`. **Nightly** is the newest build sent to testers, and **production** the version released to the public.

```json
"versions": {"state": "read", "read_at": "2026-01-01T07:00:00Z",
  "nightly": {"version": "1.1", "build": "42", "date": "2025-12-31T22:00:00-08:00"},
  "production": {"version": "1.0", "build": "40"}}
```

- On the App Store, nightly is the newest processed, unexpired iOS build in TestFlight, and `date` is its upload time. Production is the iOS version on sale. Both are read by `asc` with its API key.
- With `state` `read`, a missing `nightly` or `production` means the store holds none.
- With `state` `unread`, `why` says what failed, and the last reading stays, with `stale` true and `read_at` its time. It is [retried](#retries) like a source.
- On Google Play, both come from the releases [read with a key](#google-play-with-a-key), and only `PUBLISHED` ones count. Nightly is the one with the highest version code on the open, closed and internal testing tracks, and production the same on the production track. `version` is the release's name and `build` its version code; there is no `date`. A halted release that can be resumed reads as `PUBLISHED`, so it counts.
- Without a Play key, a Google Play listing's `state` is `pending`, which does not count as a failed read.
- itch.io and TapTap have no `versions`.

While App Review has open issues, the App Store status says whose turn it is: `reply owed` when the newest message of a thread is Apple's, `waiting on Apple` when it is yours, as in `REJECTED, reply owed`. Messages never read leave the status plain.

## Numbers

Each App Store listing, and each Google Play listing read with a key, also has `numbers`: counts only.

```json
"numbers": {"state": "read",
  "new_devices": {"value": 9, "from": "2025-12-01", "to": "2025-12-28", "read_at": "2026-01-01T07:00:00Z"},
  "page_visitors": {"value": 10, "from": "2025-12-01", "to": "2025-12-28", "read_at": "2026-01-01T07:00:00Z"},
  "active_devices": {"value": 6, "to": "2025-12-28", "read_at": "2026-01-01T07:00:00Z"}}
```

```json
"numbers": {"state": "read", "testers": {"ours": 1, "others": 2, "read_at": "2026-01-01T07:00:00Z"}}
```

- `new_devices` (Google Play): the daily device installs of the installs report, added up over 28 days.
- `page_visitors` (Google Play): the store listing visitors of the store performance report by country, added up over the same days.
- `active_devices` (Google Play): the devices the app is installed on, on the newest day of the installs report.
- Google writes these reports days late and leaves out a day with nothing to say. The 28 days end on the newest date in either report, so `to` says how old a number is. The reports include your own devices.
- `testers` (App Store): the TestFlight testers whose state is installed, by `asc` with its API key. `ours` are those in one of the app's internal groups or whose address is in `our_testers` in the [settings file](settings.md); `others` are the rest. A tester who joined by public link has no address, so they count as others unless they are in an internal group. No name or address is saved.
- A number the store holds nothing for is missing.
- With `state` `unread`, `why` says what failed. Each number that could not be read stays with the time it was read, and the whole of `numbers` is [retried](#retries) like a source. It changes nothing about the reviews, versions or status. When the installs reports cannot be read, `page_visitors` is kept too, since its days are not known.

## Google Play with a key

With `play_key_file` and `play_reports_bucket` in the [settings file](settings.md), each Play listing has its [versions](#versions), its [numbers](#numbers) and two more sources.

- `releases`: each release on the production, open testing (`beta`), closed testing (`alpha`) and internal tracks with its review state, such as `IN_REVIEW`, `NOT_APPROVED` or `PUBLISHED`. A release that is neither published nor a draft is also named in the status, as in `not public, alpha IN_REVIEW`, and in the listing's `pending`. While the releases cannot be read, that stays for as long as the public page answers the same. An item is new again when its state changes. Custom testing tracks are not read: listing them would need an edit, which is a write.
- `reviews`: the newest 200 reviews from the monthly reports in the account's Cloud Storage bucket, which Google writes 3 to 7 days late. They carry no reviewer name.

The key is a Google Cloud service account invited in Play Console with only the account permission "View app information and download bulk reports (read-only)", which Play pairs with "View app quality information (read-only)". Its project needs the Google Play Android Developer API and Cloud Storage. Keep the JSON file mode 600 and outside every repository. The bucket is the name in Play Console's Download reports, under "Copy Cloud Storage URI": the part after `gs://`, up to the next `/`. Nothing is written to Play: every request after the token exchange is a `GET`.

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
      "app": "My Game", "store": "App Store", "status": "REJECTED, reply owed", "turn": "reply owed", "state": "read",
      "detail": "version 1.0, submission UNRESOLVED_ISSUES", "read_at": "2026-01-01T07:00:00Z", "url": "https://apps.apple.com/app/id1000000001",
      "sources": [
        {"source": "app review", "state": "read", "read_at": "2026-01-01T07:00:00Z",
         "items": [{"id": "1", "date": "2025-12-31T10:00:00Z", "author": "Apple", "title": "2.1 Performance: App Completeness", "text": "...", "first_seen": "2026-01-01T07:00:00Z", "new": true}]}
      ]
    }
  ]
}
```

- Sources are `reviews`, `testflight feedback`, `testflight crashes`, `app review`, `comments` and, for Google Play, `releases`; TapTap and Google Play also have `reviews`. An itch.io or TapTap page that is not public has no source.
- A listing and each source have a `state`, `read` or `unread`; an unread one says `why`. A listing whose status could not be read keeps the `status`, `detail` and `read_at` of its last successful read, with `stale` true. A source keeps that read's items and `read_at` the same way. A status never read is `unread`, never `not public`.
- While a retry is to come, `retry_at` is its time and `retried` counts those made.
- An item is `new` in the read that first shows it. A retry leaves what it did not read as it was.
- Email addresses in any text are replaced, and a tester's address is never read from the answer.

## Retries

A listing status, its versions, its numbers or a source that could not be read is read again 5, 30 and 120 minutes after it failed, each on its own, and nothing else is. After the third retry it waits for the next full read, the next day's or a Refresh, which starts the three again. The times are kept in the snapshot, so they also follow a Refresh that failed, and they run before 7:00 too. When no listing's status at all could be read, the whole read is made again at every tick instead (see [rules](#rules)). A retry that comes due while the Mac sleeps runs when it wakes, and the one after it keeps its distance from that.

## Rules

- A day is done once a snapshot with at least one listing read was saved since 7:00. A Mac with no network yet is tried again at the next tick.
- A failed read does not repeat the day's read; only it is retried, and the log says which failed.
- A Mac that was asleep or off reads when it is back that day.
