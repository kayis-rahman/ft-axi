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
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "time/tzdata" // the history's day must not depend on the host's zone files

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// The names of the sources a snapshot reads beside each listing's status.
const (
	sourceReviews   = "reviews"
	sourceReleases  = "releases"
	sourceFeedback  = "testflight feedback"
	sourceCrashes   = "testflight crashes"
	sourceAppReview = "app review"
	sourceComments  = "comments"
	// Not a Source, but retried and logged by name like one.
	sourceVersions = "versions"
	sourceNumbers  = "numbers"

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
	Retry
	Source string `json:"source"`
	State  string `json:"state"`
	Why    string `json:"why,omitempty"`
	ReadAt string `json:"read_at,omitempty"`
	Stale  bool   `json:"stale,omitempty"`
	Items  []Item `json:"items"`
}

// Listing is one app on one store in a snapshot. While its status cannot be read,
// State is unread and Status, Detail and ReadAt stay those of the last read that
// worked, marked stale. A status never read is "unread".
type Listing struct {
	StoreStatus
	Retry
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
	Stale bool   `json:"stale,omitempty"`
	// Turn is "reply owed" or "waiting on Apple" while App Review has open
	// issues; it is also the end of Status.
	Turn string `json:"turn,omitempty"`
	// Pending names the Play releases that are not yet out, such as
	// "production IN_REVIEW"; it is also the end of Status.
	Pending string   `json:"pending,omitempty"`
	Sources []Source `json:"sources,omitempty"`
	// Versions is set for the App Store and Google Play only.
	Versions *Versions `json:"versions,omitempty"`
	// Numbers is set for the App Store, and for Google Play with a key.
	Numbers *Numbers `json:"numbers,omitempty"`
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
		if l.State == stateUnread {
			n++
		}
		for _, src := range l.Sources {
			if src.State == stateUnread {
				n++
			}
		}
		if l.Versions != nil && l.Versions.State == stateUnread {
			n++
		}
		if l.Numbers != nil && l.Numbers.State == stateUnread {
			n++
		}
	}
	return n
}

// anyRead reports whether at least one listing's status was read, which a Mac
// with no network does not manage.
func (s Snapshot) anyRead() bool {
	for _, l := range s.Stores {
		if l.State != stateUnread {
			return true
		}
	}
	return false
}

// Keeper keeps the snapshot, its history and what has been seen in Dir.
type Keeper struct {
	Dir  string
	Apps []settings.App
	// OurTesters are addresses counted as ours in TestFlight.
	OurTesters []string
	// Play is nil on a Mac with no Play key.
	Play *PlayAccess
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
	seen, err := k.seen()
	if err != nil {
		return Snapshot{}, err
	}
	now := k.Now().UTC().Truncate(time.Second)
	var jobs []job
	for _, spec := range listings(k.Apps) {
		jobs = append(jobs, job{spec: spec, old: before.listing(spec), want: func(string) bool { return true }})
	}
	results := k.readAll(ctx, jobs, now)
	snap := Snapshot{SavedAt: now.Format(time.RFC3339), Stores: make([]Listing, len(jobs))}
	for i, j := range jobs {
		snap.Stores[i], _ = merge(j, results[i], now, seen, false)
	}
	return snap, k.store(snap, seen, now)
}

// seen is when each item was first read.
func (k Keeper) seen() (map[string]string, error) {
	seen := map[string]string{}
	return seen, load(filepath.Join(k.Dir, seenFile), &seen)
}

func (k Keeper) store(snap Snapshot, seen map[string]string, now time.Time) error {
	day := now.In(k.Zone).Format("2006-01-02")
	// seen is written last: a read cut short shows an item as new again rather
	// than never.
	if err := save(filepath.Join(k.Dir, "history", day+".json"), snap); err != nil {
		return err
	}
	if err := save(k.Path(), snap); err != nil {
		return err
	}
	return save(filepath.Join(k.Dir, seenFile), seen)
}

func (s Snapshot) listing(spec listing) Listing {
	for _, l := range s.Stores {
		if l.App == spec.app && l.Store == spec.store {
			return l
		}
	}
	return Listing{}
}

var email = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)

