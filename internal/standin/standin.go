// Package standin plays `security`, `openssl`, `codesign` and `launchctl` for
// tests, so that none touches a keychain or launchd. A test binary run by one
// of those names, under a scratch HOME, keeps their state as files in $STANDIN.
package standin

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	// Hash is the stand-in certificate's.
	Hash = "3F2A9C0B7D5E41A6B8C2D9E0F1A2B3C4D5E6F708"
	// AdHocRequirement is what `codesign -d -r-` printed for an ad hoc Go build.
	AdHocRequirement = `# designated => cdhash H"6b9dc1451480af0fdbb8f812354f13f4687bcf71"`

	certificate = "fleet-tools local signing"
)

// SignedRequirement is what `codesign -d -r-` prints for a program signed with
// the certificate whose hash is given.
func SignedRequirement(leaf string) string {
	return `designated => identifier "com.kayisrahman.ft-axi" and certificate leaf = H"` + strings.ToLower(leaf) + `"`
}

// Main is a package's TestMain.
func Main(m *testing.M) {
	switch name := filepath.Base(os.Args[0]); name {
	case "security", "openssl", "codesign", "launchctl":
		os.Exit(run(name, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// Install links the stand-ins into dir, which a test puts first on PATH.
func Install(t testing.TB, dir string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"security", "openssl", "codesign", "launchctl"} {
		if err := os.Symlink(self, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// Calls returns the command lines the stand-ins in state were run with.
func Calls(t testing.TB, state string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(state, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return slices.Collect(strings.Lines(string(data)))
}

func run(name string, args []string) int {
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
			identities = append(identities, Hash)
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
		// A keychain window that nobody answers holds codesign until it is killed.
		if has("prompt") {
			time.Sleep(time.Hour)
		}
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
			fmt.Println(AdHocRequirement)
		} else {
			fmt.Printf("designated => identifier \"%s\" and certificate leaf = H\"%s\"\n", id, strings.ToLower(string(signer)))
		}
	// An agent is loaded while "loaded-<label>" exists, and has a run under way
	// while "running-<label>" does.
	case name == "launchctl" && args[0] == "print":
		label := filepath.Base(args[1])
		if !has("loaded-" + label) {
			return 113
		}
		now := "not running"
		if has("running-" + label) {
			now = "running"
		}
		// The last run's end, which "exit-<label>" gives.
		last := "0"
		if code, err := os.ReadFile(filepath.Join(state, "exit-"+label)); err == nil {
			last = string(code)
		}
		fmt.Printf("%s = {\n\tstate = %s\n\truns = 1\n\tlast exit code = %s\n\tendpoints = {\n\t\tstate = active\n\t}\n}\n", args[1], now, last)
	case name == "launchctl" && args[0] == "bootout":
		os.Remove(filepath.Join(state, "loaded-"+filepath.Base(args[1])))
	case name == "launchctl" && args[0] == "bootstrap":
		label := strings.TrimSuffix(filepath.Base(args[2]), ".plist")
		if has("refused-" + label) {
			fmt.Println("Bootstrap failed: 5: Input/output error")
			return 5
		}
		put("loaded-"+label, "")
	}
	return 0
}
