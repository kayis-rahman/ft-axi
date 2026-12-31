# Installing

## From a fresh clone

You need macOS, Git and Go 1.24 or later. On Linux only `ft-axi cache` is supported: see [On Linux](cache.md#on-linux).

1. Clone and install. This needs no certificate, keychain access or administrator rights.

   ```sh
   git clone https://github.com/kayis-rahman/ft-axi
   cd ft-axi
   go run ./cmd/ft-axi install --unsigned
   ```

2. If `~/.local/bin` is not on your search path, add it in your shell's startup file: `export PATH="$HOME/.local/bin:$PATH"`.
3. Run `ft-axi --help` to list the areas, then `ft-axi <area> --help` for one area's actions.
4. For the areas that need them, write [your settings](settings.md). [The README](../README.md#what-each-area-needs) lists the other programs each area uses.

Nothing runs in the background until you run an `install` action of a timer or of `cache`. The health check's timer is loaded once per Mac with `ft-axi health install` ([Health check](health.md)).

**Update:** `git pull`, then install again the same way.

## Building a working copy

From a checkout that is not installed from, build and link the tool names, then test:

```sh
go build -o bin/ ./cmd/... && bin/ft-axi link
go test ./...
```

`bin/ft-axi link` points `bin`'s names at that unsigned build. In a checkout installed from, update with `install` instead, not the build-and-link line. [AXI conventions](axi.md) has the rest of the tool contract.

**Remove:** run the `uninstall` action of each timer you loaded, `ft-axi timer update uninstall` among them, and `ft-axi cache uninstall`, then delete `~/.local/bin/ft-axi` and the `fm-*` links beside it that point to it. Settings, saved data and any cache folders linked elsewhere stay.

## Signed install

macOS keeps a permission such as Removable Volumes against a program's code identity. A Go build is signed ad hoc, so every new build is a new program that macOS asks about again. `ft-axi install` signs each build with one self-signed certificate and the identifier `com.kayisrahman.ft-axi`, so the identity stays the same.

**Only `ft-axi install` writes `~/.local/bin/ft-axi`.** Never build or copy to it, or to an old tool name beside it: those names are links to it, and writing through one replaces the signed program.

### Once per Mac

Run these in a kept checkout, not in a task's worktree.

1. `go run ./cmd/ft-axi install --create-certificate` creates the certificate `fleet-tools local signing` in the login keychain. **It writes to the keychain: ask the Mac's owner first.** It never makes a second certificate. If the certificate is there without its private key, it stops.
2. `go run ./cmd/ft-axi install` installs. The first signing may ask for the keychain password; choose Always Allow so later installs need no one.
3. With a person at the screen, `~/.local/bin/ft-axi permit` raises the prompt to let ft-axi use the work drive (`--volume <folder>` names another). It exits 0 only when allowed.

A permission given to earlier builds does not carry over to the first signed one. Losing the certificate (a new Mac, a wiped keychain) means a new certificate and one more prompt.

### After an update

The [update timer](update-timer.md) does this by itself for merged `main`. By hand, `go run ./cmd/ft-axi install` again. It builds the checkout, signs, checks that the designated requirement names no build hash, keeps the program it replaces as `~/.local/bin/.ft-axi.previous`, renames the new program into place, and makes the old names in `~/.local/bin` and the checkout's `bin` links to it. When any step before the rename fails, the earlier install stays. With no certificate it stops.

An install also unloads and loads again each loaded launch agent that starts ft-axi, since macOS may refuse to start one loaded before the program was replaced. An agent with a run under way is left; the next install or the update timer loads it.

It also stops when the installed program is signed and the new build would have another identity, or none (`--unsigned`), because macOS keeps permissions against the identity. To change it on purpose, remove `~/.local/bin/ft-axi` first and allow the permissions again.

A Mac with no [settings file](settings.md) gets the checkout's `fleet/settings.json`, where there is one, before the program is replaced.

In that checkout, do not run `bin/ft-axi link` afterwards: it points the names in `bin` back at the unsigned build.

### A Mac with no timers or work drive

`go run ./cmd/ft-axi install --unsigned` installs ad hoc, with no certificate and no keychain access. macOS asks again for any permission after each new build.
