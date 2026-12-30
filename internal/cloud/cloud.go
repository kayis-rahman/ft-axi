// Package cloud sends a task's coding to a Claude Code cloud session and reads
// back the branch that session pushes. Claude Code documents no command that
// reads a session's state, so the pushed branch is the only thing followed.
package cloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/kayis-rahman/ft-axi/internal/settings"
)

const (
	// launchTimeout bounds the one interactive run that creates a session.
	launchTimeout = 5 * time.Minute
	gitTimeout    = 5 * time.Minute
	// keptDays is how long a finished session stays listed.
	keptDays = 30
	// trailer ends the commit message a session reports in.
	trailer = "Cloud-Done: "
)

// Session is one cloud session this computer started.
type Session struct {
	// ID is the command's own name for the session, the end of its branch.
	ID     string `json:"id"`
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	// Base is the commit of the default branch the session started from.
	Base    string    `json:"base"`
	Default string    `json:"default"`
	Claude  string    `json:"claude,omitempty"`
	URL     string    `json:"url,omitempty"`
	Started time.Time `json:"started"`
	Done    bool      `json:"done,omitempty"`
}

// Result is what a fetch found.
type Result struct {
	Session Session
	// State is "no branch yet", "working" or "done".
	State   string
	Head    string
	Commits int
	Report  string
	// Moved is how many commits the default branch gained since the start.
	Moved int
	// Conflicts are the files that would not merge with the default branch now.
	Conflicts []string
}

// Client is how the package reaches the outside.
type Client struct {
	Settings settings.Cloud
	// Dir holds the session list and the clones sessions are started from.
	Dir string
	Now func() time.Time
}

// New reads this computer's settings.
func New() (*Client, error) {
	s, err := settings.LoadCloud()
	if err != nil {
		return nil, err
	}
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	return &Client{Settings: *s, Dir: dir, Now: time.Now}, nil
}

func stateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "ft-axi", "cloud"), nil
}

// Sessions lists what this computer started, without needing settings.
func Sessions() ([]Session, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	return read(dir)
}

func read(dir string) ([]Session, error) {
	data, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s []Session
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, "sessions.json"), err)
	}
	return s, nil
}

// locked changes the session list while no other run can, and keeps the change
// unless change fails.
func (c *Client) locked(change func(*[]Session) error) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(c.Dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	sessions, err := read(c.Dir)
	if err != nil {
		return err
	}
	if err := change(&sessions); err != nil {
		return err
	}
	sessions = slices.DeleteFunc(sessions, func(s Session) bool {
		return s.Done && c.Now().Sub(s.Started) > keptDays*24*time.Hour
	})
	data, err := json.MarshalIndent(sessions, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(c.Dir, "sessions.json.new")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(c.Dir, "sessions.json"))
}

