package colabgpu

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// secretNames are files never sent to Colab, whatever a project tracks: key
// material and keystores. Dot-env files are left out too (dotEnvName), since
// they are where local secrets live. Other *.env files are sent when their
// contents hold no key, such as one with only an engine version and checksum.
var secretNames = []string{
	".netrc", "*.pem", "*.key", "*.p8", "*.p12", "*.pfx", "*.jks", "*.keystore",
	"*.mobileprovision", "id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*", "credentials.json",
	"*service-account*.json", "*service_account*.json", "*serviceaccount*.json", "*-key.json",
}

var rePrivateKey = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`)

func secretName(name string) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc(secretNames, func(p string) bool {
		ok, _ := path.Match(p, name)
		return ok
	})
}

// dotEnvName matches the conventional secret files .env and .env.*, left out
// whatever they hold. .env.example is left out too, since nothing proves a
// template holds no real value.
func dotEnvName(name string) bool {
	name = strings.ToLower(name)
	return name == ".env" || strings.HasPrefix(name, ".env.")
}

// envName matches any *.env file, whose contents decide whether it may go.
func envName(name string) bool {
	name = strings.ToLower(name)
	ok, _ := path.Match("*.env", name)
	return ok
}

// reEnvName is a plain variable name in an environment file.
var reEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// secretWords are variable-name words that say the variable holds a credential.
var secretWords = map[string]bool{
	"key": true, "keys": true, "apikey": true, "token": true, "tokens": true,
	"secret": true, "secrets": true, "password": true, "passwd": true, "pass": true, "pwd": true,
	"credential": true, "credentials": true, "auth": true, "authorization": true, "bearer": true,
	"cookie": true, "cookies": true, "session": true, "sessions": true, "pat": true,
	"private": true, "signing": true, "signature": true, "cert": true, "certificate": true, "pem": true,
}

var secretStems = []string{"secret", "token", "password", "passwd", "credential", "apikey", "privatekey", "accesskey", "signingkey"}

// checksumWords name values that are public fingerprints, not keys, so a long
// random-looking digest under one of them is sent.
var checksumWords = []string{"checksum", "checksums", "hash", "hashes", "digest", "digests", "sum", "sums", "etag", "version", "versions", "fingerprint", "fingerprints", "md5", "crc32"}

// reSecretValue matches credential shapes whatever a variable is called:
// provider tokens, URL credentials, JWTs and private keys.
var reSecretValue = regexp.MustCompile(`(?i)(` +
	`\b(?:gh[pousr]_[a-z0-9]{20,}|github_pat_[a-z0-9_]{20,}|glpat-[a-z0-9_-]{20,}|` +
	`xox[baprs]-[a-z0-9-]{10,}|AKIA[0-9A-Z]{16}|ASIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35}|` +
	`(?:sk|rk|pk)_(?:live|test)_[a-z0-9]{16,}|sk-[a-z0-9_-]{20,}|` +
	`hf_[a-z0-9]{20,}|npm_[a-z0-9]{20,}|pypi-[a-z0-9_-]{20,}|SG\.[a-z0-9_-]{20,}\.[a-z0-9_-]{20,})\b` +
	`|-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----` +
	`|[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@` +
	`|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]*)`)

// fieldWords splits a variable name into lowercase words, on punctuation and
// camelCase, so GODOT_SHA512 and clientSecret name their parts.
func fieldWords(name string) []string {
	var b strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) && i > 0 {
			prev := rune(name[i-1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.FieldsFunc(b.String(), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func secretField(name string) bool {
	for _, w := range fieldWords(name) {
		if secretWords[w] {
			return true
		}
		for _, stem := range secretStems {
			if strings.Contains(w, stem) {
				return true
			}
		}
	}
	return false
}

func publicValueField(name string) bool {
	for _, w := range fieldWords(name) {
		if strings.HasPrefix(w, "sha") || slices.Contains(checksumWords, w) {
			return true
		}
	}
	return false
}

// opaqueSecret reports a long value that looks like a key rather than a short
// setting, unless its variable names a checksum or another public fingerprint.
func opaqueSecret(value, name string) bool {
	if len(value) < 32 || publicValueField(name) {
		return false
	}
	if allOf(value, "0123456789abcdefABCDEF") {
		return true
	}
	if allOf(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/_=-") &&
		strings.ContainsAny(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") &&
		strings.ContainsAny(value, "abcdefghijklmnopqrstuvwxyz") &&
		strings.ContainsAny(value, "0123456789") {
		return true
	}
	return false
}

func allOf(s, set string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return !strings.ContainsRune(set, r) }) < 0
}

// envAssignment reads one environment-file line as NAME=value. A line it
// cannot read plainly reports ok false, so the file stays unsent.
func envAssignment(line string) (name, value string, ok bool) {
	if strings.HasPrefix(line, "export ") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
	}
	name, raw, ok := strings.Cut(line, "=")
	if !ok {
		return "", "", false
	}
	name = strings.TrimSpace(name)
	if !reEnvName.MatchString(name) {
		return "", "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return name, "", true
	}
	if q := raw[0]; q == '"' || q == '\'' {
		end := strings.IndexByte(raw[1:], q)
		if end < 0 {
			return "", "", false
		}
		if rest := strings.TrimSpace(raw[end+2:]); rest != "" && !strings.HasPrefix(rest, "#") {
			return "", "", false
		}
		return name, raw[1 : end+1], true
	}
	if i := strings.Index(raw, " #"); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	// Unquoted whitespace, expansions and placeholders are not plain values.
	if strings.ContainsAny(raw, " \t$`<>") {
		return "", "", false
	}
	return name, raw, true
}