// redact takes email addresses out of text a tester, a player or asc wrote.
func redact(s string) string { return email.ReplaceAllString(s, "[email removed]") }

// job is what to read of one listing, beside what the last snapshot holds of it.
type job struct {
	at   int
	spec listing
	old  Listing
	want pick
}

// result is what a job read. versions is nil when none were read. turn is set only
// when App Review messages were read, and pending only when Play releases were.
type result struct {
	status   *StoreStatus
	versions *Versions
	numbers  *Numbers
	sources  []Source
	turn     string
	pending  string
}

// readAll makes every job's reads at once, in the jobs' order.
func (k Keeper) readAll(ctx context.Context, jobs []job, now time.Time) []result {
	// Asked only when a Google Play source is read.
	token := sync.OnceValue(func() playToken { return newPlayToken(ctx, k.Play.KeyFile, now) })
	// Asked only when App Review messages are read.
	session := sync.OnceValue(func() *webSession { return newWebSession(ctx) })
	all := make([]result, len(jobs))
	var wait sync.WaitGroup
	for i, j := range jobs {
		wait.Add(1)
		go func() {
			defer wait.Done()
			l, r := j.spec, &all[i]
			// A page's source depends on whether the page is public.
			status := j.old.Status
			if j.want(statusRead) {
				s := readListing(ctx, l)
				r.status, status = &s, s.Status
			}
			switch l.store {
			case appStore:
				if j.want(sourceVersions) {
					r.versions = appStoreVersions(ctx, l.ascID)
				}
				if j.want(sourceNumbers) {
					r.numbers = testFlightNumbers(ctx, l.ascID, k.OurTesters)
				}
				r.sources, r.turn = appStoreSources(ctx, l.ascID, session, j.want)
			case googlePlay:
				if k.Play == nil {
					r.versions = &Versions{State: statePending, Why: pendingPlay}
					break
				}
				if r.status != nil && r.status.Status != statusUnread {
					r.status.Detail = "public page and Play key"
				}
				r.sources, r.pending, r.versions, r.numbers = playSources(ctx, *k.Play, l.playPackage, token, j.want)
			case itchIO:
				if j.want(sourceComments) {
					r.sources = pageSources(ctx, l, status, sourceComments, l.url, itchComments)
				}
			case tapTap:
				if j.want(sourceReviews) {
					r.sources = pageSources(ctx, l, status, sourceReviews, l.url+"/review", tapTapReviews(l.url))
				}
			}
		}()
	}
	wait.Wait()
	return all
}

// Read is one read a retry made: a listing's status when Source is empty.
type Read struct {
	App, Store, Source string
	// Why is empty for a read that worked.
	Why string
}

