package outside

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	_ "time/tzdata" // the history's day must not depend on the host's zone files

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// The names of the sources a snapshot reads beside each listing's status.
const (
	sourceReviews   = "reviews"
	sourceFeedback  = "testflight feedback"
	sourceCrashes   = "testflight crashes"
	sourceAppReview = "app review"
	sourceComments  = "comments"

	stateRead   = "read"
	stateUnread = "unread"

	snapshotFile = "snapshot.json"
	seenFile     = "seen.json"
)

// Item is one review, comment, piece of tester feedback or message. New is true
// only in the first snapshot that shows it.
type Item struct {
	ID        string `json:"id"`
	Date      string `json:"date,omitempty"`
	Author    string `json:"author,omitempty"`
	Rating    int    `json:"rating,omitempty"`
	Title     string `json:"title,omitempty"`
	Text      string `json:"text,omitempty"`
	Device    string `json:"device,omitempty"`
	FirstSeen string `json:"first_seen"`
	New       bool   `json:"new"`
}

// Source is what one place beside a listing's status showed. An unread source
// keeps the items of its last successful read, marked stale, and ReadAt stays
// the time of that read.
type Source struct {
	Source string `json:"source"`
	State  string `json:"state"`
	Why    string `json:"why,omitempty"`
	ReadAt string `json:"read_at,omitempty"`
	Stale  bool   `json:"stale,omitempty"`
	Items  []Item `json:"items"`
}

// Listing is one app on one store in a snapshot.
type Listing struct {
	StoreStatus
	// Turn is "reply owed" or "waiting on Apple" while App Review has open
	// issues; it is also the end of Status.
	Turn    string   `json:"turn,omitempty"`
	Sources []Source `json:"sources,omitempty"`
}

// Snapshot is the file a panel reads.
type Snapshot struct {
	SavedAt string    `json:"saved_at"`
	Stores  []Listing `json:"stores"`
}

// Unread counts what the snapshot could not read.
func (s Snapshot) Unread() int {
	n := 0
	for _, l := range s.Stores {
		if l.Status == statusUnread {
			n++
		}
		for _, src := range l.Sources {
			if src.State == stateUnread {
				n++
			}
		}
	}
	return n
}

// anyRead reports whether at least one listing's status was read, which a Mac
// with no network does not manage.
func (s Snapshot) anyRead() bool {
	for _, l := range s.Stores {
		if l.Status != statusUnread {
			return true
		}
	}
	return false
}

// Keeper keeps the snapshot, its history and what has been seen in Dir.
type Keeper struct {
	Dir  string
	Apps []settings.App
	// Zone names each history file's day.
	Zone *time.Location
	Now  func() time.Time
}

// Path is the latest snapshot's file.
func (k Keeper) Path() string { return filepath.Join(k.Dir, snapshotFile) }

// Latest is the saved snapshot; a zero one when none was saved.
func (k Keeper) Latest() (Snapshot, error) {
	var s Snapshot
	return s, load(k.Path(), &s)
}

func load(path string, v any) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// ErrBusy says another read holds the lock.
var ErrBusy = errors.New("another read is running")

