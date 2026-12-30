# Flow credit balance

`ft-axi flow record` keeps the Google Flow credit balance seen for one account, with the time seen, in `~/.local/state/ft-axi/flow-credits.json` on that Mac. It opens no browser and costs nothing.

```sh
ft-axi flow record <account> --daily N --monthly N --billing-day N
ft-axi flow
```

**Whoever has Flow open for work records the balance; make no visit only to read it.** `--billing-day` is needed the first time for an account. Run `ft-axi flow` to show what is recorded.

A video walk of Google Flow uses its credits; see [A walk video with Google Flow](flow-walk.md).