// merge puts what a job read over what was there. A read that failed keeps what
// the last one that worked showed. retrying keeps the reads not made.
func merge(j job, r result, now time.Time, seen map[string]string, retrying bool) (Listing, []Read) {
	old, l := j.old, j.old
	stamp := now.Format(time.RFC3339)
	oldBase := strings.TrimSuffix(old.Status, ", "+old.suffix())
	base := oldBase
	var made []Read
	if s := r.status; s != nil {
		l.App, l.Store, l.URL = s.App, s.Store, s.URL
		s.Detail = redact(s.Detail)
		if s.Status != statusUnread {
			l.StoreStatus, base = *s, s.Status
			l.State, l.Why, l.Stale, l.Retry = stateRead, "", false, Retry{}
		} else {
			l.State, l.Why, l.Retry = stateUnread, s.Detail, failedAt(now, old.Retry, retrying)
			l.Stale = oldBase != "" && oldBase != statusUnread
			if !l.Stale {
				l.StoreStatus, base = *s, s.Status
			}
		}
		made = append(made, Read{App: l.App, Store: l.Store, Why: l.Why})
	}

	if v := r.versions; v != nil {
		v.Why = redact(v.Why)
		var prior Versions
		if old.Versions != nil {
			prior = *old.Versions
		}
		switch v.State {
		case stateRead:
			v.ReadAt = stamp
		case stateUnread:
			v.ReadAt, v.Nightly, v.Production = prior.ReadAt, prior.Nightly, prior.Production
			v.Stale = prior.ReadAt != ""
			v.Retry = failedAt(now, prior.Retry, retrying)
		}
		l.Versions = v
		if retrying && v.State != statePending {
			made = append(made, Read{App: l.App, Store: l.Store, Source: sourceVersions, Why: v.Why})
		}
	}

	if n := r.numbers; n != nil {
		n.Why = redact(n.Why)
		var prior Numbers
		if old.Numbers != nil {
			prior = *old.Numbers
		}
		n.read(stamp, prior)
		if n.State == stateUnread {
			n.Retry = failedAt(now, prior.Retry, retrying)
		}
		l.Numbers = n
		if retrying {
			made = append(made, Read{App: l.App, Store: l.Store, Source: sourceNumbers, Why: n.Why})
		}
	}

	sources := r.sources
	if retrying {
		sources = slices.Clone(old.Sources)
		// A page no longer public has nothing to read.
		// Play's releases and reviews are read with the key, public or not.
		if r.status != nil && base == statusNotPublic && j.spec.ascID == "" && j.spec.playPackage == "" {
			sources = nil
		}
	}
	appReviewRead, releasesRead := false, false
	for n := range sources {
		src := &sources[n]
		if retrying {
			i := slices.IndexFunc(r.sources, func(x Source) bool { return x.Source == src.Source })
			if i < 0 {
				continue
			}
			*src = r.sources[i]
		}
		prior, _ := old.source(src.Source)
		src.Why = redact(src.Why)
		if src.State == stateRead {
			src.ReadAt = stamp
			appReviewRead = appReviewRead || src.Source == sourceAppReview
			releasesRead = releasesRead || src.Source == sourceReleases
		} else {
			src.ReadAt, src.Items = prior.ReadAt, slices.Clone(prior.Items)
			src.Stale = prior.ReadAt != ""
			src.Retry = failedAt(now, prior.Retry, retrying)
		}
		if src.Items == nil {
			src.Items = []Item{}
		}
		for i := range src.Items {
			it := &src.Items[i]
			it.Author, it.Title, it.Text = redact(it.Author), redact(it.Title), redact(it.Text)
			key := l.App + "|" + l.Store + "|" + src.Source + "|" + it.ID
			fresh := seen[key] == ""
			if fresh {
				seen[key] = stamp
			}
			it.FirstSeen, it.New = seen[key], fresh
		}
		if retrying {
			made = append(made, Read{App: l.App, Store: l.Store, Source: src.Source, Why: src.Why})
		}
	}
	l.Sources = sources

	// Whose turn it is comes from the App Review messages, and what is pending
	// from the Play releases. While those cannot be read, the last answer holds
	// for as long as the store's own status is the same one.
	moved := base != oldBase || l.Detail != old.Detail
	appReview, _ := l.source(sourceAppReview)
	switch {
	case appReviewRead:
		l.Turn = r.turn
	case appReview.State != stateRead && moved:
		l.Turn = ""
	}
	releases, _ := l.source(sourceReleases)
	switch {
	case releasesRead:
		l.Pending = r.pending
	case releases.State != stateRead && moved:
		l.Pending = ""
	}
	l.Status = base
	if s := l.suffix(); s != "" && base != statusUnread {
		l.Status += ", " + s
	}
	return l, made
}

// suffix is what Status says beyond the store's own answer. An App Store listing
// has only a Turn and a Google Play one only Pending.
func (l Listing) suffix() string { return l.Turn + l.Pending }

func (l Listing) source(name string) (Source, bool) {
	for _, src := range l.Sources {
		if src.Source == name {
			return src, true
		}
	}
	return Source{}, false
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
	var play *PlayAccess
	if file := cfg.PlayKeyFile; file != "" {
		if rest, ok := strings.CutPrefix(file, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return Keeper{}, err
			}
			file = filepath.Join(home, rest)
		}
		play = &PlayAccess{KeyFile: file, Bucket: cfg.PlayReportsBucket}
	}
	return Keeper{Dir: dir, Apps: cfg.Apps, OurTesters: cfg.OurTesters, Play: play, Zone: zone, Now: time.Now}, nil
}
