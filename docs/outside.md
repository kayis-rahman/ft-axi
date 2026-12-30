# Outside checks

`bin/fm-outside` (also `ft-axi outside`) checks what you wait on from others and says what changed. It reads only and costs nothing.

## Waits

```sh
bin/fm-outside check --list <file>
```

`check` reads each listed App Store review (`asc review status`) and each listed GitHub workflow's scheduled, dispatched (`workflow_dispatch`) and follow-on (`workflow_run`) runs (`gh-axi api`, so `gh-axi` must be on the search path). It prints only what changed since its last check, so an unchanged one prints nothing (`ft-axi outside check` says `0 changes` instead). `--help` shows the list format; it keeps its readings beside the list. `check` does not read Google Play.

## Store status

```sh
bin/fm-outside stores [--json]
```

`stores` takes no list and prints the status of each app in the [settings file](settings.md) on each store it is on, with when it was read:

- the App Store through `asc` with its API key and web sign-in off;
- Google Play, itch.io and TapTap only as public or not public, with no sign-in or Play key.

`ft-axi outside stores --save` reads the same things right away, for a Refresh button ([Stores timer](stores-timer.md)).
