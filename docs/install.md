# Signed install

macOS keeps a permission such as Removable Volumes against a program's code identity. A Go build is signed ad hoc, so every new build is a new program that macOS asks about again. `ft-axi install` signs each build with one self-signed certificate and the identifier `com.kayisrahman.ft-axi`, so the identity stays the same.

**Only `ft-axi install` writes `~/.local/bin/ft-axi`.** Never build or copy to it, or to an old tool name beside it: those names are links to it, and writing through one replaces the signed program.

## Once per Mac

Run these in a kept checkout, not in a task's worktree.

1. `go run ./cmd/ft-axi install --create-certificate` creates the certificate `fleet-tools local signing` in the login keychain. **It writes to the keychain: ask the Mac's owner first.** It never makes a second certificate. If the certificate is there without its private key, it stops.
2. `go run ./cmd/ft-axi install` installs. The first signing may ask for the keychain password; choose Always Allow so later installs need no one.
3. With a person at the screen, `~/.local/bin/ft-axi permit` raises the prompt to let ft-axi use the work drive (`--volume <folder>` names another). It exits 0 only when allowed.

A permission given to earlier builds does not carry over to the first signed one. Losing the certificate (a new Mac, a wiped keychain) means a new certificate and one more prompt.

## After an update

`go run ./cmd/ft-axi install` again. It builds the checkout, signs, checks that the designated requirement names no build hash, renames the new program into place, and makes the old names in `~/.local/bin` and the checkout's `bin` links to it. When any step before the rename fails, the earlier install stays. With no certificate it stops.

It also stops when the installed program is signed and the new build would have another identity, or none (`--unsigned`), because macOS keeps permissions against the identity. To change it on purpose, remove `~/.local/bin/ft-axi` first and allow the permissions again.

A Mac with no [settings file](settings.md) gets the checkout's `fleet/settings.json`, where there is one, before the program is replaced.

In that checkout, do not run `bin/ft-axi link` afterwards: it points the names in `bin` back at the unsigned build.

## A Mac with no timers or work drive

`go run ./cmd/ft-axi install --unsigned` installs ad hoc, with no certificate and no keychain access. macOS asks again for any permission after each new build.
