package braveprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Tab is one line of the tab list: a tab and the owner that may close it.
type Tab struct {
	Profile string    `json:"profile"`
	ID      string    `json:"id"`
	Owner   string    `json:"owner"`
	Added   time.Time `json:"added"`
	Keep    bool      `json:"keep,omitempty"`
	// PID is set for a script outside a task: once that process is gone, a
	// later call closes the tab. PIDStart tells it apart from a reused pid.
	PID      int    `json:"pid,omitempty"`
	PIDStart string `json:"pidStart,omitempty"`
}

type tabList struct {
	Tabs []Tab `json:"tabs"`
	// Unlisted holds the website tabs on no list that close-all has seen.
	Unlisted []Unlisted `json:"unlisted,omitempty"`
	// Windows holds the browsers a show made visible.
	Windows []Window `json:"windows,omitempty"`
}

// Keeper records who opened each tab and closes only what it recorded. It is
// also the one that restarts a browser, to show or hide it.
type Keeper struct {
	// Register makes close-all for the owner run when its task ends. It is
	// called for every tab of a task, so it must add nothing that is there.
	Register func(ctx context.Context, owner string) error
	// RegisterHide makes HideAtEnd for the owner run when its task ends.
	RegisterHide func(ctx context.Context, profile, owner string) error
	// Clients names the other programs attached to the debugging port, leaving
	// out this one and the owner's own driver.
	Clients func(ctx context.Context, port int, owner string) ([]string, error)
	// EndDriver ends the owner's driver helper.
	EndDriver func(ctx context.Context, owner string) error
	// Warn reports a problem that does not fail the command.
	Warn func(string)
}

// StateDir holds the tab list and its lock.
func StateDir() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".local", "state", "fm-brave-profile"), nil
}

// lockList holds off every other call that changes the tab list or starts or
// restarts a browser, until unlock.
func lockList() (dir string, unlock func(), err error) {
	if dir, err = StateDir(); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "tabs.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return "", nil, err
	}
	return dir, func() { lock.Close() }, nil
}

