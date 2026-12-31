// Package ftinstall is `ft-axi install`, which builds ft-axi, signs it with one
// certificate kept in the login keychain and moves it into place.
//
// macOS keeps a permission such as Removable Volumes against the program's code
// identity. A build signed ad hoc is identified by its own hash, so every
// rebuild is a new program that macOS asks about again. Signed with one
// certificate and identifier, every build is the same program to macOS.
package ftinstall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/oldnames"
	"github.com/kayis-rahman/ft-axi/internal/reload"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	certificate = "fleet-tools local signing"
	identifier  = "com.kayisrahman.ft-axi"

	// errSecItemNotFound, as `security` exits with it.
	notFound = 44
)

// Spec is the command's help and the flags it takes. It has no old name.
var Spec = axi.Tool{
	Old:         invocation.Program + " install",
	Description: "Build ft-axi from a checkout, sign it and install it.",
	Commands: []*axi.Command{{
		Summary: "build ft-axi in its source checkout, sign it with the certificate\n\"" + certificate + "\", move it to ~/.local/bin/ft-axi and make the old\ntool names in ~/.local/bin and the checkout's bin links to it. It refuses to replace\na signed install with a build of another identity. A Mac with no settings file gets\nthe checkout's fleet/settings.json, where there is one. It loads again every loaded launch\nagent that starts ft-axi, leaving one with a run under way for the update timer",
		Flags: []axi.Flag{
			{Name: "create-certificate", Def: false, Help: "only make the certificate in the login keychain, once per Mac.\n                       It writes to the keychain: ask the Mac's owner first"},
			{Name: "unsigned", Def: false, Help: "install without the certificate, for a Mac with no timers or\n                       work drive. macOS asks for permissions again after each build"},
		},
		Examples: []string{"{}", "{} --unsigned"},
	}},
}

// Path is where the one installed program lives.
func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", invocation.Program), nil
}

// Main runs the command on the words after `install`; names are the old tool
// names to link to the installed program.
func Main(args, names []string) {
	// An interrupt ends the running program, so the private key is still removed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, args, names, os.Stdout)
	stop()
	os.Exit(code)
}

// run installs when args is empty, so only other command lines are parsed.
func run(ctx context.Context, args, names []string, out io.Writer) int {
	create, unsigned := false, false
	if len(args) > 0 {
		call, code, done := Spec.Parse(args, out)
		if done {
			return code
		}
		create, unsigned = call.Bool("create-certificate"), call.Bool("unsigned")
	}
	var err error
	switch {
	case create && unsigned:
		err = axi.Usagef("--create-certificate and --unsigned do not go together for `%s`", Spec.Name()).With("give one of them, or neither")
	case create:
		err = createCertificate(ctx, out)
	default:
		var unlock func()
		if unlock, err = reload.Lock(); err == nil {
			err = install(ctx, unsigned, "", names, out)
			unlock()
		}
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

// say prints one field of the answer.
func say(out io.Writer, key, value string) {
	var d toon.Doc
	d.Field(key, value)
	fmt.Fprint(out, d.String())
}

// output runs a program and returns everything it printed.
func output(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// A cancelled run's own children could otherwise hold the output open.
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func keychain() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Keychains", "login.keychain-db"), nil
}

// certificateHash returns the SHA-1 of the signing identity, or nothing when
// there is none. Signing by hash needs no trust setting for a self-signed
// certificate.
func certificateHash(ctx context.Context, keychain string) (string, error) {
	out, err := output(ctx, "", "security", "find-identity", "-p", "codesigning", keychain)
	if err != nil {
		return "", err
	}
	var found []string
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) > 2 && strings.Contains(line, `"`+certificate+`"`) && !slices.Contains(found, fields[1]) {
			found = append(found, fields[1])
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	// Picking one could silently change which identity a build gets.
	return "", fmt.Errorf("%d certificates are called %q; keep one in Keychain Access", len(found), certificate)
}

// createCertificate never makes a second certificate: that would be a second
// identity, and macOS would ask for every permission again.
func createCertificate(ctx context.Context, out io.Writer) error {
	keychain, err := keychain()
	if err != nil {
		return err
	}
	hash, err := certificateHash(ctx, keychain)
	if err != nil {
		return err
	}
	if hash != "" {
		say(out, "certificate", fmt.Sprintf("%q already exists; nothing changed", certificate))
		return nil
	}
	_, err = output(ctx, "", "security", "find-certificate", "-c", certificate, keychain)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return fmt.Errorf("%q is in the keychain without its private key; remove it in Keychain Access first", certificate)
	case !errors.As(err, &exit) || exit.ExitCode() != notFound:
		return err
	}
	work, err := os.MkdirTemp("", "ft-axi-certificate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work) // holds the unencrypted private key
	key, cert := filepath.Join(work, "key.pem"), filepath.Join(work, "cert.pem")
	if _, err := output(ctx, "", "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "3650",
		"-subj", "/CN="+certificate,
		"-addext", "keyUsage=critical,digitalSignature",
		"-addext", "extendedKeyUsage=critical,codeSigning",
		"-keyout", key, "-out", cert); err != nil {
		return err
	}
	// -T lets codesign use the key without asking each time.
	if _, err := output(ctx, "", "security", "import", key, "-k", keychain, "-T", "/usr/bin/codesign"); err != nil {
		return err
	}
	if _, err := output(ctx, "", "security", "import", cert, "-k", keychain); err != nil {
		return err
	}
	if hash, err = certificateHash(ctx, keychain); err != nil {
		return err
	}
	if hash == "" {
		return errors.New("the certificate was imported but is not a signing identity")
	}
	say(out, "certificate", fmt.Sprintf("created %q in %s", certificate, axi.Tilde(keychain)))
	return nil
}

// Checkout returns the ft-axi source folder that holds the working folder.
func Checkout() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(mod), "module github.com/kayis-rahman/ft-axi\n") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run ft-axi install inside an ft-axi source checkout, which it builds")
		}
		dir = parent
	}
}

