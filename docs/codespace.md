# Codespace

`ft-axi codespace` keeps one GitHub codespace of one repository: a Linux machine that is started when it is wanted and stopped after.

```sh
ft-axi codespace                 # the codespace and this month's use
ft-axi codespace create          # only when there is none
ft-axi codespace start
ft-axi codespace stop
ft-axi codespace delete <name>
```

## Set up

1. Sign in: the GitHub command line needs the `codespace` and `user` scopes. The account's owner runs `gh auth refresh -h github.com -s codespace,user`. `gh-axi` must be on `PATH`; the tool reaches GitHub only through it. `user` is what lets the billing usage summary be read. Without it GitHub answers HTTP 404, and the tool names that scope.
2. On the account's billing budgets page, check there is a $0 budget for Codespaces that stops usage at the limit. Without one, GitHub may bill use beyond the free allowance.
3. Add to the [settings file](settings.md):

   ```json
   "codespace": {"repo": "owner/name", "budget_checked": "2026-01-02"}
   ```

GitHub gives no way to ask a personal account's budget, so `budget_checked` records the day someone looked. `create` refuses without it, and also when GitHub already bills codespace use in the current month.

## What it does

- `create` asks for 2 cores, a 240-minute idle timeout (GitHub's longest) and 30 days of retention, from the repository's default branch and its `.devcontainer`. It waits until the codespace is available, and fails if GitHub gave it a shorter timeout or retention. When one is already there it changes nothing.
- `start` and `stop` wait for the new state, up to ten minutes. A stopped codespace keeps its disk, which counts against the free storage. GitHub deletes it after 30 days stopped.
- `delete` takes the codespace's name. It refuses while GitHub reports uncommitted or unpushed work, or reports nothing about it. GitHub reports only the checked-out branch: push other branches, stashes and worktrees first.
- `status` shows the codespace and the account's codespace use this month, across all its repositories. Core-hours are each machine's hours times its cores.

GitHub's terms allow a codespace only the work of its own repository.
