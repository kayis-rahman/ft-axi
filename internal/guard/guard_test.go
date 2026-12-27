package guard

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// Intent, from the approved goal for fm-guard: refuse sleeps of two minutes or
// more, and, where the settings file asks, kept Python runs; allow throwaway
// Python scripts outside a repository and everything the guard cannot read. A
// background call may sleep, though not run kept Python, and no command may sign
// in to an account with a saved password unasked.

// rules is a settings file that asks for the Python rule.
var rules = settings.Guard{RefusePython: true}

// Intent: the Python rule is the settings file's; without it the rest still holds.
func TestPythonRuleIsOptional(t *testing.T) {
	repo, _ := dirs(t)
	if got := Check(repo, `python3 scripts/tally.py`, false, settings.Guard{}); got != "" {
		t.Errorf("kept Python with no rule = %q, want it allowed", got)
	}
	if got := Check(repo, `sleep 600`, false, settings.Guard{}); got != sleepReason {
		t.Errorf("a long sleep with no rule = %q, want the sleep refusal", got)
	}
}

// dirs returns a directory that looks like a git working tree and a directory
// outside every repository.
func dirs(t *testing.T) (repo, outside string) {
	t.Helper()
	repo = t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return repo, t.TempDir()
}

func TestRefusesKeptPythonRuns(t *testing.T) {
	repo, _ := dirs(t)
	for _, command := range []string{
		`python3 scripts/tally.py`,
		`python3 build.py`,
		`python3 ./build.py`,
		`python3 internal/build.py`,
		`python3 -m venv .venv`,
		`python3 -m pytest`,
		`python3 -mjson.tool`,
		`python3 -W ignore build.py`,
		`python3 -Eu build.py`,
		`python3 -- build.py`,
		`./tools/make_sheet.py out.png`,
		`"$VENV/bin/python" build.py`,
		`$HOME/.venv/bin/python3 build.py`,
		`PYTHONPATH=. python3 run.py`,
		`n=$(python3 build.py); echo "$n"`,
		`env -u HOME FOO=1 python3 build.py`,
		`timeout 30 python3 build.py`,
		`sudo -u builder python3 build.py`,
		`sudo -Eu builder python3 build.py`,
		`sudo -ubuilder python3 build.py`,
		`find . -name '*.json' -exec python3 build.py {} \;`,
		`ls *.csv | xargs -n 1 python3 build.py`,
		`bash -lc "cd app && python3 gen.py"`,
		`bash -o pipefail -c "python3 gen.py | tee out"`,
		`bash -euo pipefail -c "python3 gen.py"`,
		`uv run --with requests fetch.py`,
		`uv run python build.py`,
		`infinitary-load-axi run --processors 1 --memory-mib 512 -- python3 build.py`,
		`bin/ft-axi sim run --device x -- python3 x.py`,
	} {
		if got := Check(repo, command, false, rules); got != pythonReason {
			t.Errorf("Check(repo, %q) = %q, want the Python refusal", command, got)
		}
	}
}