// Install is a signed `ft-axi install` of the checkout at source, for the update
// timer. The caller holds reload.Lock.
func Install(ctx context.Context, source string, names []string, out io.Writer) error {
	return install(ctx, false, source, names, out)
}

// previous is the program the last install replaced, beside it.
func previous(dest string) string {
	return filepath.Join(filepath.Dir(dest), "."+invocation.Program+".previous")
}

// keepPrevious links the installed program aside before it is replaced. A link
// keeps the signed file itself, which the rename over dest leaves whole.
func keepPrevious(dest string) error {
	if _, err := os.Stat(dest); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Remove(previous(dest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Link(dest, previous(dest))
}

// SwitchBack puts the program the last install replaced back in place, links
// the names to it and loads the agents again, for the update timer. source is
// the checkout that install built. The caller holds reload.Lock.
func SwitchBack(ctx context.Context, source string, names []string, out io.Writer) error {
	dest, err := Path()
	if err != nil {
		return err
	}
	staged := dest + ".back"
	if err := os.Remove(staged); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Link(previous(dest), staged); err != nil {
		return fmt.Errorf("no earlier build to switch back to: %w", err)
	}
	if err := markAgents(ctx, dest); err != nil {
		return err
	}
	if err := os.Rename(staged, dest); err != nil {
		return err
	}
	say(out, "switched_back", axi.Tilde(dest))
	if err := oldnames.Link(filepath.Dir(dest), invocation.Program, names); err != nil {
		return err
	}
	if err := oldnames.Link(filepath.Join(source, "bin"), dest, names); err != nil {
		return err
	}
	return reloadAgents(ctx, dest, out)
}

// Signed reports whether program carries an identity that stays the same from
// one build to the next.
func Signed(ctx context.Context, program string) (bool, error) {
	listing, err := output(ctx, "", "codesign", "-d", "-r-", program)
	if err != nil {
		return false, err
	}
	old := requirement(listing)
	return old != "" && !strings.Contains(old, "cdhash"), nil
}

func install(ctx context.Context, unsigned bool, source string, names []string, out io.Writer) error {
	signer := "-" // codesign's word for ad hoc
	if !unsigned {
		keychain, err := keychain()
		if err != nil {
			return err
		}
		if signer, err = certificateHash(ctx, keychain); err != nil {
			return err
		}
		if signer == "" {
			return (&axi.Error{Code: 1, Message: fmt.Sprintf("no signing certificate %q; nothing installed", certificate)}).
				With("after asking this Mac's owner, run `" + Spec.Name() + " --create-certificate`")
		}
	}
	var err error
	if source == "" {
		if source, err = Checkout(); err != nil {
			return err
		}
	}
	dest, err := Path()
	if err != nil {
		return err
	}
	bin := filepath.Dir(dest)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	// Built beside the destination so the rename stays on one volume.
	staged := filepath.Join(bin, fmt.Sprintf(".%s.new-%d", invocation.Program, os.Getpid()))
	defer os.Remove(staged)
	if _, err := output(ctx, source, "go", "build", "-o", staged, "./cmd/ft-axi"); err != nil {
		return err
	}
	if _, err := output(ctx, "", "codesign", "--force", "--sign", signer, "--identifier", identifier, staged); err != nil {
		return err
	}
	identity := "ad hoc, new with each build"
	if !unsigned {
		if identity, err = stableRequirement(ctx, staged); err != nil {
			return err
		}
	}
	if err := keepsIdentity(ctx, dest, identity, unsigned); err != nil {
		return err
	}
	// Before the program: a new build must find the values the old one carried.
	seeded, err := seedSettings(source)
	if err != nil {
		return err
	}
	// Read before the rename, and written down, so an install cut short still
	// has them loaded again.
	if err := markAgents(ctx, dest); err != nil {
		return err
	}
	if err := keepPrevious(dest); err != nil {
		return err
	}
	// A program overwritten in place is killed at launch by code signing.
	if err := os.Rename(staged, dest); err != nil {
		return err
	}
	var d toon.Doc
	d.Field("installed", axi.Tilde(dest))
	d.Field("identity", identity)
	d.Field("settings", seeded)
	fmt.Fprint(out, d.String())
	project := filepath.Join(source, "bin")
	if err := os.MkdirAll(project, 0o755); err != nil {
		return err
	}
	var linked []string
	for _, link := range []struct{ dir, target string }{{bin, invocation.Program}, {project, dest}} {
		if err := oldnames.Link(link.dir, link.target, names); err != nil {
			return err
		}
		linked = append(linked, fmt.Sprintf("%d old names in %s", len(names), axi.Tilde(link.dir)))
	}
	var after toon.Doc
	after.List("linked", linked...)
	fmt.Fprint(out, after.String())
	return reloadAgents(ctx, dest, out)
}

func markAgents(ctx context.Context, program string) error {
	jobs, err := reload.Loaded(ctx, program)
	if err != nil {
		return err
	}
	return reload.Mark(jobs)
}

func reloadAgents(ctx context.Context, program string, out io.Writer) error {
	// An agent may start a name that only now links to the installed program.
	if err := markAgents(ctx, program); err != nil {
		return err
	}
	done, waiting, err := reload.All(ctx)
	var d toon.Doc
	if len(done) > 0 {
		d.List("reloaded", done...)
	}
	if len(waiting) > 0 {
		d.List("reload_later", waiting...)
	}
	fmt.Fprint(out, d.String())
	if err != nil {
		return (&axi.Error{Code: 1, Message: "installed, but a launch agent did not load again: " + err.Error()}).
			With("run `" + Spec.Name() + "` again, or the agent's own install")
	}
	return nil
}

// stableRequirement verifies the signature and returns the designated
// requirement, which is what macOS keeps a permission against.
func stableRequirement(ctx context.Context, program string) (string, error) {
	if _, err := output(ctx, "", "codesign", "--verify", "--strict", program); err != nil {
		return "", err
	}
	out, err := output(ctx, "", "codesign", "-d", "-r-", program)
	if err != nil {
		return "", err
	}
	requirement := requirement(out)
	// A requirement naming the code hash changes with every build.
	if requirement == "" || strings.Contains(requirement, "cdhash") {
		return "", fmt.Errorf("the signed program's identity changes with each build (%q); nothing installed", requirement)
	}
	return requirement, nil
}

// keepsIdentity refuses to replace a signed install with a build of another
// identity: macOS keeps permissions against the identity, so the new program
// would have none, and a timer would fail until a person allowed it again.
func keepsIdentity(ctx context.Context, installed, identity string, unsigned bool) error {
	if _, err := os.Stat(installed); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	out, err := output(ctx, "", "codesign", "-d", "-r-", installed)
	if err != nil {
		if strings.Contains(out, "is not signed at all") {
			return nil
		}
		return fmt.Errorf("the installed program's identity cannot be read; nothing installed: %w", err)
	}
	old := requirement(out)
	// An unsigned install has no identity to keep.
	if old == "" || strings.Contains(old, "cdhash") || (!unsigned && old == identity) {
		return nil
	}
	return (&axi.Error{Code: 1, Message: fmt.Sprintf("%s is signed as %q and this build is not; nothing installed", axi.Tilde(installed), old)}).
		With("sign with the same certificate and identifier, or remove that file first if its permissions may be asked again")
}

// requirement is the designated requirement in codesign's listing, or "".
func requirement(listing string) string {
	var found string
	for line := range strings.Lines(listing) {
		// An ad hoc requirement is printed as a comment.
		if rest, ok := strings.CutPrefix(strings.TrimPrefix(line, "# "), "designated => "); ok {
			found = strings.TrimSpace(rest)
		}
	}
	return found
}

// seedSettings gives a Mac with no settings file the one the checkout carries,
// and says what it did. A file already there is never changed.
func seedSettings(source string) (string, error) {
	path, err := settings.Path()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err == nil {
		return "kept " + axi.Tilde(path), nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(source, "fleet", "settings.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return "none: timers and the browser and chat areas need " + axi.Tilde(path) + " (docs/settings.md)", nil
	}
	if err != nil {
		return "", err
	}
	if _, err := settings.Parse(data); err != nil {
		return "", fmt.Errorf("fleet/settings.json: %w; nothing installed", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return "written to " + axi.Tilde(path), nil
}
