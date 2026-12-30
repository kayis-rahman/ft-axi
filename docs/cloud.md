# Claude cloud sessions

`ft-axi cloud` sends a task's coding to a [Claude Code cloud session](https://code.claude.com/docs/en/claude-code-on-the-web). The session clones the repository from GitHub, pushes a branch of its own, and the task fetches it. It moves coding and tests off this computer. It saves no tokens: cloud sessions use the same weekly Claude allowance.

```sh
ft-axi cloud start --owner APP-12 --task-file task.md   # run inside a checkout
ft-axi cloud fetch 1a2b3c4d --owner APP-12
ft-axi cloud drop 1a2b3c4d --owner APP-12               # give up on a session
ft-axi cloud                                            # the sessions started here
```

## When to use it

- Only the task that owns the work sends it, under its own `--owner` key.
- Send Linux work that needs no secret, device or live data. Mac, Xcode, simulator and Raspberry Pi work stays on this computer.
- At most two sessions are open at once, and none starts when 20% or less of the weekly allowance is left.
- A session starts from the default branch as it is then. Bring the fetched branch up to date with the default branch again, test and review it, before its pull request. A cloud test run is not the repository's required check.

## Set up

Each step is the repository owner's to do or allow.

1. Connect the repository to Claude by installing the [Claude GitHub App](https://github.com/apps/claude) on it. **A session then sees the repository's whole history and can push to any branch**, the default branch included: GitHub's proxy refuses only branch deletions and pushes that are not branches. Use branch protection where that matters.
2. Sign in to Claude Code (`claude`) with the claude.ai account that has that GitHub connection.
3. Add to the [settings file](settings.md):

   ```json
   "cloud": {"repos": ["owner/name"], "model": "claude-sonnet-5-6"}
   ```

   `model` may be left out. `max_sessions` (2) and `keep_percent` (20) change the two limits.

List a repository only after step 1. Without the app, `claude --cloud` may upload a copy of the folder instead of cloning GitHub.

## How it works

- **Start** reads the allowance with `claude -p /usage`, fetches the default branch, and runs `claude --cloud` in a folder of its own under `~/.local/state/ft-axi/cloud/clones`. That folder's origin is github.com and no file is checked out in it, so no hook of the repository can run here. Claude Code creates a session only in a terminal, so the command gives it one and reads the session's address from the lines it prints. `CLAUDE_CODE_SANDBOXED` skips the folder trust question.
- **Following** a session is reading its branch, `claude/ft-<id>`. Claude Code documents no command that reads a cloud session's state. The session is told to end with an empty commit holding its report and a `Cloud-Done:` line; until that arrives, `fetch` says `no branch yet` or `working`.
- **Fetch** leaves the work at `origin/claude/ft-<id>` and says how many commits the default branch gained since the start and which files would conflict.
- The session's commits are authored by Claude and carry its signature lines. Re-record or squash them as the repository's own rules ask.
- **More words** to a running session: `claude -p "..." --cloud <session>`.
- The limit of two counts the sessions started on this computer. A session stops counting when `fetch` reads its report, or on `drop`, which does not stop it.
