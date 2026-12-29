# Battery timer

`ft-axi timer battery` plays a sound and posts a notification when a Mac on battery reaches 15%, and once more at 12%. It reads `pmset -g batt`, and sends nothing off the Mac unless you set a [report issue](#report-issue).

## Commands

- `plan`: the battery now, and what has rung since it was last charged.
- `tick [--dry-run]`: read the battery and ring if it newly reached a threshold. `--dry-run` rings and writes nothing.
- `report-test`: post one comment marked as a test to the report issue.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.battery-timer`, which runs `tick` every minute and logs what rang or failed to `~/Library/Logs/fm-battery-timer.log`. `plist` prints it. Install from a kept checkout or the [signed install](install.md), never a task worktree.

## When it rings

- Each threshold rings once per discharge. A Mac first read below both rings once.
- Plugging in the charger arms both again, and so does a rise of two percent or more that no read saw on the charger.
- The sound is played apart from the notification, so it is heard with notifications off or a Focus on. A muted or silent output stays silent.
- A sleeping Mac reads nothing; it reads again after waking.

## Report issue

To carry a warning off the Mac, write `~/.config/ft-axi/battery.json`:

```json
{"repo": "you/private-repo", "issue": 1}
```

Each warning is then also commented on that issue with `gh-axi`, using the sign-in already on the Mac. Nothing is commented unless the repository is private. A failed comment is tried again each minute while the warning still counts. macOS does not forward a Mac's notifications to an iPhone, so reaching a phone takes something that watches the issue.

The file is apart from the [settings file](settings.md) because an older ft-axi refuses a settings file with a section it does not know.

What has rung is kept in `~/.local/state/ft-axi/battery-alert.json`.
