package ftinstall

// Intent, from the approved plan's signed-install part: one certificate made
// once per Mac, every install signed with it so macOS keeps its permissions,
// and nothing installed when the identity would change with each build or would
// differ from the signed program already there.
//
// `security`, `openssl`, `codesign` and `launchctl` are the stand-ins of
// internal/standin under a scratch HOME, so no keychain is touched. `go` is real
// and builds a small program in place of ft-axi.

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/reload"
	"github.com/kayis-rahman/ft-axi/internal/standin"
)

const (
	hash             = standin.Hash
	adHocRequirement = standin.AdHocRequirement
)

func TestMain(m *testing.M) { standin.Main(m) }

type mac struct {
	home, source, state string
}

// scratch makes a HOME, an ft-axi checkout and the stand-ins, and works in
// the checkout.
func scratch(t *testing.T) mac {
	t.Helper()
	cache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := mac{home: filepath.Join(root, "home"), source: filepath.Join(root, "ft-axi"), state: filepath.Join(root, "state")}
	standIns := filepath.Join(root, "stand-ins")
	for _, dir := range []string{m.home, m.state, filepath.Join(m.source, "cmd", "ft-axi")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	standin.Install(t, standIns)
	write(t, filepath.Join(m.source, "go.mod"), "module github.com/kayis-rahman/ft-axi\n\ngo 1.24.0\n")
	write(t, filepath.Join(m.source, "cmd", "ft-axi", "main.go"), "package main\n\nfunc main() { println(\"new build\") }\n")
	t.Setenv("HOME", m.home)
	t.Setenv("STANDIN", m.state)
	t.Setenv("PATH", standIns+string(os.PathListSeparator)+filepath.Dir(goTool))
	t.Setenv("GOCACHE", strings.TrimSpace(string(cache)))
	t.Setenv("GOTOOLCHAIN", "local")
	t.Chdir(m.source)
	return m
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (m mac) installed() string { return filepath.Join(m.home, ".local", "bin", "ft-axi") }

func (m mac) calls(t *testing.T) []string {
	t.Helper()
	return standin.Calls(t, m.state)
}

func (m mac) ran(t *testing.T, start string) []string {
	t.Helper()
	return slices.DeleteFunc(m.calls(t), func(call string) bool { return !strings.HasPrefix(call, start) })
}

func ftInstall(args ...string) (string, int) {
	var out bytes.Buffer
	code := run(context.Background(), args, []string{"fm-sim", "fm-guard"}, &out)
	return out.String(), code
}

func TestTheCertificateIsMadeOnce(t *testing.T) {
	m := scratch(t)
	out, code := ftInstall("--create-certificate")
	if code != 0 || !strings.HasPrefix(out, `certificate: "created \"fleet-tools local signing\"`) {
		t.Fatalf("exit %d: %s", code, out)
	}
	keychain := filepath.Join(m.home, "Library", "Keychains", "login.keychain-db")
	imports := m.ran(t, "security import")
	if len(imports) != 2 || !strings.HasSuffix(imports[0], "/key.pem -k "+keychain+" -T /usr/bin/codesign\n") ||
		!strings.HasSuffix(imports[1], "/cert.pem -k "+keychain+"\n") {
		t.Errorf("imports: %q", imports)
	}
	left, err := os.ReadFile(filepath.Join(m.state, "key"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(string(left)); !os.IsNotExist(err) {
		t.Errorf("the private key file is still there: %v", err)
	}
	out, code = ftInstall("--create-certificate")
	if code != 0 || !strings.Contains(out, "already exists; nothing changed") {
		t.Errorf("second run exited %d: %s", code, out)
	}
	if made := m.ran(t, "openssl"); len(made) != 1 {
		t.Errorf("openssl ran %d times", len(made))
	}
}

// A certificate the tool cannot use or cannot look for must not lead to a second
// one, which would be a second identity.
func TestNoSecondCertificate(t *testing.T) {
	for state, want := range map[string]string{
		"certificate": "without its private key",
		"locked":      "User interaction is not allowed",
	} {
		t.Run(state, func(t *testing.T) {
			m := scratch(t)
			write(t, filepath.Join(m.state, state), "")
			out, code := ftInstall("--create-certificate")
			if code != 1 || !strings.Contains(out, want) {
				t.Errorf("exit %d: %s", code, out)
			}
			if made := append(m.ran(t, "openssl"), m.ran(t, "security import")...); len(made) != 0 {
				t.Errorf("made %q", made)
			}
		})
	}
}

func TestInstallSignsMovesAndLinks(t *testing.T) {
	m := scratch(t)
	write(t, filepath.Join(m.state, "key"), "")
	write(t, filepath.Join(m.state, "certificate"), "")
	write(t, m.installed(), "earlier build")
	// Programs earlier builds left under old names.
	write(t, filepath.Join(filepath.Dir(m.installed()), "fm-guard"), "earlier build")
	write(t, filepath.Join(m.source, "bin", "fm-sim"), "earlier build")
	// An earlier ft-axi install linked the retired colabjobs name to ft-axi.
	if err := os.Symlink("ft-axi", filepath.Join(filepath.Dir(m.installed()), "colabjobs")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(m.installed(), filepath.Join(m.source, "bin", "colabjobs")); err != nil {
		t.Fatal(err)
	}

	out, code := ftInstall()
	want := `identity: "identifier \"com.kayisrahman.ft-axi\" and certificate leaf = H\"` + strings.ToLower(hash) + `\""`
	if code != 0 || !strings.Contains(out, want) {
		t.Fatalf("exit %d: %s", code, out)
	}
	signed := m.ran(t, "codesign --force")
	if len(signed) != 1 || !strings.HasPrefix(signed[0], "codesign --force --sign "+hash+" --identifier com.kayisrahman.ft-axi ") {
		t.Errorf("signed with %q", signed)
	}
	// What was signed is what was verified, in the installed program's folder.
	staged := signed[0][strings.Index(signed[0], "com.kayisrahman.ft-axi ")+len("com.kayisrahman.ft-axi "):]
	if filepath.Dir(staged) != filepath.Dir(m.installed()) || !slices.Contains(m.calls(t), "codesign -d -r- "+staged) {
		t.Errorf("signed %q: %q", staged, m.calls(t))
	}
	if built, err := exec.Command(m.installed()).CombinedOutput(); err != nil || string(built) != "new build\n" {
		t.Errorf("installed program printed %q, %v", built, err)
	}
	for _, dir := range []string{filepath.Dir(m.installed()), filepath.Join(m.source, "bin")} {
		for _, name := range []string{"fm-sim", "fm-guard"} {
			if to, err := filepath.EvalSymlinks(filepath.Join(dir, name)); to != m.installed() {
				t.Errorf("%s/%s leads to %q, %v", dir, name, to, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(dir, "colabjobs")); !os.IsNotExist(err) {
			t.Errorf("%s/colabjobs was not removed: %v", dir, err)
		}
	}
	m.leftNothingStaged(t)
}

// The ask of the update timer's way back: the program an install replaces is
// kept, and can be put back.
func TestAnInstallKeepsTheProgramItReplaced(t *testing.T) {
	m := scratch(t)
	write(t, filepath.Join(m.state, "key"), "")
	write(t, filepath.Join(m.state, "certificate"), "")
	write(t, m.installed(), "the earlier build")
	write(t, filepath.Join(m.state, "installed"), standin.SignedRequirement(hash))
	if out, code := ftInstall(); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var out bytes.Buffer
	if err := SwitchBack(context.Background(), m.source, []string{"fm-sim"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{m.installed(), filepath.Join(filepath.Dir(m.installed()), "fm-sim")} {
		if got, err := os.ReadFile(name); err != nil || string(got) != "the earlier build" {
			t.Errorf("%s holds %q, %v", name, got, err)
		}
	}
}

func (m mac) leftNothingStaged(t *testing.T) {
	t.Helper()
	if staged, err := filepath.Glob(filepath.Join(filepath.Dir(m.installed()), ".ft-axi.new-*")); err != nil || len(staged) != 0 {
		t.Errorf("left %q, %v", staged, err)
	}
}

func TestARefusedInstallChangesNothing(t *testing.T) {
	for _, c := range []struct {
		name  string
		state []string
		want  string
	}{
		{"no certificate", nil, "no signing certificate"},
		{"identity names the build", []string{"key", "certificate", "cdhash"}, "changes with each build"},
		{"two certificates", []string{"key", "certificate", "second"}, "2 certificates"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			for _, file := range c.state {
				write(t, filepath.Join(m.state, file), "")
			}
			write(t, m.installed(), "earlier build")
			out, code := ftInstall()
			if code != 1 || !strings.Contains(out, c.want) {
				t.Errorf("exit %d: %s", code, out)
			}
			if got, err := os.ReadFile(m.installed()); string(got) != "earlier build" {
				t.Errorf("installed program is %q, %v", got, err)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(m.installed()), "fm-sim")); !os.IsNotExist(err) {
				t.Errorf("fm-sim was linked: %v", err)
			}
			m.leftNothingStaged(t)
		})
	}
}

func TestOnlyUnsignedInstallsAdHoc(t *testing.T) {
	m := scratch(t)
	out, code := ftInstall("--unsigned")
	if code != 0 || !strings.Contains(out, `identity: "ad hoc`) {
		t.Fatalf("exit %d: %s", code, out)
	}
	if signed := m.ran(t, "codesign"); len(signed) != 1 || !strings.HasPrefix(signed[0], "codesign --force --sign - ") {
		t.Errorf("signed with %q", signed)
	}
	if keychain := m.ran(t, "security"); len(keychain) != 0 {
		t.Errorf("read the keychain: %q", keychain)
	}
}

func TestUnknownArgumentsDoNothing(t *testing.T) {
	m := scratch(t)
	for _, args := range [][]string{{"--dry-run"}, {"--unsigned", "--create-certificate"}, {"create-certificate"}} {
		if out, code := ftInstall(args...); code != 2 {
			t.Errorf("%v exited %d: %s", args, code, out)
		}
	}
	if calls := m.calls(t); len(calls) != 0 {
		t.Errorf("ran %q", calls)
	}
}

// Intent: ft-axi install refuses to replace a signed install with a different
// identity, which would lose the permissions macOS keeps against it.
func TestASignedInstallKeepsItsIdentity(t *testing.T) {
	other := strings.Repeat("B", 40)
	for _, c := range []struct {
		name      string
		installed string
		args      []string
		replaced  bool
	}{
		{"same identity", standin.SignedRequirement(hash), nil, true},
		{"another certificate", standin.SignedRequirement(other), nil, false},
		{"unsigned over signed", standin.SignedRequirement(hash), []string{"--unsigned"}, false},
		{"ad hoc before", adHocRequirement, nil, true},
		{"ad hoc before, unsigned", adHocRequirement, []string{"--unsigned"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			write(t, filepath.Join(m.state, "key"), "")
			write(t, filepath.Join(m.state, "certificate"), "")
			write(t, filepath.Join(m.state, "installed"), c.installed)
			write(t, filepath.Join(m.source, "fleet", "settings.json"), `{"cache":{}}`)
			write(t, m.installed(), "earlier build")
			out, code := ftInstall(c.args...)
			got, err := os.ReadFile(m.installed())
			if err != nil {
				t.Fatal(err)
			}
			if replaced := string(got) != "earlier build"; replaced != c.replaced || (code == 0) != c.replaced {
				t.Errorf("replaced %v, exit %d: %s", replaced, code, out)
			}
			if !c.replaced {
				if !strings.Contains(out, "nothing installed") {
					t.Errorf("no reason: %s", out)
				}
				if _, err := os.Stat(m.settings()); !os.IsNotExist(err) {
					t.Errorf("a refused install wrote settings: %v", err)
				}
			}
			m.leftNothingStaged(t)
		})
	}
}

func (m mac) settings() string { return filepath.Join(m.home, ".config", "ft-axi", "settings.json") }

// Intent: each Mac gets its settings from today's values, so that it behaves as
// before; a file already there is its owner's and is not changed.
func TestInstallWritesAMissingSettingsFile(t *testing.T) {
	for _, c := range []struct {
		name, checkout, before, after, said string
	}{
		{"written", `{"cache":{"work_drive":"/Volumes/work"}}`, "", `{"cache":{"work_drive":"/Volumes/work"}}`, "settings: written to ~/"},
		{"kept", `{"cache":{"work_drive":"/Volumes/work"}}`, `{"cache":{}}`, `{"cache":{}}`, "settings: kept ~/"},
		{"none in the checkout", "", "", "", "settings: \"none: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			if c.checkout != "" {
				write(t, filepath.Join(m.source, "fleet", "settings.json"), c.checkout)
			}
			if c.before != "" {
				write(t, m.settings(), c.before)
			}
			out, code := ftInstall("--unsigned")
			if code != 0 || !strings.Contains(out, c.said) {
				t.Errorf("exit %d: %s", code, out)
			}
			got, err := os.ReadFile(m.settings())
			if c.after == "" {
				if !os.IsNotExist(err) {
					t.Errorf("wrote %q, %v", got, err)
				}
			} else if string(got) != c.after {
				t.Errorf("settings are %q, %v", got, err)
			}
		})
	}
}

// Intent: the same values must not be lost to a new program that cannot read
// them, so an unreadable seed installs nothing.
func TestAnUnreadableSeedInstallsNothing(t *testing.T) {
	m := scratch(t)
	write(t, filepath.Join(m.source, "fleet", "settings.json"), `{"gaurd":{}}`)
	write(t, m.installed(), "earlier build")
	out, code := ftInstall("--unsigned")
	if code != 1 || !strings.Contains(out, "gaurd") {
		t.Errorf("exit %d: %s", code, out)
	}
	if got, err := os.ReadFile(m.installed()); string(got) != "earlier build" {
		t.Errorf("installed program is %q, %v", got, err)
	}
}

// agent writes a launch agent that starts program, and loads it.
func (m mac) agent(t *testing.T, label, program string) string {
	t.Helper()
	file := filepath.Join(m.home, "Library", "LaunchAgents", label+".plist")
	write(t, file, launchd.PlistWords(label, filepath.Join(m.home, "log"), 300, []string{program, "tick"}))
	write(t, filepath.Join(m.state, "loaded-"+label), "")
	return file
}

// Intent, the user's ask for self-installing fleet tools: every loaded launch
// timer still starts ft-axi after an install, which macOS may otherwise refuse
// for an agent loaded before the program was replaced.
func TestInstallLoadsAgainTheAgentsThatStartIt(t *testing.T) {
	m := scratch(t)
	write(t, filepath.Join(m.state, "key"), "")
	write(t, filepath.Join(m.state, "certificate"), "")
	write(t, m.installed(), "earlier build")
	old := filepath.Join(filepath.Dir(m.installed()), "fm-sim")
	if err := os.Symlink("ft-axi", old); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(m.home, "other")
	write(t, other, "another program")
	m.agent(t, "by-path", m.installed())
	m.agent(t, "by-old-name", old)
	m.agent(t, "other-program", other)
	m.agent(t, "unloaded", m.installed())
	if err := os.Remove(filepath.Join(m.state, "loaded-unloaded")); err != nil {
		t.Fatal(err)
	}
	m.agent(t, "at-work", m.installed())
	write(t, filepath.Join(m.state, "running-at-work"), "")

	out, code := ftInstall()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var loaded []string
	for _, call := range m.ran(t, "launchctl bootstrap") {
		loaded = append(loaded, strings.TrimSuffix(filepath.Base(strings.TrimSpace(call)), ".plist"))
	}
	slices.Sort(loaded)
	if !slices.Equal(loaded, []string{"by-old-name", "by-path"}) {
		t.Errorf("loaded again: %q\n%s", loaded, out)
	}
	for _, call := range m.ran(t, "launchctl bootout") {
		if strings.HasSuffix(call, "/at-work\n") {
			t.Errorf("unloaded an agent with a run under way: %q", call)
		}
	}
	pending, err := reload.Pending()
	if err != nil || len(pending) != 1 || pending[0].Label != "at-work" {
		t.Errorf("left for later: %v, %v", pending, err)
	}
}

// Intent: an agent that would not load is not forgotten, and the install says so.
func TestARefusedAgentStaysToBeLoaded(t *testing.T) {
	m := scratch(t)
	write(t, m.installed(), "earlier build")
	m.agent(t, "timer", m.installed())
	write(t, filepath.Join(m.state, "refused-timer"), "")
	out, code := ftInstall("--unsigned")
	if code != 1 || !strings.Contains(out, "did not load again") {
		t.Errorf("exit %d: %s", code, out)
	}
	if pending, err := reload.Pending(); err != nil || len(pending) != 1 {
		t.Errorf("left for later: %v, %v", pending, err)
	}
}

// Intent: two installs never replace the program and its agents at once.
func TestASecondInstallWaitsItsTurn(t *testing.T) {
	m := scratch(t)
	unlock, err := reload.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	write(t, m.installed(), "earlier build")
	out, code := ftInstall("--unsigned")
	if got, err := os.ReadFile(m.installed()); code != 1 || string(got) != "earlier build" {
		t.Errorf("exit %d, installed %q, %v: %s", code, got, err, out)
	}
}
