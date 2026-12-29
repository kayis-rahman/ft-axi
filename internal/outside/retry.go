package outside

import (
	"context"
	"slices"
	"time"
)

// retryGaps are the waits before the three retries of a failed read, each from
// the attempt before it: 5, 30 and 120 minutes after the first failure.
var retryGaps = []time.Duration{5 * time.Minute, 25 * time.Minute, 90 * time.Minute}

// Retry is when a failed read is made again. RetryAt is empty for a read that
// succeeded and for one that has had every retry.
type Retry struct {
	RetryAt string `json:"retry_at,omitempty"`
	Retried int    `json:"retried,omitempty"`
}

// failedAt schedules what follows a failed read at now: the first retry, or the
// one after old when this attempt was itself a retry.
func failedAt(now time.Time, old Retry, retrying bool) Retry {
	var r Retry
	if retrying {
		r.Retried = old.Retried + 1
	}
	if r.Retried < len(retryGaps) {
		// Whole minutes, so a launch job tick that is a moment early still counts.
		r.RetryAt = now.Truncate(time.Minute).Add(retryGaps[r.Retried]).Format(time.RFC3339)
	}
	return r
}

func (r Retry) due(now time.Time) bool {
	at, err := time.Parse(time.RFC3339, r.RetryAt)
	return err == nil && !now.Before(at)
}

// pick says which of one listing's reads to make: its status, named "", its
// versions and each source.
type pick func(name string) bool

const statusRead = ""

// duePick picks the reads of an earlier listing whose retry has come.
func duePick(l Listing, now time.Time) (want pick, any bool) {
	var names []string
	if l.due(now) {
		names = append(names, statusRead)
	}
	if l.Versions != nil && l.Versions.due(now) {
		names = append(names, sourceVersions)
	}
	if l.Numbers != nil && l.Numbers.due(now) {
		names = append(names, sourceNumbers)
	}
	for _, src := range l.Sources {
		if src.due(now) {
			names = append(names, src.Source)
		}
	}
	return func(name string) bool { return slices.Contains(names, name) }, len(names) > 0
}

// Due reports whether a failed read of the latest snapshot is to be made again.
func (k Keeper) Due() (bool, error) {
	s, err := k.Latest()
	if err != nil {
		return false, err
	}
	now := k.Now()
	specs := listings(k.Apps)
	for _, l := range s.Stores {
		if _, ok := find(specs, l); !ok {
			continue
		}
		if _, any := duePick(l, now); any {
			return true, nil
		}
	}
	return false, nil
}

func find(specs []listing, l Listing) (listing, bool) {
	i := slices.IndexFunc(specs, func(s listing) bool { return s.app == l.App && s.store == l.Store })
	if i < 0 {
		return listing{}, false
	}
	return specs[i], true
}

// Retry makes the reads of the latest snapshot that are due again, leaving
// everything else as it was, and saves it. The caller holds the lock. read and
// failed count the reads made and those that failed again.
func (k Keeper) Retry(ctx context.Context) (snap Snapshot, read []Read, err error) {
	before, err := k.Latest()
	if err != nil {
		return Snapshot{}, nil, err
	}
	now := k.Now().UTC().Truncate(time.Second)
	specs := listings(k.Apps)
	var jobs []job
	for i, l := range before.Stores {
		spec, known := find(specs, l)
		if !known {
			continue
		}
		if want, any := duePick(l, now); any {
			jobs = append(jobs, job{at: i, spec: spec, old: l, want: want})
		}
	}
	if len(jobs) == 0 {
		return before, nil, nil
	}
	results := k.readAll(ctx, jobs, now)
	snap = before
	snap.Stores = slices.Clone(before.Stores)
	seen, err := k.seen()
	if err != nil {
		return Snapshot{}, nil, err
	}
	for i, j := range jobs {
		l, made := merge(j, results[i], now, seen, true)
		snap.Stores[j.at] = l
		read = append(read, made...)
	}
	snap.SavedAt = now.Format(time.RFC3339)
	return snap, read, k.store(snap, seen, now)
}
