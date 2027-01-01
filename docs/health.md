# Health check

`ft-axi health` is the read-only check of the fleet tools on one Mac. It reads the settings file, the launch agents, the timers' saved state and logs, and reports what needs the owner's attention. It changes nothing and never signs in.

## What it checks

For every timer whose settings section exists, it shows whether the launch agent is loaded, its last exit code, its last successful run and whether that success is behind its schedule. The update timer has no settings section and is always checked.

| Timer | Launch agent | Schedule | Last success comes from |
|---|---|---|---|
| `cache` | `com.fleet-tools.cache-trim` | hourly; late after 2 hours | the time of `~/Library/Logs/fm-cache.log` |
| `nightly` | `com.fleet-tools.nightly-timer` | daily at 4:00 in `nightly.time_zone`, due by 5:00 | the nightly state file once the timer has read every job's run, whatever its result; otherwise each job's last reading line in `~/Library/Logs/fm-nightly-timer.log`. A failed job is a nightly fault, not a late timer |
| `privacy` | `com.fleet-tools.privacy-timer` | every 15 minutes; late after 2 hours | the privacy timer's state file |
| `stores` | `com.fleet-tools.stores-timer` | daily at 7:00 in `stores.time_zone`, due by 8:00 | a saved stores snapshot with at least one listing read, else the newest such snapshot in its history, else the log |
| `testlab` | `com.fleet-tools.testlab-timer` | daily at 10:23 UTC, due by 11:23 UTC | the last `dispatched` or `already-run` line in `~/Library/Logs/fm-testlab-timer.log` |
| `update` | `com.fleet-tools.update-timer` | every 10 minutes | its last logged action or state file; only a failed install or a failed launch exit is a fault |
| `backup` | `com.fleet-tools.backup-timer` | daily at `backup.hour` in `backup.time_zone`, due by one hour after | the backup timer's state file's saved time, else its log's time |

It also reads each nightly job's result for tonight: `passed`, `skipped`, `failed`, `running`, `never`, `no_runner` or `unread`, including a run that job starts afterwards. A failed step is named with its first error message. A check no runner took (`no_runner`) is not reported as a failed test. The read only sends GET: it does not start, rerun or upload a workflow. A `failed` or `no_runner` result is a fault, once per run. The tables are `nightly_jobs` and `nightly_follows`.

It also reports:

- **Privacy pages:** a [privacy timer](privacy-timer.md) live check that still fails, and a privacy pull request that has waited a day for a merge.
- **GitHub sign-in refused:** a read-only `gh-axi api user` call answers HTTP 401 or bad credentials. It never signs in.
- **Ended Apple web session:** read only from the stores timer's saved snapshot, the way the stores timer last saved it. It never signs in. The report names the apps and says to sign in again with `asc web auth login`.
- **ft-axi crash reports since the last install:** `ft-axi-*.ips` files in `~/Library/Logs/DiagnosticReports` and its `Retired` folder newer than `~/.local/bin/ft-axi`.
- **Unread low-space notices:** entries `ft-axi cache` recorded and `ft-axi cache notice` has not printed yet. The health check leaves them unread for `cache notice`.

The Test Lab and stores timers only log today; this check is what surfaces their state.

## Commands

```sh
ft-axi health check
ft-axi health tick [--dry-run]
ft-axi health install
ft-axi health uninstall
ft-axi health plist
```

`check` prints the timer list and every finding, and exits 1 when it finds a fault. It changes nothing.

`tick` runs the same check and posts one Mac notification when a fault appears or clears. A repeat tick with the same faults posts nothing and writes nothing. `--dry-run` says what would be notified or cleared, writes no state and posts no notification; it may be spelled only `--dry-run`. The launch job runs `tick` every five minutes. Fault keys are kept in `~/.local/state/ft-axi/health.json`.

`install` loads the launchd job `com.fleet-tools.health-timer`; `uninstall` removes it; `plist` prints it without loading it. Run `ft-axi health install` on each Mac once after installing ft-axi.

## Alerts and the daily check

The alert is a Mac notification from the health timer, plus the health list printed by the existing daily outside-wait check (`ft-axi outside`, see [Outside checks](outside.md)). No second daily automation is added, and no Discord message is sent. The daily check runs `ft-axi health check` and brings the list on a card when something needs the owner.

The health check uses the existing `cache`, `nightly`, `privacy`, `stores`, `testlab` and `backup` sections; it adds no settings keys ([Settings](settings.md)).
