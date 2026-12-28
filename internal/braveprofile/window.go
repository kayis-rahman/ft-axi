package braveprofile

import (
	"context"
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

// Window is a browser that an owner's show made visible. PID is the Brave it
// describes: a browser quit and started again by hand is nobody's window.
type Window struct {
	Profile string `json:"profile"`
	Owner   string `json:"owner"`
	PID     int    `json:"pid"`
	// Ended is set when the owner's task ended while others used the browser,
	// so it is hidden as soon as they are done.
	Ended bool `json:"ended,omitempty"`
}

// Switched describes what Show or Hide did.
type Switched struct {
	Result
	Window bool // whether it is now visible
	// Restarted says the running browser was closed and started again; the
	// three page counts are only set then.
	Restarted        bool
	Returned, Opened int
	// Reopened are the addresses Brave did not bring back and the tool opened.
	Reopened []string
}

// BusyError refuses a restart that would cut off other work.
type BusyError struct {
	Profile string
	Users   []string
}

func (e *BusyError) Error() string {
	return fmt.Sprintf("%s is in use, so nothing changed: %s", e.Profile, strings.Join(e.Users, "; "))
}

// isWindow reports whether the Brave holding the profile is visible.
func isWindow(ctx context.Context, pid int) (bool, error) {
	out, err := exec.CommandContext(ctx, "ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false, fmt.Errorf("read Brave's command line: %w", err)
	}
	return !strings.Contains(string(out), " --headless"), nil
}

// Mode is "window" or "hidden" for a running profile, "" when it is down or
// cannot be read.
func Mode(ctx context.Context, name string) string {
	dir, err := profileDir(name)
	if err != nil {
		return ""
	}
	pid := lockPID(dir)
	if pid == 0 {
		return ""
	}
	window, err := isWindow(ctx, pid)
	switch {
	case err != nil:
		return ""
	case window:
		return "window"
	}
	return "hidden"
}

func window(l *tabList, profile string) int {
	return slices.IndexFunc(l.Windows, func(w Window) bool { return w.Profile == profile })
}

func forget(l *tabList, profile string) {
	l.Windows = slices.DeleteFunc(l.Windows, func(w Window) bool { return w.Profile == profile })
}

// Show makes the profile's browser visible, and records that the owner's task
// end hides it again. A browser that was already a window on someone's word
// keeps that.
func (k *Keeper) Show(ctx context.Context, name, owner string, interrupt bool) (res *Switched, err error) {
	err = k.locked(ctx, func(l *tabList, save func() error) error {
		var failed error
		res, failed = k.switchTo(ctx, l, save, name, owner, true, interrupt)
		if res == nil || !res.Window {
			return failed
		}
		dir, err := profileDir(name)
		if err != nil {
			return errors.Join(failed, err)
		}
		pid := lockPID(dir)
		i := window(l, name)
		live := i >= 0 && l.Windows[i].PID == pid
		switch {
		case live && !l.Windows[i].Ended:
			return failed
		case !live && res.Reused:
			return failed // it was a window before any show
		}
		forget(l, name)
		l.Windows = append(l.Windows, Window{Profile: name, Owner: owner, PID: pid})
		if err := save(); err != nil {
			return errors.Join(failed, err)
		}
		if err := k.RegisterHide(ctx, name, owner); err != nil {
			k.Warn(err.Error())
		}
		return failed
	})
	return res, err
}

// Hide makes the profile's browser hidden.
func (k *Keeper) Hide(ctx context.Context, name, owner string, interrupt bool) (res *Switched, err error) {
	err = k.locked(ctx, func(l *tabList, save func() error) error {
		res, err = k.switchTo(ctx, l, save, name, owner, false, interrupt)
		if err == nil {
			forget(l, name)
		}
		return err
	})
	return res, err
}

// HideAtEnd is the task-close half of Show: it hides the browser only if this
// owner's show still stands. When others use the browser it stays a window
// until a later CloseAll finds it free, and the BusyError says who.
func (k *Keeper) HideAtEnd(ctx context.Context, name, owner string) (res *Switched, err error) {
	err = k.locked(ctx, func(l *tabList, save func() error) error {
		i := window(l, name)
		if i < 0 || l.Windows[i].Owner != owner {
			return nil
		}
		l.Windows[i].Ended = true
		res, err = k.hideEnded(ctx, l, save, l.Windows[i])
		return err
	})
	return res, err
}

func (k *Keeper) hideEnded(ctx context.Context, l *tabList, save func() error, w Window) (*Switched, error) {
	dir, err := profileDir(w.Profile)
	if err != nil {
		return nil, err
	}
	if lockPID(dir) != w.PID {
		forget(l, w.Profile)
		return nil, nil
	}
	res, err := k.switchTo(ctx, l, save, w.Profile, w.Owner, false, false)
	if err == nil {
		forget(l, w.Profile)
	}
	return res, err
}

// hideFreed retries the hides that other work held back.
func (k *Keeper) hideFreed(ctx context.Context, l *tabList, save func() error) {
	for _, w := range slices.Clone(l.Windows) {
		if !w.Ended {
			continue
		}
		var busy *BusyError
		if _, err := k.hideEnded(ctx, l, save, w); err != nil && !errors.As(err, &busy) {
			k.Warn(fmt.Sprintf("%s not hidden: %v", w.Profile, err))
		}
	}
}

// switchTo runs under the tab-list lock, which start takes too, so no other
// call opens a tab or starts the browser while it is down.
func (k *Keeper) switchTo(ctx context.Context, l *tabList, save func() error, name, owner string, show, interrupt bool) (*Switched, error) {
	dir, err := profileDir(name)
	if err != nil {
		return nil, err
	}
	pid := lockPID(dir)
	if pid == 0 {
		r, err := start(ctx, name, show)
		if err != nil {
			return nil, err
		}
		return &Switched{Result: *r, Window: show}, nil
	}
	port, up := running(ctx, dir)
	if !up {
		return nil, fmt.Errorf("%s is held by a Brave with no answering debugging port", name)
	}
	visible, err := isWindow(ctx, pid)
	if err != nil {
		return nil, err
	}
	res := &Switched{Result: Result{Profile: name, Port: port, URL: baseURL(port), Reused: true}, Window: show}
	c, err := dialCDP(ctx, port)
	if err != nil {
		return nil, err
	}
	defer c.close()
	pages, err := c.pages(ctx)
	if err != nil {
		return nil, err
	}
	pages = slices.DeleteFunc(pages, func(p target) bool { return !restorable(p.URL) })
	if visible == show {
		if show && len(pages) > 0 {
			return res, c.call(ctx, "Target.activateTarget", map[string]any{"targetId": pages[0].ID}, nil)
		}
		return res, nil
	}
	if !interrupt {
		if err := k.busy(ctx, l, name, owner, port, pages); err != nil {
			return nil, err
		}
	}
	// Checked before the quit: a start refused afterwards leaves no browser.
	if listed := Profiles[name].Port; listed != port {
		if _, up := Probe(ctx, listed); up {
			return nil, fmt.Errorf("port %d is taken by a Brave that does not hold profile %s", listed, name)
		}
	}
	// The restart cuts the owner's own helper off, and it cannot reconnect.
	if err := k.EndDriver(ctx, owner); err != nil {
		k.Warn(err.Error())
	}

	adoptPopups(l, name, pages)
	if err := quit(ctx, c, dir); err != nil {
		return nil, err
	}
	r, err := start(ctx, name, show)
	if err != nil {
		if !show {
			return nil, err
		}
		// A browser that cannot open a window must not be left down.
		hidden, again := start(ctx, name, false)
		if again != nil {
			return nil, errors.Join(err, fmt.Errorf("and it did not start hidden either: %w", again))
		}
		return nil, errors.Join(fmt.Errorf("no window: %w; %s is running hidden again", err, name),
			restore(ctx, l, save, name, pages, &Switched{Result: *hidden}))
	}
	res.Result, res.Reused, res.Restarted = *r, false, true
	return res, restore(ctx, l, save, name, pages, res)
}

// restorable leaves out pages that belong to Brave or an extension, which come
// and go on their own.
func restorable(url string) bool {
	return !strings.HasPrefix(url, "devtools://") && !strings.HasPrefix(url, "chrome-extension://")
}

// busy is the refusal that names other owners' open tabs and other programs
// attached to the debugging port, or nil.
func (k *Keeper) busy(ctx context.Context, l *tabList, name, owner string, port int, pages []target) error {
	count := map[string]int{}
	for _, t := range l.Tabs {
		if t.Profile == name && t.Owner != owner && has(pages, t.ID) {
			count[t.Owner]++
		}
	}
	var users []string
	for who, n := range count {
		users = append(users, fmt.Sprintf("%s has %d open tab(s)", who, n))
	}
	slices.Sort(users)
	clients, err := k.Clients(ctx, port, owner)
	if err != nil {
		return fmt.Errorf("cannot tell who is connected to %s: %w", name, err)
	}
	users = append(users, clients...)
	if len(users) == 0 {
		return nil
	}
	return &BusyError{Profile: name, Users: users}
}

// adoptPopups lists the popups of listed tabs under the same owner: a restart
// brings them back without their opener, which close-all follows.
func adoptPopups(l *tabList, profile string, pages []target) {
	for grew := true; grew; {
		grew = false
		for _, p := range pages {
			if find(l, p.ID) >= 0 {
				continue
			}
			i := find(l, p.Opener)
			if i < 0 {
				i = find(l, p.OpenerFrame)
			}
			if i >= 0 && l.Tabs[i].Profile == profile {
				t := l.Tabs[i]
				t.ID = p.ID
				l.Tabs, grew = append(l.Tabs, t), true
			}
		}
	}
}

// quit closes the browser through DevTools, which saves the session as a quit
// from the menu does, and waits until the profile is free.
func quit(ctx context.Context, c *cdp, dir string) error {
	pid := lockPID(dir)
	// Brave may drop the socket before it answers, so only its exit counts.
	closeErr := c.call(ctx, "Browser.close", map[string]any{}, nil)
	for deadline := time.Now().Add(quitTimeout); pid != 0 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) || lockPID(dir) != 0; {
		if time.Now().After(deadline) {
			return errors.Join(fmt.Errorf("Brave did not quit within %s", quitTimeout), closeErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	// Left behind by the Brave that wrote it, so a later start must not read it.
	if err := os.Remove(filepath.Join(dir, "DevToolsActivePort")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

var (
	quitTimeout = 30 * time.Second
	// Session restore adds tabs some time after the port answers.
	restoreTimeout = 15 * time.Second
	restoreSettled = time.Second
	restoreGivenUp = 3 * time.Second
)

// restored waits until the tabs stop changing, longer while an address is
// still missing.
func restored(ctx context.Context, c *cdp, want []target) ([]target, error) {
	var last []target
	since, deadline := time.Now(), time.Now().Add(restoreTimeout)
	for {
		now, err := c.pages(ctx)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(urls(now), urls(last)) {
			since, last = time.Now(), now
		}
		_, missing := match(want, now)
		quiet := time.Since(since)
		if quiet >= restoreGivenUp || (len(missing) == 0 && quiet >= restoreSettled) || time.Now().After(deadline) {
			return now, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func urls(pages []target) []string {
	u := make([]string, 0, len(pages))
	for _, p := range pages {
		u = append(u, p.URL)
	}
	slices.Sort(u)
	return u
}

// match pairs old tabs with new ones by address, each new one used once.
func match(old, now []target) (ids map[string]string, missing []target) {
	ids = map[string]string{}
	used := map[string]bool{}
	for _, o := range old {
		i := slices.IndexFunc(now, func(n target) bool { return n.URL == o.URL && !used[n.ID] })
		if i < 0 {
			missing = append(missing, o)
			continue
		}
		ids[o.ID], used[now[i].ID] = now[i].ID, true
	}
	return ids, missing
}

// restore puts the old pages back after a restart: it opens what Brave did not
// bring back, closes the blank tab the launch adds, and moves the tab list to
// the new ids.
func restore(ctx context.Context, l *tabList, save func() error, name string, old []target, res *Switched) error {
	c, err := dialCDP(ctx, res.Port)
	if err != nil {
		return err
	}
	defer c.close()
	now, err := restored(ctx, c, old)
	if err != nil {
		return err
	}
	ids, missing := match(old, now)
	res.Returned = len(ids)
	for _, m := range missing {
		id, err := c.open(ctx, m.URL)
		if err != nil {
			return fmt.Errorf("reopen %s: %w", m.URL, err)
		}
		ids[m.ID] = id
		res.Opened++
		res.Reopened = append(res.Reopened, m.URL)
	}
	used := map[string]bool{}
	for _, id := range ids {
		used[id] = true
	}
	for _, p := range now {
		if p.URL == "about:blank" && !used[p.ID] {
			if err := closeOne(ctx, c, p.ID); err != nil {
				return err
			}
		}
	}
	// A listed tab that was not open any more has no new id and drops out.
	l.Tabs = slices.DeleteFunc(l.Tabs, func(t Tab) bool { return t.Profile == name && ids[t.ID] == "" })
	for i, t := range l.Tabs {
		if t.Profile == name {
			l.Tabs[i].ID = ids[t.ID]
		}
	}
	return save()
}