// envHoldsKey reports whether a *.env file holds or may hold a key. Any line
// it cannot read as a harmless NAME=value assignment leaves the file unsent,
// and a key pasted into a comment still counts.
func envHoldsKey(body []byte) bool {
	for _, raw := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if reSecretValue.MatchString(line) || rePrivateKey.MatchString(line) {
			return true
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := envAssignment(line)
		if !ok || secretField(name) || opaqueSecret(value, name) {
			return true
		}
	}
	return false
}

var reGitHub = regexp.MustCompile(`(?i)github\.com[:/]+([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

// Checkout is the repository a test run sends.
type Checkout struct {
	Root string // top of the working copy
	Sub  string // where the caller stands below it, "." at the top
	Repo string // owner/name of origin on GitHub, "" for any other origin
}

// FindCheckout reads the working copy that holds dir. It runs git only.
func FindCheckout(ctx context.Context, dir string) (Checkout, error) {
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
		return strings.TrimRight(string(out), "\n"), err
	}
	out, err := git("rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		return Checkout{}, fmt.Errorf("%s is not a git working copy: %w", dir, err)
	}
	root, prefix, _ := strings.Cut(out, "\n")
	c := Checkout{Root: root, Sub: path.Clean("./" + prefix)}
	if url, err := git("remote", "get-url", "origin"); err == nil {
		if m := reGitHub.FindStringSubmatch(url); m != nil {
			c.Repo = m[1]
		}
	}
	return c, nil
}

// pack writes the tracked files and the new files git does not ignore into a
// gzipped tar at dst, and returns the paths it left out as secrets. A symlink
// is sent as a link, so nothing outside the working copy is read through it.
func pack(ctx context.Context, root, dst string) (leftOut []string, err error) {
	list, err := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("list the files to send: %w", err)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	zip := gzip.NewWriter(f)
	out := tar.NewWriter(zip)
	defer func() { err = errors.Join(err, out.Close(), zip.Close(), f.Close()) }()
	seen := map[string]bool{} // a file in a merge conflict is listed once per side
	for _, name := range strings.Split(string(list), "\x00") {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		full := filepath.Join(root, name)
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted but not yet staged
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			continue // a submodule or a nested repository
		}
		base := path.Base(name)
		isEnv := envName(base)
		if dotEnvName(base) || secretName(base) || (isEnv && info.Mode()&fs.ModeSymlink != 0) {
			leftOut = append(leftOut, name)
			continue
		}
		var link string
		var body []byte
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(full); err != nil {
				return nil, err
			}
		case info.Mode().IsRegular():
			if body, err = os.ReadFile(full); err != nil {
				return nil, err
			}
			if rePrivateKey.Match(body) || (isEnv && envHoldsKey(body)) {
				leftOut = append(leftOut, name)
				continue
			}
		default:
			continue
		}
		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return nil, err
		}
		// The owner's user and group names stay on this machine.
		header.Name, header.Uid, header.Gid, header.Uname, header.Gname = name, 0, 0, "", ""
		header.Size = int64(len(body))
		if err := out.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := io.Copy(out, bytes.NewReader(body)); err != nil {
			return nil, err
		}
	}
	return leftOut, nil
}
