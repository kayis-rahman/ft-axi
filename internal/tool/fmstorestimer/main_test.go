// The intent under test, as asked for the daily store read: a timer saves the
// snapshot once a day from 7:00 in Europe/Dublin, and a dry run reads nothing.
// As asked later, it reads again only what failed, after 5, 30 and 120 minutes,
// and keeps the last known status while it fails.
package fmstorestimer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/outside"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// web stands in for itch.io and counts what was asked of it. down fails every
// request; broken fails those whose address holds it.
type web struct {
	asked  int
	down   bool
	broken string
}

func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	w.asked++
	if w.down || w.broken != "" && strings.Contains(r.URL.Path, w.broken) {
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

// setup writes settings for Beta and each of more, all on itch.io.
func setup(t *testing.T, more ...string) (*web, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	s := settingstest.Example()
	s.Stores = &settings.Stores{TimeZone: "Europe/Dublin", Apps: []settings.App{{Name: "Beta", ItchURL: "https://example.itch.io/beta"}}}
	for _, name := range more {
		s.Stores.Apps = append(s.Stores.Apps, settings.App{Name: name, ItchURL: "https://example.itch.io/" + strings.ToLower(name)})
	}
	settingstest.Write(t, home, s)
	w := &web{}
	real := http.DefaultTransport
	http.DefaultTransport = w
	t.Cleanup(func() { http.DefaultTransport = real })
	return w, filepath.Join(home, "Library", "Application Support", "fm-stores", "snapshot.json")
}

func tick(t *testing.T, at string, args ...string) string {
	t.Helper()
	now, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if code := run(append([]string{"tick"}, args...), func() time.Time { return now }, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	return out.String()
}

func TestSavesOnceADayFromSevenInDublin(t *testing.T) {
	w, snapshot := setup(t)
	// 7:00 in Dublin is 6:00 UTC in summer.
	tick(t, "2026-06-01T05:59:00Z")
	if _, err := os.Stat(snapshot); !os.IsNotExist(err) || w.asked != 0 {
		t.Fatalf("read before 7:00: %v, %d requests", err, w.asked)
	}
	tick(t, "2026-06-01T06:00:00Z")
	if _, err := os.Stat(snapshot); err != nil || w.asked != 1 {
		t.Fatalf("not saved at 7:00: %v, %d requests", err, w.asked)
	}
	tick(t, "2026-06-01T22:00:00Z")
	if w.asked != 1 {
		t.Errorf("read again the same day: %d requests", w.asked)
	}
	tick(t, "2026-06-02T06:05:00Z")
	if w.asked != 2 {
		t.Errorf("the next day: %d requests", w.asked)
	}
}

// A Mac that just woke may have no network yet.
func TestTriesAgainWhenNothingAtAllCouldBeRead(t *testing.T) {
	w, _ := setup(t)
	w.down = true
	out := tick(t, "2026-12-01T07:00:00Z")
	if !strings.Contains(out, "unread: Beta itch.io status:") {
		t.Errorf("the log does not say what failed: %s", out)
	}
	w.down = false
	tick(t, "2026-12-01T07:05:00Z")
	tick(t, "2026-12-01T07:10:00Z")
	if w.asked != 2 {
		t.Errorf("%d requests, want the failed read and one more", w.asked)
	}
}

func TestADryRunReadsAndWritesNothing(t *testing.T) {
	w, snapshot := setup(t)
	out := tick(t, "2026-12-01T07:00:00Z", "--dry-run")
	if !strings.Contains(out, "would read the stores") {
		t.Errorf("printed: %s", out)
	}
	if _, err := os.Stat(filepath.Dir(snapshot)); !os.IsNotExist(err) || w.asked != 0 {
		t.Errorf("a dry run touched something: %v, %d requests", err, w.asked)
	}
}

// listingIn is Beta's listing in the saved snapshot.
func listingIn(t *testing.T, snapshot string) outside.Listing {
	t.Helper()
	raw, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var s outside.Snapshot
	if err := json.Unmarshal(raw, &s); err != nil || len(s.Stores) == 0 || s.Stores[0].App != "Beta" {
		t.Fatalf("%v: %s", err, raw)
	}
	return s.Stores[0]
}

// ticks runs the launch job's tick every five minutes and returns the times of
// those that asked the store anything.
func ticks(t *testing.T, w *web, from, to string) []string {
	t.Helper()
	at, err := time.Parse(time.RFC3339, from)
	if err != nil {
		t.Fatal(err)
	}
	end, err := time.Parse(time.RFC3339, to)
	if err != nil {
		t.Fatal(err)
	}
	var read []string
	for ; !at.After(end); at = at.Add(5 * time.Minute) {
		before := w.asked
		tick(t, at.Format(time.RFC3339))
		if w.asked != before {
			read = append(read, at.Format("15:04"))
		}
	}
	return read
}

// The failing app is one of two: a read in which nothing at all answers is
// made again whole instead.
func TestAFailedReadIsRetriedThreeTimesAndKeepsTheLastStatus(t *testing.T) {
	w, snapshot := setup(t, "Delta")
	tick(t, "2026-12-01T07:00:00Z")
	w.broken = "beta"

	read := ticks(t, w, "2026-12-02T07:00:40Z", "2026-12-02T12:00:40Z")
	if want := "07:00 07:05 07:30 09:00"; strings.Join(read, " ") != want {
		t.Errorf("asked the store at %v, want %s", read, want)
	}
	l := listingIn(t, snapshot)
	got := fmt.Sprintf("%s, %s, stale %v, read at %s, retry at %q after %d", l.Status, l.State, l.Stale, l.ReadAt[:10], l.RetryAt, l.Retried)
	// The listing's own read time is the Mac's clock, not the timer's.
	want := fmt.Sprintf(`not public, unread, stale true, read at %s, retry at "" after 3`, time.Now().UTC().Format("2006-01-02"))
	if got != want {
		t.Errorf("snapshot holds %s, want %s", got, want)
	}

	// The next day's read starts the three retries again.
	if read := ticks(t, w, "2026-12-03T07:00:00Z", "2026-12-03T07:05:00Z"); len(read) != 2 {
		t.Errorf("the next day: asked at %v", read)
	}
}

func TestARetryThatWorksEndsTheRetries(t *testing.T) {
	w, snapshot := setup(t, "Delta")
	tick(t, "2026-12-01T07:00:00Z")
	w.broken = "beta"
	tick(t, "2026-12-02T07:00:00Z")
	w.broken = ""
	out := tick(t, "2026-12-02T07:05:00Z")
	if !strings.Contains(out, "0 failed again") {
		t.Errorf("the log: %s", out)
	}
	if l := listingIn(t, snapshot); l.State != "read" || l.Stale || l.Why != "" || l.RetryAt != "" {
		t.Errorf("after the retry: %+v", l)
	}
	if read := ticks(t, w, "2026-12-02T07:10:00Z", "2026-12-02T10:00:00Z"); len(read) != 0 {
		t.Errorf("read again at %v", read)
	}
}

func TestADryRunMakesNoRetry(t *testing.T) {
	w, snapshot := setup(t, "Delta")
	tick(t, "2026-12-01T07:00:00Z")
	w.broken = "beta"
	tick(t, "2026-12-02T07:00:00Z")
	before, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	asked := w.asked
	out := tick(t, "2026-12-02T07:05:00Z", "--dry-run")
	after, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "would read again what failed") || w.asked != asked || string(after) != string(before) {
		t.Errorf("a dry run: %d requests, printed %s", w.asked-asked, out)
	}
}
