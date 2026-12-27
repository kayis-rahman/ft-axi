// The intent under test, as asked for the daily store read: a timer saves the
// snapshot once a day from 7:00 in Europe/Dublin, and a dry run reads nothing.
package fmstorestimer

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// web stands in for itch.io and counts what was asked of it.
type web struct {
	asked int
	down  bool
}

func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	w.asked++
	if w.down {
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func setup(t *testing.T) (*web, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	s := settingstest.Example()
	s.Stores = &settings.Stores{TimeZone: "Europe/Dublin", Apps: []settings.App{{Name: "Beta", ItchURL: "https://example.itch.io/beta"}}}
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
