// The intent under test, as asked for the daily store read: retry only the
// source that failed, after 5, 30 and 120 minutes, and keep that source's last
// known status in the saved snapshot while it fails.
package fmoutside

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/outside"
	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// clockKeeper is the keeper the timer uses, on a clock the test moves.
func clockKeeper(t *testing.T, now *time.Time) outside.Keeper {
	t.Helper()
	cfg, err := settings.LoadStores()
	if err != nil {
		t.Fatal(err)
	}
	k, err := outside.NewKeeper(cfg)
	if err != nil {
		t.Fatal(err)
	}
	k.Now = func() time.Time { return *now }
	return k
}

func fullRead(t *testing.T, k outside.Keeper) outside.Snapshot {
	t.Helper()
	s, err := k.Save(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// retried makes the due retries and returns what was run and asked for them.
func retried(t *testing.T, k outside.Keeper, f fixture, w *web) (outside.Snapshot, string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(f.dir, "calls")); err != nil {
		t.Fatal(err)
	}
	w.requests = nil
	due, err := k.Due()
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := k.Retry(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var made []string
	for _, call := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if call != "" {
			made = append(made, strings.Split(call, " --sort")[0])
		}
	}
	for _, r := range w.requests {
		made = append(made, r.URL.String())
	}
	slices.Sort(made)
	if due != (len(made) > 0) {
		t.Errorf("due %v, but %d reads made", due, len(made))
	}
	return s, strings.Join(made, "\n") + "\n"
}

// untouched is every listing and source but the named ones.
func untouched(t *testing.T, s outside.Snapshot, but ...string) string {
	t.Helper()
	var b strings.Builder
	for _, l := range s.Stores {
		sources := l.Sources
		l.Sources = nil
		if slices.Contains(but, l.App+" "+l.Store+" versions") {
			l.Versions = nil
		}
		raw, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s\n", raw)
		for _, src := range sources {
			if slices.Contains(but, l.App+" "+src.Source) {
				continue
			}
			raw, err := json.Marshal(src)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%s\n", raw)
		}
	}
	return b.String()
}

func schedule(src outside.Source) string {
	return fmt.Sprintf("%s stale %v, retry at %q after %d\n", src.State, src.Stale, src.RetryAt, src.Retried)
}

func TestOnlyTheFailedSourceIsRetriedAndKeepsWhatItShowed(t *testing.T) {
	f, w := withSources(t)
	f.write("asc_reviews_list_1000000001.stdout", entry(t, "asc-reviews.json", reviewEntry))
	all := captured(t, "itch-comments.html")
	from, to := strings.Index(all, `<div id="post-18397868"`), strings.Index(all, `<div id="post-18113190"`)
	w.body[itchBeta] = all[:from] + all[to:]
	now := time.Date(2026, 12, 1, 7, 0, 20, 0, time.UTC)
	k := clockKeeper(t, &now)
	first := fullRead(t, k)

	// The next day one App Store list and one page fail, and a comment arrived.
	now = now.Add(24 * time.Hour)
	w.body[itchBeta] = all
	f.write("asc_reviews_list_1000000001.stderr", "Error: no network")
	w.status[tapReviewsGamma] = 500
	failed := fullRead(t, k)
	was := sourceOf(t, first, "Alpha", "App Store", "reviews")
	now0 := sourceOf(t, failed, "Alpha", "App Store", "reviews")
	equal(t, schedule(now0), `unread stale true, retry at "2026-12-02T07:05:00Z" after 0`+"\n")
	equal(t, rows(now0.Items), rows(was.Items))
	equal(t, now0.ReadAt+"\n", was.ReadAt+"\n")
	but := []string{"Alpha reviews", "Gamma reviews"}

	now = time.Date(2026, 12, 2, 7, 4, 0, 0, time.UTC)
	_, made := retried(t, k, f, w)
	equal(t, made, "\n")

	now = now.Add(time.Minute)
	s, made := retried(t, k, f, w)
	both := "asc reviews list --app 1000000001\n" + tapReviewsGamma + "\n"
	equal(t, made, both)
	equal(t, untouched(t, s, but...), untouched(t, failed, but...))
	equal(t, schedule(sourceOf(t, s, "Alpha", "App Store", "reviews")), `unread stale true, retry at "2026-12-02T07:30:00Z" after 1`+"\n")

	// The page answers again at the second retry; the list does not.
	now = time.Date(2026, 12, 2, 7, 30, 0, 0, time.UTC)
	w.status[tapReviewsGamma] = 200
	s, made = retried(t, k, f, w)
	equal(t, made, both)
	equal(t, schedule(sourceOf(t, s, "Gamma", "TapTap", "reviews")), `read stale false, retry at "" after 0`+"\n")
	equal(t, rows(sourceOf(t, s, "Gamma", "TapTap", "reviews").Items), rows(sourceOf(t, first, "Gamma", "TapTap", "reviews").Items))

	now = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	s, made = retried(t, k, f, w)
	equal(t, made, "asc reviews list --app 1000000001\n")
	last := sourceOf(t, s, "Alpha", "App Store", "reviews")
	equal(t, schedule(last), `unread stale true, retry at "" after 3`+"\n")
	equal(t, rows(last.Items), rows(was.Items))
	equal(t, last.ReadAt+"\n", was.ReadAt+"\n")

	now = now.Add(12 * time.Hour)
	_, made = retried(t, k, f, w)
	equal(t, made, "\n")
}

func TestAFailedStatusKeepsTheLastOneAndIsRetriedAlone(t *testing.T) {
	f, w := withSources(t)
	now := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	k := clockKeeper(t, &now)
	was := listingOf(t, fullRead(t, k), "Alpha", "App Store")

	now = now.Add(24 * time.Hour)
	f.write("asc_review_status_1000000001.stderr", "Error: no network")
	failed := listingOf(t, fullRead(t, k), "Alpha", "App Store")
	equal(t, strings.Join([]string{failed.Status, failed.Detail, failed.ReadAt, failed.State, failed.Why}, " | ")+"\n",
		strings.Join([]string{was.Status, was.Detail, was.ReadAt, "unread", "asc: Error: no network"}, " | ")+"\n")
	if !failed.Stale {
		t.Error("the kept status is not marked stale")
	}

	now = now.Add(5 * time.Minute)
	if err := os.Remove(filepath.Join(f.dir, "asc_review_status_1000000001.stderr")); err != nil {
		t.Fatal(err)
	}
	s, made := retried(t, k, f, w)
	equal(t, made, "asc review status --app 1000000001 --output json\n")
	l := listingOf(t, s, "Alpha", "App Store")
	equal(t, fmt.Sprintf("%s %s stale %v, retry at %q\n", l.Status, l.State, l.Stale, l.RetryAt), `REJECTED, waiting on Apple read stale false, retry at ""`+"\n")

	// Whose turn it was does not outlive the state it was said of.
	now = now.Add(24 * time.Hour)
	f.write("asc_web_auth_status.stdout", captured(t, "asc-web-auth-ended.json"))
	f.write("asc_review_status_1000000001.stdout", edit(t, captured(t, "asc-review-status.json"), `"state": "REJECTED"`, `"state": "READY_FOR_SALE"`))
	equal(t, listingOf(t, fullRead(t, k), "Alpha", "App Store").Status+"\n", "READY_FOR_SALE\n")
}
