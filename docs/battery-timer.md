# Battery timer

`ft-axi timer battery` plays a sound and posts a notification when a Mac on battery reaches 15%, and once more at 12%. It reads `pmset -g batt` and sends nothing off the Mac.

## Commands

- `plan`: the battery now, and what has rung since it was last charged.
- `tick [--dry-run]`: read the battery and ring if it newly reached a threshold. `--dry-run` rings and writes nothing.
- `install` / `uninstall`: load or remove the launchd job `com.fleet-tools.battery-timer`, which runs `tick` every minute and logs what rang or failed to `~/Library/Logs/fm-battery-timer.log`. `plist` prints it. Install from a kept checkout or the [signed install](install.md), never a task worktree.

## When it rings

- Each threshold rings once per discharge. A Mac first read below both rings once.
- Plugging in the charger arms both again, and so does a rise of two percent or more that no read saw on the charger.
- The sound is played apart from the notification, so it is heard with notifications off or a Focus on. A muted or silent output stays silent.
- A sleeping Mac reads nothing; it reads again after waking.

It does not reach a phone: macOS does not forward a Mac's notifications to an iPhone.

What has rung is kept in `~/.local/state/ft-axi/battery-alert.json`.
