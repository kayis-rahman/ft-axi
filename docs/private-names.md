# Private-name check

This repository is public. The check keeps your own names (apps, projects, computers, accounts) out of what you push to it. It is for the people who have such names to keep out: with no setting it does nothing, and an outside contributor needs none of it.

## Set it up on a computer

1. Install a build that has the check ([install.md](install.md)). An older build refuses a settings file that names it.
2. Write the list, one name a line. Blank lines and lines starting with `#` are skipped. Keep it in a private repository or folder of your own, never in this one.
3. Add to [the settings file](settings.md):

   ```json
   "guard": {"private_names": {"list": "~/.config/ft-axi/private-names.txt", "repos": ["example/tool"]}}
   ```

4. Have the `fm-guard` hook on for your agents (see [the fm-guard hook](guard.md)).

`ft-axi names` shows how many names the computer holds, or why the check is off or failing. Run it after setting up: a computer with no `private_names` section pushes unchecked.

## Before a push

`fm-guard` reads each shell command an agent is about to run. For a `git push` to a listed repository it searches what the push would publish, and refuses the push when:

- a listed name is in a commit the destination is not known to have: its message, author, file names or added lines, or a tag's message, or the branch name on the remote. What the destination has is read from the tracking branches of each remote that both fetches from and pushes to the address the push goes to, after git's `url.insteadOf` and `pushInsteadOf` rewrites (`https` and `ssh` forms are different addresses). With no such remote, or a push to several addresses, the whole history pushed is read. So a remote that fetches from one repository and pushes to another vouches for nothing: to skip what the other already holds, add and fetch a second remote for it;
- the list is missing, unreadable or empty;
- the same command line makes commits before pushing, or the remote or branch is a shell variable: push in a command of its own.

By hand, `ft-axi names check` does the same search on `HEAD`. It exits 1 on a finding or an unreadable list, and prints `not run` and exits 0 where the computer has no `private_names` section.

A name matches as a whole word in any case: `Marigold` matches `marigold-levels` and not `Marigolds`. A refusal gives the commit, place and line of the list, never the name.

## What it does not see

- A push by you in your own terminal, or by a script or program: run `ft-axi names check` first.
- A push from a directory the guard cannot read, such as `cd "$dir" && git push`.
- A settings file that is broken turns the hook's optional rules off; `ft-axi names` says so.
- What is already on the remote, and pull request titles, descriptions and comments.
