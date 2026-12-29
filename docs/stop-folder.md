# Programs left running from a build folder

A task's builds and test copies often go in a folder of their own, such as `BuildCache/<task>` on a second drive. An agent app's task close may only end programs that hold the task's working copy or temporary folder, so a program started from the build folder stays running. A shell's own `kill` does not reach a program that detached itself. Astro's `preview` and `dev` servers detach when a coding agent starts them, and a `chrome-devtools-axi` helper runs until `stop`.

## The command

```
bin/fm-stop-folder [-n] <build folder>
```

It ends every program that works in the folder, runs from it or holds a file open in it, and their children: an end request, then a kill after five seconds. `-n` only lists. It deletes nothing (the cache timer expires build folders: [cache.md](cache.md#build-folders-temporary-files-claude-history-and-low-space)), works after the folder is deleted, and refuses `BuildCache/home`, which holds the shared caches.

One kind of program is named and left running: an app under `/Applications` or `/System` that only holds a file open there, such as the shared sign-in browser during an upload, or a video player. An app that works in the folder, or that an ended program started, is ended.

## Register it when you make the folder

```
infinitary-stops-axi add --label "programs in the build folder" '<checkout>/bin/fm-stop-folder "<folder>"'
```

The task's close then runs it. A task that does not register it leaves its programs running.

## Limits

- It does not reach a program started outside a build folder. For a browser helper, `CHROME_DEVTOOLS_AXI_IDLE_TIMEOUT_MS=1800000` makes it exit after 30 idle minutes. For an Astro server, `--ignore-lock` keeps it in the shell that started it.
- A daemon that several tasks share, if it started in the folder or holds one of its files, is ended with the rest. It starts again when next needed, but another task's build using it at that moment fails.