// Lock holds the folder for one read at a time, so two cannot lose each other's
// seen items. With wait false a held lock is ErrBusy.
func (k Keeper) Lock(wait bool) (unlock func(), err error) {
	if err := os.MkdirAll(k.Dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(k.Dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// Done reports whether a snapshot with something in it was saved since t.
func (k Keeper) Done(t time.Time) (bool, error) {
	s, err := k.Latest()
	if err != nil || s.SavedAt == "" {
		return false, err
	}
	at, err := time.Parse(time.RFC3339, s.SavedAt)
	if err != nil {
		return false, fmt.Errorf("%s: %w", k.Path(), err)
	}
	return !at.Before(t) && s.anyRead(), nil
}

// Save reads every listing and its sources and saves the snapshot. The caller
// holds the lock. A source that cannot be read is in the snapshot and is not an
// error.
func (k Keeper) Save(ctx context.Context) (Snapshot, error) {
	before, err := k.Latest()
	if err != nil {
		return Snapshot{}, err
	}
	seen := map[string]string{}
	if err := load(filepath.Join(k.Dir, seenFile), &seen); err != nil {
		return Snapshot{}, err
	}
	now := k.Now().UTC().Truncate(time.Second)
	stamp := now.Format(time.RFC3339)
	snap := Snapshot{SavedAt: stamp, Stores: readAll(ctx, listings(k.Apps))}
	for i := range snap.Stores {
		l := &snap.Stores[i]
		l.Detail = redact(l.Detail)
		for j := range l.Sources {
			src := &l.Sources[j]
			src.Why = redact(src.Why)
			if src.State == stateRead {
				src.ReadAt = stamp
			} else if old, ok := before.source(l.App, l.Store, src.Source); ok {
				src.ReadAt, src.Items = old.ReadAt, old.Items
				src.Stale = old.ReadAt != ""
			}
			if src.Items == nil {
				src.Items = []Item{}
			}
			for n := range src.Items {
				it := &src.Items[n]
				it.Author, it.Title, it.Text = redact(it.Author), redact(it.Title), redact(it.Text)
				key := l.App + "|" + l.Store + "|" + src.Source + "|" + it.ID
				fresh := seen[key] == ""
				if fresh {
					seen[key] = stamp
				}
				it.FirstSeen, it.New = seen[key], fresh
			}
		}
	}
	day := now.In(k.Zone).Format("2006-01-02")
	// seen is written last: a read cut short shows an item as new again rather
	// than never.
	if err := save(filepath.Join(k.Dir, "history", day+".json"), snap); err != nil {
		return Snapshot{}, err
	}
	if err := save(k.Path(), snap); err != nil {
		return Snapshot{}, err
	}
	return snap, save(filepath.Join(k.Dir, seenFile), seen)
}

func (s Snapshot) source(app, store, name string) (Source, bool) {
	for _, l := range s.Stores {
		if l.App != app || l.Store != store {
			continue
		}
		for _, src := range l.Sources {
			if src.Source == name {
				return src, true
			}
		}
	}
	return Source{}, false
}

var email = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)

// redact takes email addresses out of text a tester, a player or asc wrote.
func redact(s string) string { return email.ReplaceAllString(s, "[email removed]") }

// readAll reads every listing at once, in the listings' order.
func readAll(ctx context.Context, each []listing) []Listing {
	// Asked only when an app is on the App Store.
	session := sync.OnceValue(func() *webSession { return newWebSession(ctx) })
	all := make([]Listing, len(each))
	var wait sync.WaitGroup
	for i, l := range each {
		wait.Add(1)
		go func() {
			defer wait.Done()
			all[i] = Listing{StoreStatus: readListing(ctx, l)}
			switch l.store {
			case appStore:
				all[i].Sources, all[i].Turn = appStoreSources(ctx, l.ascID, session())
				if all[i].Turn != "" && all[i].Status != statusUnread {
					all[i].Status += ", " + all[i].Turn
				}
			case itchIO:
				all[i].Sources = pageSources(ctx, l, all[i].Status, sourceComments, l.url, itchComments)
			case tapTap:
				all[i].Sources = pageSources(ctx, l, all[i].Status, sourceReviews, l.url+"/review", tapTapReviews(l.url))
			}
		}()
	}
	wait.Wait()
	return all
}

func source(name string, items []Item, err error) Source {
	if err != nil {
		return Source{Source: name, State: stateUnread, Why: err.Error()}
	}
	return Source{Source: name, State: stateRead, Items: items}
}

// KeeperDir is where the snapshot is kept.
func KeeperDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", "fm-stores"), nil
}

// NewKeeper keeps the settings' apps in this Mac's folder.
func NewKeeper(cfg *settings.Stores) (Keeper, error) {
	dir, err := KeeperDir()
	if err != nil {
		return Keeper{}, err
	}
	zone := time.Local
	if cfg.TimeZone != "" {
		if zone, err = time.LoadLocation(cfg.TimeZone); err != nil {
			return Keeper{}, fmt.Errorf("stores time_zone %q is not a zone such as Europe/London", cfg.TimeZone)
		}
	}
	return Keeper{Dir: dir, Apps: cfg.Apps, Zone: zone, Now: time.Now}, nil
}
