package braveprofile

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Unlisted is a website tab on no list, and when a close-all first saw it.
// Brave records neither a tab's age nor who made it, so that first sight is
// what its day is counted from.
type Unlisted struct {
	Profile string    `json:"profile"`
	ID      string    `json:"id"`
	Seen    time.Time `json:"seen"`
}

// Strays counts the unlisted tabs a close-all closed in one profile.
type Strays struct {
	Profile         string
	Blank, Websites int
}

const strayAge = 24 * time.Hour

func blank(address string) bool {
	switch address {
	case "about:blank", "chrome://newtab/", "brave://newtab/", "chrome://new-tab-page/":
		return true
	}
	return false
}

// website reports a page from a server. Brave's own pages, files and data
// addresses are never closed for their age.
func website(address string) bool {
	return strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://")
}

// site is all of an address that status shows: paths, queries and titles can
// hold a person's data.
func site(address string) string {
	if blank(address) {
		return "blank"
	}
	u, err := url.Parse(address)
	switch {
	case err != nil || u.Scheme == "":
		return "other"
	case website(address):
		return u.Host
	}
	return u.Scheme + ":"
}

// unlisted leaves out listed tabs and the pages that are Brave's or an
// extension's own.
func unlisted(l *tabList, pages []target) []target {
	var u []target
	for _, p := range pages {
		if restorable(p.URL) && find(l, p.ID) < 0 {
			u = append(u, p)
		}
	}
	return u
}

// closeStrays closes, in each hidden profile no other work is using, the
// unlisted blank tabs and the unlisted website tabs first seen a day ago. It
// also starts that day for the website tabs it sees for the first time.
func (k *Keeper) closeStrays(ctx context.Context, l *tabList, owner string) []Strays {
	var done []Strays
	for _, name := range Names() {
		s, err := k.closeStraysIn(ctx, l, name, owner)
		if err != nil {
			k.Warn(fmt.Sprintf("unlisted tabs of %s left open: %v", name, err))
		}
		if s.Blank+s.Websites > 0 {
			done = append(done, s)
		}
	}
	return done
}

func (k *Keeper) closeStraysIn(ctx context.Context, l *tabList, name, owner string) (Strays, error) {
	res := Strays{Profile: name}
	dir, err := profileDir(name)
	if err != nil {
		return res, err
	}
	if !ProfileLocked(dir) {
		l.Unlisted = slices.DeleteFunc(l.Unlisted, func(u Unlisted) bool { return u.Profile == name })
		return res, nil
	}
	port, up := running(ctx, dir)
	if !up {
		return res, nil
	}
	c, err := dialCDP(ctx, port)
	if err != nil {
		return res, err
	}
	defer c.close()
	pages, err := c.pages(ctx)
	if err != nil {
		return res, err
	}
	strays := unlisted(l, pages)

	seen := map[string]time.Time{}
	for _, u := range l.Unlisted {
		if u.Profile == name {
			seen[u.ID] = u.Seen
		}
	}
	l.Unlisted = slices.DeleteFunc(l.Unlisted, func(u Unlisted) bool { return u.Profile == name })
	now := time.Now().UTC()
	for _, p := range strays {
		if website(p.URL) {
			if seen[p.ID].IsZero() {
				seen[p.ID] = now
			}
			l.Unlisted = append(l.Unlisted, Unlisted{Profile: name, ID: p.ID, Seen: seen[p.ID]})
		}
	}

	// A window may have a person looking at it, so any tab in it stays.
	if Mode(ctx, name) != "hidden" {
		return res, nil
	}
	for _, t := range l.Tabs {
		if t.Profile == name && t.Owner != owner && !t.Keep && has(pages, t.ID) {
			return res, nil
		}
	}
	clients, err := k.Clients(ctx, port, owner)
	if err != nil {
		return res, fmt.Errorf("cannot tell who is connected: %w", err)
	}
	if len(clients) > 0 {
		return res, nil
	}
	// A popup of an open tab is that tab's, a kept sign-in's included.
	popup := func(p target) bool { return has(pages, p.Opener) || has(pages, p.OpenerFrame) }
	// Websites go first, so that a blank tab can be the one that stays.
	for _, p := range strays {
		if website(p.URL) && !popup(p) && now.Sub(seen[p.ID]) >= strayAge {
			if err := closeOne(ctx, c, p.ID); err != nil {
				return res, err
			}
			res.Websites++
		}
	}
	for _, p := range strays {
		if !blank(p.URL) || popup(p) {
			continue
		}
		open, err := c.pages(ctx)
		if err != nil {
			return res, err
		}
		// Closing the only tab would just open another blank one in its place.
		if !slices.ContainsFunc(open, func(o target) bool { return o.ID != p.ID && restorable(o.URL) }) {
			continue
		}
		if err := closeOne(ctx, c, p.ID); err != nil {
			return res, err
		}
		res.Blank++
	}
	return res, nil
}

// UnlistedSites names, by site alone, each open tab of the profile's running
// Brave that is on no list. It only reads: it takes no lock and changes nothing.
func UnlistedSites(ctx context.Context, name string) ([]string, error) {
	dir, err := profileDir(name)
	if err != nil {
		return nil, err
	}
	port, up := running(ctx, dir)
	if !up {
		return nil, nil
	}
	l, err := readList()
	if err != nil {
		return nil, err
	}
	c, err := dialCDP(ctx, port)
	if err != nil {
		return nil, err
	}
	defer c.close()
	pages, err := c.pages(ctx)
	if err != nil {
		return nil, err
	}
	var sites []string
	for _, p := range unlisted(l, pages) {
		sites = append(sites, site(p.URL))
	}
	slices.Sort(sites)
	return sites, nil
}
