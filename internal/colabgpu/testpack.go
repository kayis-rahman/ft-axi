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
)

// secretNames are files never sent to Colab, whatever a project tracks: keys,
// keystores and environment files. .env.example is left out too, since nothing
// proves a template holds no real value.
var secretNames = []string{
	".env", ".env.*", "*.env", ".netrc", "*.pem", "*.key", "*.p8", "*.p12", "*.pfx", "*.jks", "*.keystore",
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
		if secretName(path.Base(name)) {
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
			if rePrivateKey.Match(body) {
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