var reRemote = regexp.MustCompile(`github\.com[/:]([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

// checkout finds the working copy at dir and the GitHub repository its origin
// names, which may be reached through a proxy that keeps github.com in its path.
func checkout(ctx context.Context, dir string) (top, repo string, err error) {
	if top, err = git(ctx, dir, "rev-parse", "--show-toplevel"); err != nil {
		return "", "", err
	}
	url, err := git(ctx, top, "remote", "get-url", "origin")
	if err != nil {
		return "", "", err
	}
	m := reRemote.FindStringSubmatch(url)
	if m == nil {
		return "", "", errors.New("the checkout's origin is not a repository on github.com")
	}
	return top, m[1], nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return strings.TrimSpace(out.String()), fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errs.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// current fetches origin's default branch into the checkout and returns its
// name and commit.
func current(ctx context.Context, top string) (name, commit string, err error) {
	head, err := git(ctx, top, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", "", err
	}
	line, _, _ := strings.Cut(head, "\n")
	ref, _, ok := strings.Cut(line, "\t")
	name, found := strings.CutPrefix(ref, "ref: refs/heads/")
	if !ok || !found {
		return "", "", errors.New("origin does not say which branch is its default")
	}
	if _, err := git(ctx, top, "fetch", "--quiet", "origin", "+refs/heads/"+name+":refs/remotes/origin/"+name); err != nil {
		return "", "", err
	}
	commit, err = git(ctx, top, "rev-parse", "refs/remotes/origin/"+name)
	return name, commit, err
}

// prepare makes the folder a session is started from: a clone whose origin is
// github.com itself, on the default branch at base, with no file checked out.
// Claude Code clones that origin and branch, and no file of the repository, its
// hooks included, is there to run on this computer.
func (c *Client) prepare(ctx context.Context, repo, source, branch, base string) (string, error) {
	dir := filepath.Join(c.Dir, "clones", filepath.FromSlash(repo))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	url := "https://github.com/" + repo + ".git"
	remote := "refs/remotes/origin/" + branch
	steps := [][]string{
		{"init", "--quiet"},
		{"config", "remote.origin.url", url},
		{"config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"},
		{"fetch", "--quiet", source, "+" + remote + ":" + remote},
		{"sparse-checkout", "set", "--no-cone", "/.ft-axi-nothing"},
		{"checkout", "--quiet", "--force", "-B", branch, base},
		{"config", "branch." + branch + ".remote", "origin"},
		{"config", "branch." + branch + ".merge", "refs/heads/" + branch},
	}
	for _, s := range steps {
		if _, err := git(ctx, dir, s...); err != nil {
			return "", err
		}
	}
	return dir, nil
}

var reWeek = regexp.MustCompile(`(?m)^Current week \(all models\): (\d+)% used`)

// left is the percent of the weekly allowance not yet used, as the signed-in
// Claude Code says it. Asking costs no allowance.
func left(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "claude", "-p", "/usage").Output()
	if err != nil {
		return 0, fmt.Errorf("claude -p /usage: %w", err)
	}
	m := reWeek.FindSubmatch(out)
	if m == nil {
		return 0, errors.New("claude -p /usage did not say how much of the week is used")
	}
	used, err := strconv.Atoi(string(m[1]))
	return 100 - used, err
}

func prompt(task, defaultBranch, branch, id string) string {
	return strings.TrimSpace(task) + `

How to hand this back (nothing else of this session is read):
- Work from branch ` + defaultBranch + `. Commit your work and push it to a new branch named exactly ` + branch + `. Push no other branch, and open no pull request.
- Commit and push as you go.
- When you finish, or cannot go on, make one last commit with git commit --allow-empty and push it to the same branch. Its subject is "cloud: report". Its body says what changed, which tests you ran with their results, and what is not done. Its last line is exactly: ` + trailer + id
}

var (
	reEscape  = regexp.MustCompile(`\x1b(\[[0-9;?<>=]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[@-_=>])|\r`)
	reCreated = regexp.MustCompile(`Resume with: claude --teleport (session_\w+)`)
	reView    = regexp.MustCompile(`View: (https://claude\.ai/code/session_\w+)`)
)

// launch runs claude --cloud once. It refuses to create a session without a
// terminal, so it gets one; what it prints is three plain lines.
func (c *Client) launch(ctx context.Context, dir, text string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, launchTimeout)
	defer cancel()
	args := []string{"--no-chrome"}
	if c.Settings.Model != "" {
		args = append(args, "--model", c.Settings.Model)
	}
	cmd := exec.CommandContext(ctx, "claude", append(args, "--cloud", text)...)
	cmd.Dir = dir
	// CCR_FORCE_BUNDLE would upload the clone, which has no files, instead of
	// letting the session clone GitHub. CLAUDE_CODE_SANDBOXED skips the
	// question whether to trust the folder, which nothing here could answer.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "CCR_FORCE_BUNDLE=") })
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_SANDBOXED=1")
	term, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 100, Cols: 1000})
	if err != nil {
		return "", fmt.Errorf("claude: %w", err)
	}
	defer term.Close()
	var out bytes.Buffer
	// Reading ends in an error when the program closes its terminal.
	_, _ = io.Copy(&out, term)
	err = cmd.Wait()
	said := strings.TrimSpace(reEscape.ReplaceAllString(out.String(), ""))
	if ctx.Err() != nil {
		err = fmt.Errorf("no answer in %s", launchTimeout)
	}
	return said, err
}

func tail(s string) string {
	lines := strings.Split(s, "\n")
	return strings.Join(lines[max(0, len(lines)-6):], "\n")
}

// Start sends task to a new cloud session for the repository checked out at dir.
func (c *Client) Start(ctx context.Context, owner, dir, task string) (Session, error) {
	var none Session
	source, repo, err := checkout(ctx, dir)
	if err != nil {
		return none, err
	}
	if !slices.Contains(c.Settings.Repos, repo) {
		return none, fmt.Errorf("%s is not in cloud.repos of the settings file: a session there would see its history and could push to it, so its owner adds it", repo)
	}
	random := make([]byte, 4)
	if _, err := rand.Read(random); err != nil {
		return none, err
	}
	id := hex.EncodeToString(random)
	s := Session{ID: id, Owner: owner, Repo: repo, Branch: "claude/ft-" + id, Started: c.Now().UTC().Truncate(time.Second)}

	// The slot is taken before anything slow, so two runs cannot both take the
	// last one.
	err = c.locked(func(all *[]Session) error {
		var open []string
		for _, o := range *all {
			if !o.Done {
				open = append(open, o.ID+" ("+o.Owner+", "+o.Repo+")")
			}
		}
		if len(open) >= c.Settings.Sessions() {
			return fmt.Errorf("%d cloud sessions are open, the most allowed at once: %s", len(open), strings.Join(open, ", "))
		}
		*all = append(*all, s)
		return nil
	})
	if err != nil {
		return none, err
	}
	created := false
	defer func() {
		if !created {
			_ = c.remove(id)
		}
	}()

	remaining, err := left(ctx)
	if err != nil {
		return none, err
	}
	if keep := c.Settings.Keep(); remaining <= keep {
		return none, fmt.Errorf("%d%% of the weekly Claude allowance is left and cloud sessions stop at %d%%", remaining, keep)
	}
	if s.Default, s.Base, err = current(ctx, source); err != nil {
		return none, err
	}
	// One clone per repository is shared, so it is set up and used under the lock.
	var said string
	var launched error
	err = c.locked(func(all *[]Session) error {
		from, err := c.prepare(ctx, repo, source, s.Default, s.Base)
		if err != nil {
			return err
		}
		said, launched = c.launch(ctx, from, prompt(task, s.Default, s.Branch, id))
		if m := reCreated.FindStringSubmatch(said); m != nil {
			s.Claude = m[1]
		}
		if m := reView.FindStringSubmatch(said); m != nil {
			s.URL = m[1]
		}
		for i := range *all {
			if (*all)[i].ID == id {
				(*all)[i] = s
			}
		}
		return nil
	})
	if err != nil {
		return none, err
	}
	if s.Claude == "" {
		// A session may exist though its name was not read, so its slot stays.
		if strings.Contains(said, "Created cloud session") {
			created = true
			return none, fmt.Errorf("a session was created but its ID was not read; see claude.ai/code, then drop %s: %s", id, tail(said))
		}
		return none, fmt.Errorf("claude created no session (%v): %s", launched, tail(said))
	}
	created = true
	return s, nil
}