func TestRefusesScriptsInsideARepository(t *testing.T) {
	repo, outside := dirs(t)
	if err := os.MkdirAll(filepath.Join(repo, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tools", "gen.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(outside, "gen.py")
	if err := os.Symlink(filepath.Join(repo, "tools", "gen.py"), link); err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, check := range map[string]struct {
		cwd, command string
	}{
		"absolute path":        {outside, "python3 " + filepath.Join(repo, "tools", "gen.py")},
		"symlink into repo":    {outside, "python3 " + link},
		"relative through up":  {filepath.Join(repo, "tools"), "python3 ../tools/gen.py"},
		"worktree git file":    {worktree, "python3 build.py"},
		"cd inside repo":       {repo, "cd tools && python3 gen.py"},
		"subshell cd no leak":  {repo, "(cd /tmp && true); python3 tools/gen.py"},
		"if cd no leak":        {repo, "if true; then cd /tmp; fi; python3 tools/gen.py"},
		"cd out then back":     {repo, "cd /tmp && cd " + repo + " && python3 tools/gen.py"},
		"cd unknown then kept": {repo, "cd $BUILD && python3 " + filepath.Join(repo, "tools", "gen.py")},
		"background cd":        {repo, "cd /tmp & python3 tools/gen.py"},
	} {
		if got := Check(check.cwd, check.command, false, rules); got != pythonReason {
			t.Errorf("%s: Check(%q) = %q, want the Python refusal", name, check.command, got)
		}
	}
}

func TestAllowsThrowawayPython(t *testing.T) {
	repo, outside := dirs(t)
	oneoff := filepath.Join(outside, "oneoff.py")
	for name, check := range map[string]struct {
		cwd, command string
	}{
		"inline":                   {repo, `python -c 'print(1)'`},
		"inline attached":          {repo, `python3 -c'print(1)'`},
		"inline cluster":           {repo, `python3 -Eu -c 'print(1)'`},
		"inline with -W":           {repo, `python3 -W ignore -c 'print(1)'`},
		"inline with -X":           {repo, `python3 -Xdev -c 'print(1)'`},
		"stdin heredoc":            {repo, "python3 - <<'EOF'\nimport json\nEOF"},
		"cat pipe stdin":           {repo, "cat usage.json | python3 - <<'EOF'\nimport json\nEOF"},
		"command substitution":     {repo, `n=$(python3 -c 'print(2)'); echo "$n"`},
		"stdin dash":               {repo, "python3 -"},
		"stdin no argument":        {repo, "python3"},
		"version":                  {repo, "python3 -V"},
		"long version":             {repo, "python3 --version"},
		"help":                     {repo, "python3 -h"},
		"checked hash option":      {repo, "python3 --check-hash-based-pycs always /tmp/oneoff.py"},
		"checked hash attached":    {repo, "python3 --check-hash-based-pycs=always /tmp/oneoff.py"},
		"end of options":           {repo, "python3 -- /tmp/oneoff.py"},
		"wrapped inline":           {repo, `env -u HOME python3 -c 'print(1)'`},
		"uv inline":                {repo, `uv run python -c 'print(1)'`},
		"bash inline":              {repo, `bash -lc "python3 -c 'print(1)'"`},
		"cd temp absolute":         {repo, "cd /tmp/work && python3 oneoff.py"},
		"cd temp relative":         {repo, "cd " + outside + " && python3 oneoff.py"},
		"cd temp interpreter":      {repo, "cd " + outside + " && .venv/bin/python build.py"},
		"cd temp semicolon":        {repo, "cd " + outside + "; python3 oneoff.py"},
		"cd temp after true":       {repo, "true && cd " + outside + " && python3 oneoff.py"},
		"cd temp flags":            {repo, "cd -P " + outside + " && python3 oneoff.py"},
		"cd temp shell -c":         {repo, "cd " + outside + " && bash -c 'python3 oneoff.py'"},
		"subshell cd temp":         {repo, "(cd /tmp && python3 oneoff.py)"},
		"cd unknown variable":      {repo, "cd $BUILD && python3 finish.py"},
		"temp absolute":            {repo, "python3 /tmp/oneoff.py"},
		"temp not yet created":     {repo, "python3 /tmp/not/yet/oneoff.py"},
		"temp relative":            {outside, "python3 oneoff.py"},
		"temp direct program":      {outside, "./tools/oneoff.py arg"},
		"outside path":             {repo, "python3 " + oneoff},
		"unknown expansion":        {repo, `python3 "$TMPDIR/oneoff.py"`},
		"unreadable option":        {repo, "python3 --future build.py"},
		"string inside inline":     {repo, `python3 -c 'print("python3 kept.py")'`},
		"which python":             {repo, `$(which python3) build.py`},
		"iteration variable":       {repo, `for f in a b; do python3 "$f"; done`},
		"comment names python3":    {repo, `grep -rn "python3" docs/`},
		"commit message":           {repo, `git commit -m "drop python3 build.py"`},
		"cat a python file":        {repo, `cat scripts/tally.py`},
		"heredoc text with python": {repo, "cat > notes.md <<'EOF'\npython3 old.py\nEOF"},
	} {
		if got := Check(check.cwd, check.command, false, rules); got != "" {
			t.Errorf("%s: Check(%q) = %q, want it allowed", name, check.command, got)
		}
	}
}

func TestRefusesSleepsOfTwoMinutesOrMore(t *testing.T) {
	repo, _ := dirs(t)
	for _, command := range []string{
		`sleep 120`,
		`sleep 2m`,
		`sleep 1h && gh run view`,
		`sleep 1m 60s`,
		`/bin/sleep 600 &`,
		`ft-axi sim run -- sleep 600`,
		`sleep infinity`,
		`sleep inf`,
		`sh -c 'sleep 300; cat log'`,
		`bash -euo pipefail -c "sleep 600"`,
		`until test -f done; do sleep 180; done`,
		`nohup sleep 900 >/dev/null 2>&1 &`,
	} {
		if got := Check(repo, command, false, rules); got != sleepReason {
			t.Errorf("Check(%q) = %q, want the sleep refusal", command, got)
		}
	}
}

func TestBackgroundCallsMaySleep(t *testing.T) {
	repo, _ := dirs(t)
	loop := `until go run ./cmd/ft-axi colab usage; do sleep 300; done`
	if got := Check(repo, loop, true, rules); got != "" {
		t.Errorf("Check(%q) in the background = %q, want it allowed", loop, got)
	}
	if got := Check(repo, `python3 -c 'print(1)'`, true, rules); got != "" {
		t.Errorf("throwaway Python in the background = %q, want it allowed", got)
	}
	for _, command := range []string{
		`sleep 300; python3 retry.py`,
		`bash -c "sleep 300 && python3 retry.py"`,
	} {
		if got := Check(repo, command, true, rules); got != pythonReason {
			t.Errorf("Check(%q) in the background = %q, want the Python refusal", command, got)
		}
	}
}

func TestAllowsOtherCommands(t *testing.T) {
	repo, _ := dirs(t)
	for _, command := range []string{
		`sleep 119`,
		`sleep 1.5m`,
		`sleep 5; go test ./...`,
		`sleep "$WAIT"`,
		`sleep $((60 * 5))`,
		`eval "$STEP"`,
		`command -v python3`,
		`which python3 && ls ~/.pyenv`,
		`go run ./cmd/ft-axi guard`,
		`uv pip list`,
		`echo 'unterminated`,
		``,
	} {
		if got := Check(repo, command, false, rules); got != "" {
			t.Errorf("Check(%q) = %q, want it allowed", command, got)
		}
	}
}

func TestRefusesASCWithoutTheNoAutoLoginSwitch(t *testing.T) {
	repo, _ := dirs(t)
	for _, command := range []string{
		`asc cloudkit admin roles --container iCloud.com.example.app --environment production`,
		`asc web privacy pull --app 1`,
		`asc review status --app 1`,
		`/opt/homebrew/bin/asc --profile work versions list`,
		`ASC_WEB_NO_AUTO_LOGIN=0 asc web apps list`,
		`ASC_WEB_NO_AUTO_LOGIN= asc web apps list`,
		`ASC_WEB_NO_AUTO_LOGIN=$OFF asc builds list`,
		`ASC_WEB_NO_AUTO_LOGIN=1; asc builds list`,
		`ASC_WEB_NO_AUTO_LOGIN=1 true; asc builds list`,
		`(export ASC_WEB_NO_AUTO_LOGIN=1); asc builds list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1 & asc builds list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; unset ASC_WEB_NO_AUTO_LOGIN; asc builds list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; export -n ASC_WEB_NO_AUTO_LOGIN; asc builds list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; ASC_WEB_NO_AUTO_LOGIN=0; asc builds list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; ASC_WEB_NO_AUTO_LOGIN=0 asc builds list`,
		`env ASC_WEB_NO_AUTO_LOGIN=0 asc builds list`,
		`ASC_WEB_NO_AUTO_LOGIN=1 env -i asc builds list`,
		`ASC_WEB_NO_AUTO_LOGIN=1 env -u ASC_WEB_NO_AUTO_LOGIN asc builds list`,
		`x=$(asc builds list)`,
		`bash -lc "asc web apps list"`,
		`timeout 60 asc web apps list`,
		`echo 1 | xargs -n 1 asc builds info --build`,
		`infinitary-load-axi run --processors 1 --memory-mib 512 -- asc builds list`,
	} {
		for _, background := range []bool{false, true} {
			if got := Check(repo, command, background, rules); got != ascReason {
				t.Errorf("Check(%q, background %v) = %q, want the asc refusal", command, background, got)
			}
		}
	}
}

func TestAllowsASCThatCannotSignIn(t *testing.T) {
	repo, _ := dirs(t)
	for _, command := range []string{
		`ASC_WEB_NO_AUTO_LOGIN=1 asc cloudkit admin roles --container iCloud.com.example.app --environment production`,
		`ASC_WEB_NO_AUTO_LOGIN=true asc web apps list`,
		`ASC_WEB_NO_AUTO_LOGIN=1 asc web auth status`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; asc builds list && asc web apps list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1 && asc builds list`,
		`export "ASC_WEB_NO_AUTO_LOGIN=1"; asc builds list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; ASC_WEB_NO_AUTO_LOGIN=1; asc builds list`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; bash -c "asc builds list"`,
		`ASC_WEB_NO_AUTO_LOGIN=1 bash -c "asc builds list"`,
		`env ASC_WEB_NO_AUTO_LOGIN=1 asc builds list`,
		`env -i ASC_WEB_NO_AUTO_LOGIN=1 asc builds list`,
		`ASC_WEB_NO_AUTO_LOGIN=1 timeout 60 asc builds list`,
		`asc --help`,
		`asc web auth login --help`,
		`command -v asc && which asc`,
		`brew info asc`,
		`grep -rn "asc web auth login" docs/`,
		`git commit -m "asc web auth login"`,
	} {
		if got := Check(repo, command, false, rules); got != "" {
			t.Errorf("Check(%q) = %q, want it allowed", command, got)
		}
	}
}

// Both logins use the saved password whatever the switch says.
func TestRefusesASCSignInCommands(t *testing.T) {
	repo, _ := dirs(t)
	for _, command := range []string{
		`asc web auth login --apple-id user@example.com`,
		`ASC_WEB_NO_AUTO_LOGIN=1 asc web auth login`,
		`ASC_WEB_NO_AUTO_LOGIN=1 asc --profile work web auth login`,
		`export ASC_WEB_NO_AUTO_LOGIN=1; asc cloudkit console login`,
		`bash -c "ASC_WEB_NO_AUTO_LOGIN=1 asc web auth login"`,
	} {
		for _, background := range []bool{false, true} {
			if got := Check(repo, command, background, rules); got != ascLoginReason {
				t.Errorf("Check(%q, background %v) = %q, want the sign-in refusal", command, background, got)
			}
		}
	}
}
