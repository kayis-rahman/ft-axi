# The fm-guard hook

`fm-guard` is a `PreToolUse` hook for `Bash` calls. It refuses any single `sleep` of 2 minutes or more, and any `asc` call that could sign in to Apple unasked. Where the settings file sets `guard.refuse_python`, it also refuses Python that would be kept; where it sets `guard.private_names`, it checks a push for private names ([Private-name check](private-names.md)).

## What it sees

- **Sleeps:** any single `sleep` of 2 minutes or more is refused. It does not add up repeated short sleeps. A background call (`run_in_background`) may sleep, so a retry loop can run there. Pi and Antigravity crews send no such field, so their long sleeps are all refused.
- **`asc`:** every `asc` call must carry `ASC_WEB_NO_AUTO_LOGIN=1` (as `ASC_WEB_NO_AUTO_LOGIN=1 asc …`, or exported earlier in the same call), which keeps `asc` on its cached web session instead of signing in again with the saved password. `asc web auth login` and `asc cloudkit console login` sign in even with it set, so they are refused outright: ask the account's owner, who runs them in their own terminal. Only the command line is read, so `asc` started by a program, a script or `ssh` is not seen.
- **Python kept in a project:** a throwaway Python script is allowed: code passed inline with `-c` or on stdin, or a script whose resolved path is outside every git repository, such as one in the task's temporary folder or `BuildCache`. Python kept in a project is refused: a script inside a git repository (resolved from the hook's `cwd`, any leading `cd` in the same call, and symlinks), a module run with `-m`, or a `.py` file run from inside a repository.
- **Unreadable calls:** a directory or path the guard cannot read, such as one holding a shell variable, and anything else it cannot read - a line that does not parse, a program named only at run time, a heredoc or `ssh` command - is let through.
- **Private names:** before `git push` to a listed public repository, it runs the same check as `ft-axi names check` ([Private-name check](private-names.md)).

## Installing it

Install it on the search path with `ft-axi install` (`--unsigned` on a Mac with no timers or work drive; [Installing](install.md)) on every computer that runs crewmates, since a computer without it lets every call run with no sign. Use the hook command `fm-guard 2>/dev/null || true`, never a path to the program.

In the Infinitary app this goes under Settings, General, Hooks (Add a hook, before a call, matcher `Bash`): crews do not load Claude Code's own settings, and the Hooks setting will not run a file over 1 MiB named by path. A person turns it on; ask before adding it to any user-wide settings.
