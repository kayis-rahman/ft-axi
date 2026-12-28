# Release numbers and notes

`ft-axi release` gives an app's builds their version and build number, checks them before an upload and gathers release notes. It works from the app's git checkout. Except for [`set-xcode-number`](#xcode-clouds-build-number), it needs no settings, sign-in or token and asks no store. On a CI machine with Go:

```sh
go run github.com/kayis-rahman/ft-axi/cmd/ft-axi@<commit> release number
```

The app keeps a committed `VERSION` file (`MAJOR.MINOR.PATCH`) at the folder `--root` names. The checkout needs its full history and tags: a shallow one is refused (`git fetch --unshallow --tags`).

## The numbers

Every iOS and Android build of one commit gets the same pair.

- **Build number:** the commit's time in UTC as `YYMMDDHH`, such as `26122721`. It is Android's `versionCode` and Apple's `CFBundleVersion`. Two commits within one hour share a number, and a store refuses the second upload.
- **Version:** worked out from the tags that name releases, `vX.Y.Z`:
  - a commit that carries such a tag is that version;
  - otherwise the next patch after the newest one in the commit's history, or the next minor when a commit since it is breaking (`feat!:` and the like, or a `BREAKING CHANGE` footer);
  - `VERSION` instead when no release is in the history yet, or when it is higher. Raising it there is how the major version changes;
  - a version tagged on any branch, such as a hotfix's, is stepped past: the next patch after it, or the next minor for a breaking change. A commit on an older release line keeps that line's numbers.

Tags with a suffix, such as `v1.2.0-alpha.3`, name an uploaded build and do not change the version.

## Commands

- `number`: print both, the commit and which rule gave the version.
- `stamp export_presets.cfg ios/App.xcodeproj/project.pbxproj`: write both into Godot preset files and Xcode projects, every preset and target included. `--env "$GITHUB_ENV"` also adds `RELEASE_VERSION` and `RELEASE_BUILD` lines, for a build such as Gradle that reads its environment. A file it cannot stamp whole changes nothing.
- `check`: refuse the commit's build, with every reason at once, when
  - a store holds a build number that is not below it;
  - its version has a `vX.Y.Z` tag, or is not above the version a store has released;
  - a note file is not one;
  - with `--base origin/main`, the change since that branch adds no note file.

  Store figures come from `--ios-highest` and `--android-highest` (0 for a store with no build), or from the [stores timer](stores-timer.md)'s snapshot with `--stores <snapshot.json> --app <name>`. A Google Play version there may be a release name, such as `1028 (1.0.0-alpha.7)`, which counts as 1.0.0. A saved reading that failed, or is not read yet (Google Play versions), is refused until the figure is given. With none of these options no store is checked, and the answer says so.
- `notes`: gather the notes added since `--since <commit>`, by default since the last release tag. Testers' text takes the last upload's commit as `--since`. `--out <file>` writes it, such as `TestFlight/WhatToTest.en-US.txt` beside the Xcode project; `--limit 500` fits Google Play's release notes; `--public` drafts `store/release-notes/<version>.txt` and never replaces one, since public text is approved by a person.

## Xcode Cloud's build number

Xcode Cloud gives a build its own number, whatever the project says, so set that number before starting the build:

```sh
ft-axi release set-xcode-number --product-id <id>
```

It sets the product's next build number to the commit's, using [`asc`](https://github.com/rorkai/App-Store-Connect-CLI). Then start the build on the same commit, which the answer names, and give Android that commit's number with `stamp`.

- Apple offers this number only to a web session, not to an API key. The account's owner signs in with `asc web auth login`; the action never signs in (it runs `asc` with `ASC_WEB_NO_AUTO_LOGIN=1`) and fails when the session has ended. With more than one session cached, `ASC_WEB_APPLE_ID` picks the account. Changing the number needs the Admin or App Manager role.
- Apple only raises the number, so a number above the commit's is refused. That includes a second build of one commit: the first build moves the number on by one.
- A number already equal to the commit's is left as it is (`changed: false`).

## Change notes

Each change adds one file, `release-notes/changes/<name>.json`, holding either what people will notice:

```json
{"kind": "fix", "epic": "Levels", "note": "The bridge in the third world no longer drops you."}
```

or why they will notice nothing:

```json
{"none": "Only the build scripts changed."}
```

`kind` is `feature`, `improvement`, `fix` or `removal`. `epic` groups the gathered text. `note` is one plain line.
