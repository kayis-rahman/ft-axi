// Package privacy keeps a site's copy of each app's privacy text current: when
// a text on an app's main differs from the one the site records, it opens one
// pull request on the site for that app, and it checks the live page once the
// site's main holds a new text. It never merges.
package privacy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
)

const (
	// Label names the launch agent.
	Label = "com.fleet-tools.privacy-timer"
	// Name is the timer's log and state folder.
	Name = "ft-privacy-timer"
	// Interval is the seconds between ticks.
	Interval = 900
	// releaseWait is how long a merged text may take to reach the live page
	// before a check that still refuses it is a failure.
	releaseWait = time.Hour
	// facts is where an app names its privacy text and page; both the site's
	// sync tool and the live check read it from there.
	facts = "store/privacy.json"
)

// State is what ticks remember.
type State struct {
	LastSuccess time.Time `json:"last_success,omitzero"`
	// Pulls is each page's pull request.
	Pulls map[string]*PullRequest `json:"pulls,omitempty"`
	// Apps is each page's live check of the text the site's main records.
	Apps map[string]*Check `json:"apps,omitempty"`
	// Said is the last logged lines, so that a tick does not repeat them.
	Said []string `json:"said,omitempty"`
}

// PullRequest is what the job knows of one app's pull request.
type PullRequest struct {
	// Number is 0 while none is open.
	Number int       `json:"number,omitempty"`
	URL    string    `json:"url,omitempty"`
	Since  time.Time `json:"since,omitzero"`
	// Pushed is the commit the job last put on the branch. A branch at any other
	// commit holds someone else's work and is not overwritten.
	Pushed string `json:"pushed,omitempty"`
	// Told is the last notice about it, so that a tick does not repeat it.
	Told string `json:"told,omitempty"`
}

// Check is one page's live check.
type Check struct {
	Blob string `json:"blob"`
	// Since is when the site's main was first seen holding Blob.
	Since  time.Time `json:"since"`
	Passed bool      `json:"passed,omitempty"`
	// Failed says why the check still refuses the page after releaseWait.
	Failed string `json:"failed,omitempty"`
	Told   bool   `json:"told,omitempty"`
}

// Tools is what a tick needs from this computer.
type Tools interface {
	// Sync commits the app's text on the site's main, pushes the commit to the
	// app's branch and returns it. lease is the commit the branch is expected to
	// hold, "" when there is no such branch.
	Sync(ctx context.Context, app settings.PrivacyApp, title, lease string) (string, error)
	// Live checks that the app's live page shows its text as of commit.
	Live(ctx context.Context, app settings.PrivacyApp, commit string) error
}

// Timer ticks the job.
type Timer struct {
	Config *settings.Privacy
	GitHub *testlab.Client
	Tools  Tools
	// Dir holds the state and lock files.
	Dir    string
	Notify func(message string) error
	Log    func(line string)
}

// recorded is one entry of the site's sources file.
type recorded struct {
	Commit string `json:"commit"`
	Blob   string `json:"blob"`
}

