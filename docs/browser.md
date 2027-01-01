# Browser profiles

`bin/fm-brave-profile` (also `ft-axi browser`) starts Brave on one kept profile under `~/.local/share/fm-browser-profiles` with its own debugging port, or reuses the one already running, and records which task opened each tab. The [settings file](settings.md) names the profiles, their ports, window labels and colours, and the drive for their caches. It costs nothing and spends no compute units.

## Let Brave run in the background

Every Mac that runs Brave for a task must let Brave run in the background. In System Settings, open General > Login Items & Extensions and switch on Brave Browser under App Background Activity. With it off, macOS loginwindow quits a headless Brave about 30 seconds after it starts: a CDP client loses its session (`CDP session detached`), or a kept-profile Brave started with `start` is simply gone. Switch it on, then start the profile again.

## Start a profile and open tabs

Open your tabs through `fm-brave-profile`, and never start a profile by hand (no `open -a`, no Brave command line of your own): only `start` puts the cache on the named drive, keeps background tabs at normal priority (`--disable-renderer-backgrounding`, so a driver's call is not starved on a busy computer) and uses the listed port. A Brave already running keeps the arguments it started with until it is quit.

Use it with your task key as `--owner`:

1. `bin/fm-brave-profile start work` prints `profile`, `state` (`started` or `reused`) and `url`. It is headless by default; `--headed` opens a window only when the profile was down. To see a running one, use `show`, below.

   A hidden Brave is started with the user agent a window sends (`Chrome`, not `HeadlessChrome`, which x.com answers with HTTP 403). It then sends empty `Sec-CH-UA` headers. If `start` warns that a hidden Brave still calls itself HeadlessChrome (one started before this, or whose version could not be read), `show` it before using X; `hide` afterwards starts it hidden again with the plain user agent.
2. Attach your CDP client to `bin/fm-brave-profile url work`, never to a port you remember: a Brave already running may answer on another one. Agents drive the tab with agent-browser, below; a script uses `chromium.connectOverCDP(url)` in playwright. The profile's sign-ins are already in it.
3. `bin/fm-brave-profile tab open work <page> --owner <key>` opens a background tab and prints its id (the CDP target id); drive that tab. With agent-browser, add `--session <key>` and it is attached to the tab for you. If your driver made the tab itself, record it with `tab add work <id> --owner <key>`.
4. `tab close <id> --owner <key>` when the step is done. `tab keep <id> --owner <key>` leaves a tab open for a person. `tab list --owner <key>` shows yours.
5. A task's tab registers `tab close-all --owner <key>` with `infinitary-stops-axi` unless the task's stop list already has it, so what is left closes when the task ends. If it prints a warning with that command instead, run it yourself before you finish.
6. `bin/fm-brave-profile status` shows which profiles are up, on which port, whether each is hidden or a window, and how many open tabs are on no list, by site (never a path or title). It changes nothing.

A script outside a task passes `--pid` with its own process id and closes its tabs itself; once that process is gone, the next `tab` command closes what it left unkept.

The keeper closes listed tabs and the popups they opened, and the strays below, never a profile's last tab (it opens a blank one first) and never a browser; only `show` and `hide` quit one, to start it again. It does not stop a raw driver from using another task's tab. The list is `~/.local/state/fm-brave-profile/tabs.json`; change it only through the command.

## Stray tabs

A tab nobody listed, such as the blank one a launch adds or one a driver opened itself, is closed by a later `tab close-all`, only in a profile that is hidden, has no other owner's unkept listed tab open and has no other program connected:

- A blank or new-tab page closes at once. The profile's only tab is left as it is.
- A website (`http` or `https`) tab closes once a `close-all` first saw it more than 24 hours ago, whatever it holds: **a half-filled page there is lost.** Brave keeps no tab's age, so the day starts at that first sight and starts again after a restart.
- Kept tabs, popups of a tab that is still open, Brave's own pages, files, and every tab in a window stay. A window that `tab close-all` hides because its task ended is cleared of strays in that same run, not the next one.

To keep a page open for a person, list it: `tab add work <id> --owner <key> --keep`.

## Show a browser to a person

Browsers stay hidden. Use only `show` and `hide` for windows: a person who asks to see that browser, a task step's own window such as a voice take, or a `start` warning that the hidden browser calls itself HeadlessChrome when you need a site that refuses it, such as X. A person's asking is their yes to restart it when nothing else is using it; a task step's window is hidden when its task ends, or at the next `tab close-all` that finds it free. A window already up before any `show`, from a person or `start --headed`, stays a person's and is never recorded for hiding.

- `bin/fm-brave-profile show work --owner <key>` restarts a hidden browser as a window with its pages back, or brings an existing window forward. The window opens on the computer running the browser. `hide work --owner <key>` restarts it hidden.
- The restart reloads every page: uploads, downloads and unsaved page state are lost, tab ids change (`tab list` shows yours) and every driver must attach again.
- It refuses, changing nothing, while another owner has an open tab or another program is connected, and names them. Tell the person who it is; add `--interrupt` only after they say to.
- A browser you showed is hidden again when your task ends (`show` registers the stop). If others are using it then, it stays a window and is hidden at a later `tab close-all` that finds it free; that same close-all closes its strays.
- Closing the window by hand closes its tabs, other tasks' included: ask for `hide` instead.

## Drive your tab with agent-browser

Use it on the kept profiles instead of `chrome-devtools-axi`: it returns much less text. This note is enough; do not load its `--help` or skills (about 10k and 6k tokens). Install 0.45.1 once per computer, no administrator needed:

```sh
npm install -g --prefix ~/.local agent-browser@0.45.1
```

Never run `upgrade` or `install`.

Name the session after your task key, which also lets `close-all` stop its background helper. `tab open` attaches it to the new tab:

```sh
id=$(bin/fm-brave-profile tab open work <page> --owner <key> --session <key>)
```

`--session` must be the `--owner` key. If the driver cannot be attached, the tab is closed again and the command fails. It runs these two, which you run yourself for a tab you already have:

```sh
agent-browser --session <key> --cdp "$(bin/fm-brave-profile url work)" --idle-timeout 30m tab "$id"
agent-browser --session <key> --pin-tab get title   # now a closed tab is an error, not a jump to another tab
```

Then, each with `--session <key>`: `open <url>`, `snapshot -i`, `click @e2`, `fill @e3 "text"`, `press Enter`, `wait --text "Saved"`, `get url`, `get text <selector>`, `screenshot "<absolute path>.png"`, `dialog accept|dismiss` (alerts are accepted on their own).

Read only what the job needs; a whole `snapshot` of a long page can be tens of thousands of characters:

- Pick by element: `get text "<selector>"` reads one element, `find nth <n> "<selector>" text` the nth match, counting from 0.
- Scope and cap a long read: `snapshot -s "<selector>"` or `get text "<selector>"`, with `--max-output 4000`. The cap cuts from the end, so scope first.
- Run fixed steps in one call: `batch --bail "open <url>" "wait <selector>" "get text <selector>"`. Wait for something only the new result has.
- A saved flow (experimental: `--capture flow` on the first command, `flow save <name>`, `flow run <name>`) is worth keeping only if a run returns the data the job needs from a public page. `verified` does not show that: one on a search page replayed a telemetry request. Delete any other (`~/.agent-browser/flows/<site>/<name>.json`).

- Always give `screenshot` an absolute path in your task's own evidence or temporary folder, in quotes, never a bare or relative file name. A relative name is saved in the folder the session's helper started in, even after a `cd`, so a session started here leaves an untracked picture that can stop this folder being brought up to date.
- Run by hand, keep the order above: `--pin-tab` on the first command opens a stray blank tab, and without it a closed tab moves you to someone else's.
- On `attach_required` (the helper exited when idle), run the `--cdp` line again. On `tab_gone`, open a new tab with the keeper.
- Never run `tab new`, `tab <another id>`, `close --all`, or anything with `--profile` or `--auto-connect`.

The session's cache: with `browser.cache_dir` set, a profile this tool launches keeps its Cache and Code Cache under it, and the launch deletes the profile's internal copies. With the drive missing it warns and caches inside the profile. Start profiles with this tool: a Brave started by hand needs the same `--disk-cache-dir`, and a symlinked Cache folder makes Brave cache nothing.

## Rules

The port listens on 127.0.0.1 only. Never read, copy or print a profile's cookies, passwords or tokens, and never sign out. Several tasks may share one running profile; touch only your own tabs, and leave Brave running (never `pkill` it; it is shared). If `start` says the profile is open with no answering debugging port, or that its port is taken by a Brave that does not hold the profile, a Brave you did not start is in the way: report it, do not kill it. This never touches Brave's own default profile or Safari.

## Labels

`bin/fm-brave-profile label [profile]` writes each profile's name and colour into its Preferences and Local State (nothing else; cookies and sign-ins stay). It skips a profile that is open in Brave, because Brave rewrites those files on exit; `start` also applies the label before launching a closed profile. Brave resets a custom avatar icon on exit, so the avatar silhouette just takes the profile colour.

Reading public pages without a window uses [Lightpanda](lightpanda.md).