// locked runs fn on the list while no other call can read or change it, after
// closing the tabs of dead scripts. The list is saved even when fn fails, so
// that what was closed before the failure is not listed any more.
func (k *Keeper) locked(ctx context.Context, fn func(l *tabList, save func() error) error) error {
	dir, unlock, err := lockList()
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(dir, "tabs.json")
	l := &tabList{}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(b, l); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	save := func() error {
		b, err := json.MarshalIndent(l, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(path+".new", b, 0o600); err != nil {
			return err
		}
		return os.Rename(path+".new", path)
	}
	k.sweep(ctx, l)
	err = fn(l, save)
	return errors.Join(err, save())
}

// processStart identifies a live process; "" means it could not be read.
func processStart(ctx context.Context, pid int) string {
	cmd := exec.CommandContext(ctx, "ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	// Callers differ in locale and time zone, and either one changes the text.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ended reports whether the script that owns the tab is gone. A failed read of
// a live process is not taken as gone.
func ended(ctx context.Context, t Tab) bool {
	if errors.Is(syscall.Kill(t.PID, 0), syscall.ESRCH) {
		return true
	}
	start := processStart(ctx, t.PID)
	return start != "" && start != t.PIDStart
}

func (k *Keeper) sweep(ctx context.Context, l *tabList) {
	dead := map[string]bool{}
	for _, t := range l.Tabs {
		if t.PID > 0 && !t.Keep && ended(ctx, t) {
			dead[t.ID] = true
		}
	}
	if err := closeTabs(ctx, l, func(t Tab) bool { return dead[t.ID] }); err != nil {
		k.Warn(fmt.Sprintf("tabs of ended scripts not closed: %v", err))
	}
}

var errNotRunning = errors.New("no Brave holds the profile")

func connect(ctx context.Context, profile string) (*cdp, error) {
	dir, err := profileDir(profile)
	if err != nil {
		return nil, err
	}
	if !ProfileLocked(dir) {
		return nil, fmt.Errorf("%s: %w; run start %s first", profile, errNotRunning, profile)
	}
	port, up := running(ctx, dir)
	if !up {
		return nil, fmt.Errorf("%s is held by a Brave with no answering debugging port", profile)
	}
	return dialCDP(ctx, port)
}

// closeTabs closes the matching listed tabs and the popups they opened, and
// takes them off the list. A profile with a failure keeps its lines for a retry.
func closeTabs(ctx context.Context, l *tabList, match func(Tab) bool) error {
	roots := map[string]map[string]bool{}
	for _, t := range l.Tabs {
		if match(t) {
			if roots[t.Profile] == nil {
				roots[t.Profile] = map[string]bool{}
			}
			roots[t.Profile][t.ID] = true
		}
	}
	var errs []error
	for profile, ids := range roots {
		if err := closeInProfile(ctx, l, profile, ids); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", profile, err))
			continue
		}
		l.Tabs = slices.DeleteFunc(l.Tabs, func(t Tab) bool { return t.Profile == profile && ids[t.ID] })
	}
	return errors.Join(errs...)
}

func closeInProfile(ctx context.Context, l *tabList, profile string, roots map[string]bool) error {
	c, err := connect(ctx, profile)
	if errors.Is(err, errNotRunning) {
		return nil // the tabs went with the browser
	}
	if err != nil {
		return err
	}
	defer c.close()
	pages, err := c.pages(ctx)
	if err != nil {
		return err
	}
	// A popup listed in its own right (kept, or another owner's) stays, and so
	// does what it opened.
	listed := map[string]bool{}
	for _, t := range l.Tabs {
		listed[t.ID] = true
	}
	doomed := map[string]bool{}
	for id := range roots {
		doomed[id] = true
	}
	for grew := true; grew; {
		grew = false
		for _, p := range pages {
			if (doomed[p.Opener] || doomed[p.OpenerFrame]) && !doomed[p.ID] && !listed[p.ID] {
				doomed[p.ID], grew = true, true
			}
		}
	}
	for _, p := range pages {
		if doomed[p.ID] {
			if err := closeOne(ctx, c, p.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// closeOne never takes the profile's last tab: it opens a blank one first.
func closeOne(ctx context.Context, c *cdp, id string) error {
	pages, err := c.pages(ctx)
	if err != nil {
		return err
	}
	if !has(pages, id) {
		return nil
	}
	// An extension's or DevTools' page does not keep a window of the person's.
	if !slices.ContainsFunc(pages, func(p target) bool {
		return p.ID != id && !strings.HasPrefix(p.URL, "chrome-extension://") && !strings.HasPrefix(p.URL, "devtools://")
	}) {
		if _, err := c.open(ctx, "about:blank"); err != nil {
			return err
		}
	}
	if err := c.call(ctx, "Target.closeTarget", map[string]any{"targetId": id}, nil); err != nil {
		return err
	}
	// The close is not done when it is answered, and the next tab's "is this
	// the last one" must not count this one.
	for deadline := time.Now().Add(cdpTimeout); ; {
		pages, err := c.pages(ctx)
		if err != nil || !has(pages, id) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("tab %s did not close", id)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func has(pages []target, id string) bool {
	return slices.ContainsFunc(pages, func(p target) bool { return p.ID == id })
}

// NewTab says who a tab belongs to.
type NewTab struct {
	Profile, Owner string
	Keep           bool
	PID            int // 0 for a task's tab
}

func (n NewTab) tab(ctx context.Context, id string) (Tab, error) {
	t := Tab{Profile: n.Profile, ID: id, Owner: n.Owner, Added: time.Now().UTC(), Keep: n.Keep, PID: n.PID}
	if n.PID != 0 {
		if t.PIDStart = processStart(ctx, n.PID); t.PIDStart == "" {
			return t, fmt.Errorf("no running process %d", n.PID)
		}
	}
	return t, nil
}

// record saves the line, and registers a task's close-all. The list keeps no
// note of that: only the task's own stop list says whether the stop is there.
func (k *Keeper) record(ctx context.Context, l *tabList, save func() error, t Tab) error {
	l.Tabs = append(l.Tabs, t)
	if err := save(); err != nil {
		return err
	}
	if t.PID == 0 {
		if err := k.Register(ctx, t.Owner); err != nil {
			k.Warn(err.Error())
		}
	}
	return nil
}

// Open makes a background tab for the owner and returns its id.
func (k *Keeper) Open(ctx context.Context, n NewTab, url string) (id string, err error) {
	err = k.locked(ctx, func(l *tabList, save func() error) error {
		// Checked before the tab exists, so a bad --pid leaves nothing behind.
		t, err := n.tab(ctx, "")
		if err != nil {
			return err
		}
		c, err := connect(ctx, n.Profile)
		if err != nil {
			return err
		}
		defer c.close()
		if t.ID, err = c.open(ctx, url); err != nil {
			return err
		}
		if err := k.record(ctx, l, save, t); err != nil {
			// An unlisted tab would never be closed.
			return errors.Join(err, closeOne(ctx, c, t.ID))
		}
		id = t.ID
		return nil
	})
	return id, err
}

// Add records a tab that a driver made itself.
func (k *Keeper) Add(ctx context.Context, n NewTab, id string) error {
	return k.locked(ctx, func(l *tabList, save func() error) error {
		if i := find(l, id); i >= 0 {
			if l.Tabs[i].Owner != n.Owner {
				return fmt.Errorf("tab %s belongs to %s", id, l.Tabs[i].Owner)
			}
			l.Tabs[i].Keep = l.Tabs[i].Keep || n.Keep
			return nil
		}
		t, err := n.tab(ctx, id)
		if err != nil {
			return err
		}
		c, err := connect(ctx, n.Profile)
		if err != nil {
			return err
		}
		defer c.close()
		pages, err := c.pages(ctx)
		if err != nil {
			return err
		}
		if !has(pages, id) {
			return fmt.Errorf("%s has no tab %s", n.Profile, id)
		}
		return k.record(ctx, l, save, t)
	})
}

func find(l *tabList, id string) int {
	return slices.IndexFunc(l.Tabs, func(t Tab) bool { return t.ID == id })
}

func owned(l *tabList, owner, id string) (int, error) {
	i := find(l, id)
	switch {
	case i < 0:
		return 0, fmt.Errorf("tab %s is not listed, so it is left alone", id)
	case l.Tabs[i].Owner != owner:
		return 0, fmt.Errorf("tab %s belongs to %s", id, l.Tabs[i].Owner)
	}
	return i, nil
}

// Keep marks a tab to stay open after its owner ends.
func (k *Keeper) Keep(ctx context.Context, owner, id string) error {
	return k.locked(ctx, func(l *tabList, _ func() error) error {
		i, err := owned(l, owner, id)
		if err != nil {
			return err
		}
		l.Tabs[i].Keep = true
		return nil
	})
}

// Close closes one of the owner's tabs, kept or not, and its popups.
func (k *Keeper) Close(ctx context.Context, owner, id string) error {
	return k.locked(ctx, func(l *tabList, _ func() error) error {
		if _, err := owned(l, owner, id); err != nil {
			return err
		}
		return closeTabs(ctx, l, func(t Tab) bool { return t.ID == id })
	})
}

// List is the owner's lines.
func (k *Keeper) List(ctx context.Context, owner string) (tabs []Tab, err error) {
	err = k.locked(ctx, func(l *tabList, _ func() error) error {
		for _, t := range l.Tabs {
			if t.Owner == owner {
				tabs = append(tabs, t)
			}
		}
		return nil
	})
	return tabs, err
}

// CloseAll closes every unkept tab of the owner, with the popups each opened,
// and says how many listed tabs it closed, then hides the windows that were
// only waiting for other work to finish, and then the unlisted strays of hidden
// profiles nobody else is using. The hides run first so that the strays of a
// profile that just stopped being a window close in the same run.
func (k *Keeper) CloseAll(ctx context.Context, owner string) (closed int, strays []Strays, err error) {
	err = k.locked(ctx, func(l *tabList, save func() error) error {
		before := len(l.Tabs)
		err := closeTabs(ctx, l, func(t Tab) bool { return t.Owner == owner && !t.Keep })
		closed = before - len(l.Tabs)
		k.hideFreed(ctx, l, save)
		strays = k.closeStrays(ctx, l, owner)
		return err
	})
	return closed, strays, err
}