type pull struct {
	Number   int        `json:"number"`
	URL      string     `json:"html_url"`
	State    string     `json:"state"`
	MergedAt *time.Time `json:"merged_at"`
	Created  time.Time  `json:"created_at"`
	Head     struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// Branch is the site branch of an app's pull request. A branch holds at most
// one open pull request, which keeps a second one from being opened, and an app
// of its own lets one text be published while another waits.
func Branch(page string) string { return "privacy-sync-" + page }

var errNotFound = errors.New("not found")

// LoadState reads the state file in dir. A missing file is an empty state.
func LoadState(dir string) (State, error) {
	var s State
	path := filepath.Join(dir, "state.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func (s State) save(dir string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "state.json.new")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "state.json"))
}

// Tick checks the live pages of newly recorded texts, then opens or updates the
// pull request for texts that differ. A dry run only reads GitHub.
func (t *Timer) Tick(ctx context.Context, now time.Time, dryRun bool) error {
	if !dryRun {
		if err := os.MkdirAll(t.Dir, 0o700); err != nil {
			return err
		}
		lock, err := os.OpenFile(filepath.Join(t.Dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer lock.Close()
		// A tick by hand beside the launch job could otherwise open two.
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Log("another tick is running")
			return nil
		}
	}
	s, err := LoadState(t.Dir)
	if err != nil {
		return err
	}
	if s.Apps == nil {
		s.Apps = map[string]*Check{}
	}
	if s.Pulls == nil {
		s.Pulls = map[string]*PullRequest{}
	}
	var said []string
	say := func(line string) {
		said = append(said, line)
		if dryRun || !slices.Contains(s.Said, line) {
			t.Log(line)
		}
	}
	site, err := t.sources(ctx, "main")
	if err == nil {
		err = t.live(ctx, now, &s, site, dryRun, say)
		// One app's failure leaves the others their turn.
		for _, app := range t.Config.Apps {
			if failed := t.publish(ctx, now, &s, app, site[app.Page], dryRun, say); failed != nil {
				err = errors.Join(err, fmt.Errorf("%s: %w", app.Name, failed))
			}
		}
	}
	if dryRun {
		return err
	}
	s.Said = said
	if err == nil {
		s.LastSuccess = now
	}
	return errors.Join(err, s.save(t.Dir))
}

func (t *Timer) live(ctx context.Context, now time.Time, s *State, site map[string]recorded, dryRun bool, say func(string)) error {
	var errs []error
	for _, app := range t.Config.Apps {
		entry, ok := site[app.Page]
		if !ok {
			continue
		}
		c := s.Apps[app.Page]
		if c == nil || c.Blob != entry.Blob {
			c = &Check{Blob: entry.Blob, Since: now}
			s.Apps[app.Page] = c
		}
		if c.Passed {
			continue
		}
		if dryRun {
			say(app.Name + ": would check the live page")
			continue
		}
		err := t.Tools.Live(ctx, app, entry.Commit)
		if err == nil {
			*c = Check{Blob: c.Blob, Since: c.Since, Passed: true}
			say(app.Name + ": the live page shows the published text")
			continue
		}
		if now.Sub(c.Since) < releaseWait {
			say(app.Name + ": the live page does not show the published text yet; waiting for the release")
			continue
		}
		c.Failed = err.Error()
		say(app.Name + ": live privacy check failed: " + c.Failed)
		if !c.Told {
			if err := t.Notify(app.Name + "'s live privacy page does not show the published text. See ~/Library/Logs/" + Name + ".log."); err != nil {
				errs = append(errs, err)
				continue
			}
			c.Told = true
		}
	}
	return errors.Join(errs...)
}

// blob is the git blob of the app's privacy text on its main.
func (t *Timer) blob(ctx context.Context, app settings.PrivacyApp) (string, error) {
	data, _, err := t.file(ctx, app.Repo, facts, "main")
	if err != nil {
		return "", err
	}
	var f struct {
		Page struct{ Text string }
	}
	if err := json.Unmarshal(data, &f); err != nil || f.Page.Text == "" {
		return "", fmt.Errorf("%s names no privacy text", facts)
	}
	_, sha, err := t.file(ctx, app.Repo, f.Page.Text, "main")
	return sha, err
}

func (t *Timer) publish(ctx context.Context, now time.Time, s *State, app settings.PrivacyApp, site recorded, dryRun bool, say func(string)) error {
	blob, err := t.blob(ctx, app)
	if err != nil {
		return err
	}
	latest, err := t.latestPull(ctx, app.Page)
	if err != nil {
		return err
	}
	p := s.Pulls[app.Page]
	if p == nil {
		p = &PullRequest{}
		s.Pulls[app.Page] = p
	}
	open := latest != nil && latest.State == "open"
	switch {
	case !open:
		p.Number, p.URL, p.Since, p.Told = 0, "", time.Time{}, ""
	case p.Number != latest.Number:
		p.Number, p.URL, p.Since, p.Told = latest.Number, latest.URL, latest.Created, ""
	}
	// tell raises one notification for each new thing the owner has to do.
	tell := func(message string) error {
		say(message)
		if dryRun || p.Told == message {
			return nil
		}
		if err := t.Notify(message); err != nil {
			return err
		}
		p.Told = message
		return nil
	}
	waiting := func() error {
		return tell(fmt.Sprintf("%s's privacy pull request #%d waits for your merge: %s", app.Name, p.Number, p.URL))
	}
	if site.Blob == blob {
		if open {
			return tell(fmt.Sprintf("The site already has %s's text; pull request #%d is no longer needed: %s", app.Name, p.Number, p.URL))
		}
		say(app.Name + ": the site has the app's text")
		return nil
	}
	if latest != nil && latest.MergedAt == nil {
		at, err := t.sources(ctx, latest.Head.SHA)
		if err != nil {
			return err
		}
		if at[app.Page].Blob == blob {
			if open {
				return waiting()
			}
			// Closing it was the owner's answer for this text.
			say(fmt.Sprintf("%s: pull request #%d was closed without merging; not opening it again for the same text", app.Name, latest.Number))
			return nil
		}
	}
	head, err := t.branchHead(ctx, app.Page)
	if err != nil {
		return err
	}
	if open && head != p.Pushed {
		return tell(fmt.Sprintf("%s's privacy pull request #%d is out of date and its branch has commits this job did not push, so it was left alone: %s", app.Name, p.Number, p.URL))
	}
	title := "docs(privacy): publish " + app.Name + "'s privacy text"
	if dryRun {
		if open {
			say(fmt.Sprintf("%s: would update pull request #%d", app.Name, p.Number))
		} else {
			say(app.Name + ": would open a pull request")
		}
		return nil
	}
	pushed, err := t.Tools.Sync(ctx, app, title, head)
	if err != nil {
		return err
	}
	p.Pushed = pushed
	// Saved before the pull request: a tick killed here must still know the
	// branch is its own.
	if err := s.save(t.Dir); err != nil {
		return err
	}
	if open {
		return waiting()
	}
	body := app.Name + "'s privacy text on its main differs from the copy on this site.\n\n" +
		"Merging publishes the new wording, so merge only once it is approved and due. This was opened by `ft-axi timer privacy`, " +
		"which never merges; after the release it checks the live page."
	var made pull
	path := fmt.Sprintf("/repos/%s/%s/pulls", t.Config.GitHubOwner, t.Config.Site.Repo)
	if err := t.call(ctx, "POST", path, map[string]string{"title": title, "head": Branch(app.Page), "base": "main", "body": body}, http.StatusCreated, &made); err != nil {
		return err
	}
	p.Number, p.URL, p.Since = made.Number, made.URL, now
	return waiting()
}

func (t *Timer) latestPull(ctx context.Context, page string) (*pull, error) {
	q := url.Values{"state": {"all"}, "head": {t.Config.GitHubOwner + ":" + Branch(page)}, "sort": {"created"}, "direction": {"desc"}, "per_page": {"1"}}
	var list []pull
	path := fmt.Sprintf("/repos/%s/%s/pulls?%s", t.Config.GitHubOwner, t.Config.Site.Repo, q.Encode())
	if err := t.call(ctx, "GET", path, nil, http.StatusOK, &list); err != nil {
		return nil, fmt.Errorf("list pull requests: %w", err)
	}
	if len(list) == 0 {
		return nil, nil
	}
	return &list[0], nil
}

// branchHead is the commit of the page's branch, "" when there is no branch.
func (t *Timer) branchHead(ctx context.Context, page string) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	path := fmt.Sprintf("/repos/%s/%s/git/ref/heads/%s", t.Config.GitHubOwner, t.Config.Site.Repo, Branch(page))
	err := t.call(ctx, "GET", path, nil, http.StatusOK, &ref)
	if errors.Is(err, errNotFound) {
		return "", nil
	}
	return ref.Object.SHA, err
}

func (t *Timer) sources(ctx context.Context, ref string) (map[string]recorded, error) {
	data, _, err := t.file(ctx, t.Config.Site.Repo, t.Config.Site.Sources, ref)
	if err != nil {
		return nil, err
	}
	out := map[string]recorded{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", t.Config.Site.Sources, err)
	}
	return out, nil
}

// file reads one file of a repository at ref, and its git blob hash.
func (t *Timer) file(ctx context.Context, repo, path, ref string) ([]byte, string, error) {
	var f struct {
		Content string `json:"content"`
		SHA     string `json:"sha"`
	}
	escaped := (&url.URL{Path: path}).EscapedPath()
	at := fmt.Sprintf("/repos/%s/%s/contents/%s?ref=%s", t.Config.GitHubOwner, repo, escaped, url.QueryEscape(ref))
	if err := t.call(ctx, "GET", at, nil, http.StatusOK, &f); err != nil {
		return nil, "", fmt.Errorf("read %s %s: %w", repo, path, err)
	}
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return nil, "", fmt.Errorf("read %s %s: %w", repo, path, err)
	}
	return data, f.SHA, nil
}

func (t *Timer) call(ctx context.Context, method, path string, body any, want int, into any) error {
	code, answer, err := t.GitHub.Do(ctx, method, path, body)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound {
		return fmt.Errorf("HTTP 404: %w", errNotFound)
	}
	if code != want {
		return fmt.Errorf("HTTP %d: %.300s", code, answer)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(answer, into)
}
