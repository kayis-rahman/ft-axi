# AXI conventions

Every `ft-axi` tool follows the [AXI](https://github.com/kunchenguid/axi) rules: results and errors are [TOON](https://github.com/toon-format/toon) on stdout, exit 0 is done, 1 failed, 2 a wrong command line with nothing done, and `--help` works on each action.

A tool run with nothing shows what this Mac holds for it, except `fm-guard`, the hook, and `ci` and `codespace`, which read what CI and GitHub hold now. `install` and `permit` are actions, so run bare they act.

`skills/ft-axi/SKILL.md` is generated. After changing a command or its summary, regenerate it:

```sh
bin/ft-axi skill > skills/ft-axi/SKILL.md
```

`go test` fails when the skill file is out of date.

## Building a working copy

```sh
go build -o bin/ ./cmd/... && bin/ft-axi link
go test ./...
```

`bin/ft-axi link` makes the old tool names in `bin/` links to the build. Do not run it in a checkout installed from: update there with `ft-axi install` instead ([Installing](install.md)).
