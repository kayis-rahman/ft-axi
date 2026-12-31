# Outside checks

`bin/fm-outside` (also `ft-axi outside`) checks what you wait on from others and says what changed. It reads only and costs nothing.

## Waits

```sh
bin/fm-outside check --list <file>
```

`check` reads each listed App Store review (`asc review status`) and each listed GitHub workflow's scheduled, dispatched (`workflow_dispatch`) and follow-on (`workflow_run`) runs (`gh-axi api`, so `gh-axi` must be on the search path). It prints only what changed since its last check, so an unchanged one prints nothing (`ft-axi outside check` says `0 changes` instead). `--help` shows the list format; it keeps its readings beside the list. `check` does not read Google Play.

### GitHub allowances

A `gh-usage` wait in the list warns before the month's included Actions minutes or storage run out:

```json
{"name":"GitHub allowance","kind":"gh-usage","owner":"OWNER","minutes":2000,"storage_gb":0.5}
```

`minutes` and `storage_gb` are the plan's included amounts, from GitHub's [usage included with each plan](https://docs.github.com/en/billing/reference/product-usage-included). Each check reads this month's billing usage (months in UTC) and counts:

- the Actions minutes of private repositories, in Linux minutes of their price, as [`ft-axi ci`](ci.md) does;
- the storage of their Actions artifacts and Packages in GB-hours, against `storage_gb` held for every hour of the month. The Actions cache and Git LFS have allowances of their own and are not counted.

It says each of the two once when it passes 50% and once when it passes 80% in a month, with the repository using most, and nothing below 50%. A check that first finds an allowance past 80% says only the 80% one. It only reads. The sign-in `gh-axi` uses needs the `user` scope; without it the wait is unread, and the error says how to add it.

A build of `ft-axi` from before this kind refuses a list that has it, so [install](install.md) first.

## Store status

```sh
bin/fm-outside stores [--json]
```

`stores` takes no list and prints the status of each app in the [settings file](settings.md) on each store it is on, with when it was read:

- the App Store through `asc` with its API key and web sign-in off;
- Google Play, itch.io and TapTap only as public or not public, with no sign-in or Play key.

`ft-axi outside stores --save` reads the same things right away, for a Refresh button ([Stores timer](stores-timer.md)).

## Daily check and health

The existing daily outside-wait check is also the daily health check: it runs `ft-axi health check` and brings the same list on a card when something needs the owner. [Health check](health.md) describes what is listed. No second daily automation is added.
