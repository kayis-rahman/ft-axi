# Stats

`bin/fm-stats` (also `ft-axi stats`) prints token and review figures for agent tasks. It reads only, and prints no message or log content.

```sh
bin/fm-stats tokens [--days N] [--until <time>] [--top N]
bin/fm-stats review --project KEY
```

- `tokens` prints spend by task and model, the first mate's cost by wake kind, pictures read and reports per task. `--days` (default 7), `--until` and `--top` set the window and list length.
- `review` prints a project's merged work, waits, rework and spend.

It reads through the Infinitary app's `infinitary-task-axi sql` (so run it in a task's shell) and this Mac's session logs.
