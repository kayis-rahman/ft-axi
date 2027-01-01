package privacy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// Local runs the site's sync tool and the release kit's live check from clones
// it keeps for itself, so that no working copy of anyone's is moved.
type Local struct {
	Config *settings.Privacy
	// Dir holds the clones.
	Dir string
	// Remote is the address a repository is cloned from.
	Remote func(repo string) string
}

// GitHubRemote is a repository's address on GitHub.
func GitHubRemote(owner string) func(string) string {
	return func(repo string) string { return "https://github.com/" + owner + "/" + repo + ".git" }
}

// toolFolders are where gh and go are installed. A launch job's PATH has neither.
const toolFolders = "/opt/homebrew/bin:/usr/local/bin:/usr/local/go/bin"

// run runs a program with the gh sign-in as git's only credential, so that
// nothing can stop to ask for a password. It returns standard output byte for
// byte, since that can be a file's content.
func (l *Local) run(ctx context.Context, dir, program string, args ...string) (string, error) {
	path := os.Getenv("PATH") + ":" + toolFolders
	if found, err := lookIn(program, path); err == nil {
		program = found
	}
	c := exec.CommandContext(ctx, program, args...)
	c.Dir = dir
	c.Env = append(os.Environ(),
		"PATH="+path,
		"GOTOOLCHAIN=auto",
		"GOFLAGS=",
		"GOWORK=off",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_COUNT=3",
		"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
		"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=!gh auth git-credential",
		// A signing prompt would hang a launch job.
		"GIT_CONFIG_KEY_2=commit.gpgsign", "GIT_CONFIG_VALUE_2=false",
		"GIT_AUTHOR_NAME="+l.Config.CommitName, "GIT_AUTHOR_EMAIL="+l.Config.CommitEmail,
		"GIT_COMMITTER_NAME="+l.Config.CommitName, "GIT_COMMITTER_EMAIL="+l.Config.CommitEmail,
	)
	var out, said bytes.Buffer
	c.Stdout, c.Stderr = &out, &said
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(program), strings.Join(args, " "), err, tail(append(out.Bytes(), said.Bytes()...)))
	}
	return out.String(), nil
}

func lookIn(program, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		if p, err := exec.LookPath(filepath.Join(dir, program)); err == nil {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

func tail(out []byte) string {
	s := strings.TrimSpace(string(out))
	if len(s) > 1500 {
		return "..." + s[len(s)-1500:]
	}
	return s
}

// clone returns an up-to-date clone of repo, its main at origin/main.
func (l *Local) clone(ctx context.Context, repo string, bare bool) (string, error) {
	dir := filepath.Join(l.Dir, repo)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(l.Dir, 0o700); err != nil {
			return "", err
		}
		// Blobs arrive when read: an app's history is mostly art.
		args := []string{"clone", "--filter=blob:none", "--no-checkout"}
		if bare {
			args = []string{"clone", "--filter=blob:none", "--bare"}
		}
		if _, err := l.run(ctx, l.Dir, "git", append(args, l.Remote(repo), dir)...); err != nil {
			return "", errors.Join(err, os.RemoveAll(dir))
		}
	} else if err != nil {
		return "", err
	}
	_, err := l.run(ctx, dir, "git", "fetch", "--prune", "origin", "+refs/heads/main:refs/remotes/origin/main")
	return dir, err
}

// Sync implements Tools with the site's sync tool.
func (l *Local) Sync(ctx context.Context, app settings.PrivacyApp, title, lease string) (string, error) {
	site, err := l.clone(ctx, l.Config.Site.Repo, false)
	if err != nil {
		return "", err
	}
	branch := Branch(app.Page)
	for _, args := range [][]string{{"checkout", "--force", "-B", branch, "origin/main"}, {"clean", "-fdq"}} {
		if _, err := l.run(ctx, site, "git", args...); err != nil {
			return "", err
		}
	}
	repo, err := l.clone(ctx, app.Repo, true)
	if err != nil {
		return "", err
	}
	if _, err := l.run(ctx, filepath.Join(site, l.Config.Site.Sync), "go", "run", ".",
		"-site", site, "-app", app.Page, "-repo", repo, "-commit", "refs/remotes/origin/main"); err != nil {
		return "", err
	}
	for _, args := range [][]string{
		{"add", "--all", "--", path.Dir(l.Config.Site.Sources)},
		{"commit", "--quiet", "-m", title},
		// The lease refuses a branch that moved since it was read.
		{"push", "--quiet", "--force-with-lease=refs/heads/" + branch + ":" + lease, "origin", "HEAD:refs/heads/" + branch},
	} {
		if _, err := l.run(ctx, site, "git", args...); err != nil {
			return "", err
		}
	}
	head, err := l.run(ctx, site, "git", "rev-parse", "HEAD")
	return strings.TrimSpace(head), err
}

// Live implements Tools with `releasekit privacy live`, which reads only the
// app's privacy.json and the text it names.
func (l *Local) Live(ctx context.Context, app settings.PrivacyApp, commit string) error {
	repo, err := l.clone(ctx, app.Repo, true)
	if err != nil {
		return err
	}
	kit, err := l.clone(ctx, l.Config.Check.Repo, false)
	if err != nil {
		return err
	}
	if _, err := l.run(ctx, kit, "git", "checkout", "--force", "--detach", "origin/main"); err != nil {
		return err
	}
	root, err := os.MkdirTemp(l.Dir, "check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	write := func(name string) ([]byte, error) {
		if !filepath.IsLocal(name) {
			return nil, fmt.Errorf("%s: %q is not a path in the repository", app.Name, name)
		}
		data, err := l.run(ctx, repo, "git", "show", commit+":"+name)
		if err != nil {
			return nil, err
		}
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return nil, err
		}
		return []byte(data), os.WriteFile(file, []byte(data), 0o600)
	}
	data, err := write(facts)
	if err != nil {
		return err
	}
	var f struct {
		Page struct{ Text string }
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", facts, err)
	}
	if _, err := write(f.Page.Text); err != nil {
		return err
	}
	_, err = l.run(ctx, filepath.Join(kit, l.Config.Check.Dir), "go", "run", ".", "privacy", "live", "--root", root)
	return err
}