func (c *Client) remove(id string) error {
	return c.locked(func(all *[]Session) error {
		*all = slices.DeleteFunc(*all, func(s Session) bool { return s.ID == id })
		return nil
	})
}

// find returns the owner's own session named by its ID or its Claude ID.
func (c *Client) find(owner, name string) (Session, error) {
	all, err := read(c.Dir)
	if err != nil {
		return Session{}, err
	}
	for _, s := range all {
		if s.ID == name || s.Claude == name && name != "" {
			if s.Owner != owner {
				return Session{}, fmt.Errorf("session %s belongs to %s: only the task that started it follows it", name, s.Owner)
			}
			return s, nil
		}
	}
	return Session{}, fmt.Errorf("no session %s was started on this computer", name)
}

// Fetch brings the session's branch into the checkout at dir, as
// origin/<branch>, and compares it with the default branch as it is now.
func (c *Client) Fetch(ctx context.Context, owner, name, dir string) (Result, error) {
	s, err := c.find(owner, name)
	if err != nil {
		return Result{}, err
	}
	r := Result{Session: s, State: "no branch yet"}
	top, repo, err := checkout(ctx, dir)
	if err != nil {
		return r, err
	}
	if repo != s.Repo {
		return r, fmt.Errorf("session %s works on %s, and this checkout is %s", s.ID, s.Repo, repo)
	}
	_, now, err := current(ctx, top)
	if err != nil {
		return r, err
	}
	moved, err := git(ctx, top, "rev-list", "--count", s.Base+".."+now)
	if err != nil {
		return r, err
	}
	if r.Moved, err = strconv.Atoi(moved); err != nil {
		return r, err
	}
	there, err := git(ctx, top, "ls-remote", "--heads", "origin", "refs/heads/"+s.Branch)
	if err != nil || there == "" {
		return r, err
	}
	ref := "refs/remotes/origin/" + s.Branch
	if _, err := git(ctx, top, "fetch", "--quiet", "origin", "+refs/heads/"+s.Branch+":"+ref); err != nil {
		return r, err
	}
	r.State = "working"
	if r.Head, err = git(ctx, top, "rev-parse", ref); err != nil {
		return r, err
	}
	count, err := git(ctx, top, "rev-list", "--count", s.Base+".."+r.Head)
	if err != nil {
		return r, err
	}
	if r.Commits, err = strconv.Atoi(count); err != nil {
		return r, err
	}
	last, err := git(ctx, top, "log", "-1", "--format=%B", r.Head)
	if err != nil {
		return r, err
	}
	// Claude Code adds trailers of its own to a session's commits, on either side
	// of the line that ends the report.
	lines := strings.Split(last, "\n")
	if end := slices.Index(lines, trailer+s.ID); end >= 0 {
		r.State = "done"
		body := slices.DeleteFunc(lines[:end], func(l string) bool {
			return strings.HasPrefix(l, "Co-Authored-By: Claude") || strings.HasPrefix(l, "Claude-Session: ")
		})
		r.Report = strings.TrimSpace(strings.TrimPrefix(strings.Join(body, "\n"), "cloud: report"))
	}
	// merge-tree exits 1 and lists the files when the two do not merge.
	merged, err := git(ctx, top, "merge-tree", "--write-tree", "--name-only", "--no-messages", now, r.Head)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		r.Conflicts = strings.Split(merged, "\n")[1:]
	} else if err != nil {
		return r, err
	}
	if r.State == "done" && !s.Done {
		r.Session.Done = true
		return r, c.locked(func(all *[]Session) error {
			for i := range *all {
				if (*all)[i].ID == s.ID {
					(*all)[i].Done = true
				}
			}
			return nil
		})
	}
	return r, nil
}

// Drop forgets the owner's session and frees its slot. Claude Code documents no
// way to stop a session, so the session itself is left as it is.
func (c *Client) Drop(owner, name string) (Session, error) {
	s, err := c.find(owner, name)
	if err != nil {
		return s, err
	}
	return s, c.remove(s.ID)
}
