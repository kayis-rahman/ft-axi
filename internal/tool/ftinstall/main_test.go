package ftinstall

// Intent, from the approved plan's signed-install part: one certificate made
// once per Mac, every install signed with it so macOS keeps its permissions,
// and nothing installed when the identity would change with each build or would
// differ from the signed program already there.
//
// `security`, `openssl` and `codesign` are stand-ins (this test binary run by
// their names) under a scratch HOME, so no keychain is touched. `go` is real
// and builds a small program in place of ft-axi.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	hash = "3F2A9C0B7D5E41A6B8C2D9E0F1A2B3C4D5E6F708"
	// What `codesign -d -r-` printed for an ad hoc Go build.
	adHocRequirement = `# designated => cdhash H"6b9dc1451480af0fdbb8f812354f13f4687bcf71"`
)

func TestMain(m *testing.M) {
	switch name := filepath.Base(os.Args[0]); name {
	case "security", "openssl", "codesign":
		os.Exit(standIn(name, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// standIn keeps the keychain and the signature as files in $STANDIN.
func standIn(name string, args []string) int {
	state := os.Getenv("STANDIN")
	has := func(file string) bool {
		_, err := os.Stat(filepath.Join(state, file))
		return err == nil
	}
	put := func(file, content string) {
		if err := os.WriteFile(filepath.Join(state, file), []byte(content), 0o600); err != nil {
			panic(err)
		}
	}
	after := func(flag string) string { return args[slices.Index(args, flag)+1] }
	log, err := os.OpenFile(filepath.Join(state, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(log, name, strings.Join(args, " "))
	log.Close()
	switch {
	case name == "openssl":
		for _, flag := range []string{"-keyout", "-out"} {
			if err := os.WriteFile(after(flag), []byte("stand-in"), 0o600); err != nil {
				panic(err)
			}
		}
	case name == "security" && args[0] == "find-identity":
		if has("locked") {
			fmt.Println("security: SecKeychainCopySettings: User interaction is not allowed.")
			return 36
		}
		var identities []string
		if has("key") && has("certificate") {
			identities = append(identities, hash)
		}
		if has("second") {
			identities = append(identities, strings.Repeat("A", 40))
		}
		fmt.Printf("\nPolicy: Code Signing\n  Matching identities\n")
		for i, identity := range identities {
			fmt.Printf("  %d) %s %q (CSSMERR_TP_NOT_TRUSTED)\n", i+1, identity, certificate)
		}
		fmt.Printf("     %d identities found\n\n  Valid identities only\n     0 valid identities found\n", len(identities))
	case name == "security" && args[0] == "find-certificate":
		if !has("certificate") {
			fmt.Println("security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.")
			return 44
		}
	case name == "security" && args[0] == "import":
		if _, err := os.Stat(args[1]); err != nil {
			return 1
		}
		put(map[string]string{"key.pem": "key", "cert.pem": "certificate"}[filepath.Base(args[1])], args[1])
	case name == "codesign" && args[0] == "--force":
		put("signer", after("--sign"))
		put("identifier", after("--identifier"))
	// The installed program is described by the "installed" file; without one
	// it is unsigned, and codesign says so.
	case name == "codesign" && args[0] == "-d" && filepath.Base(args[len(args)-1]) == "ft-axi":
		requirement, err := os.ReadFile(filepath.Join(state, "installed"))
		if err != nil {
			fmt.Println(args[len(args)-1] + ": code object is not signed at all")
			return 1
		}
		fmt.Println("Executable=" + args[len(args)-1])
		fmt.Println(string(requirement))
	case name == "codesign" && args[0] == "-d":
		signer, _ := os.ReadFile(filepath.Join(state, "signer"))
		id, _ := os.ReadFile(filepath.Join(state, "identifier"))
		fmt.Println("Executable=" + args[len(args)-1])
		if string(signer) == "-" || has("cdhash") {
			fmt.Println(adHocRequirement)
		} else {
			fmt.Printf("designated => identifier \"%s\" and certificate leaf = H\"%s\"\n", id, strings.ToLower(string(signer)))
		}
	}
	return 0
}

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
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := mac{home: filepath.Join(root, "home"), source: filepath.Join(root, "ft-axi"), state: filepath.Join(root, "state")}
	standIns := filepath.Join(root, "stand-ins")
	for _, dir := range []string{m.home, m.state, standIns, filepath.Join(m.source, "cmd", "ft-axi")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"security", "openssl", "codesign"} {
		if err := os.Symlink(self, filepath.Join(standIns, name)); err != nil {
			t.Fatal(err)
		}
	}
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
	data, err := os.ReadFile(filepath.Join(m.state, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return slices.Collect(strings.Lines(string(data)))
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

func (m mac) leftNothingStaged(t *testing.T) {
	t.Helper()
	if staged, err := filepath.Glob(filepath.Join(filepath.Dir(m.installed()), ".*")); err != nil || len(staged) != 0 {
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

// signedRequirement is what `codesign -d -r-` prints for a program signed with
// the certificate whose hash is given.
func signedRequirement(leaf string) string {
	return `designated => identifier "com.kayisrahman.ft-axi" and certificate leaf = H"` + strings.ToLower(leaf) + `"`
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
		{"same identity", signedRequirement(hash), nil, true},
		{"another certificate", signedRequirement(other), nil, false},
		{"unsigned over signed", signedRequirement(hash), []string{"--unsigned"}, false},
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
