// The intent under test, as asked for the store status command: return each
// app's status on each store it is on, with when each was read, as
// machine-readable output; read the App Store through asc with automatic web
// sign-in off; without a Play key say only whether each Play page is public;
// never sign in, submit or publish. The program names no owner's apps: the
// settings file does.
//
// The page answers are the HTTP statuses real store pages gave, published and
// not.
package fmoutside

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

const (
	playAlpha = "https://play.google.com/store/apps/details?id=com.example.alpha"
	playBeta  = "https://play.google.com/store/apps/details?id=com.example.beta"
	playGamma = "https://play.google.com/store/apps/details?id=com.example.gamma"
	itchBeta  = "https://example.itch.io/beta"
	tapGamma  = "https://www.taptap.io/app/1000000003"
)

// web stands in for the stores' sites.
type web struct {
	mu       sync.Mutex
	status   map[string]int
	body     map[string]string
	requests []*http.Request
}

func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.requests = append(w.requests, r)
	code, known := w.status[r.URL.String()]
	if !known {
		// Anywhere a redirect leads answers, as a consent page does.
		code = http.StatusOK
	}
	res := &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(w.body[r.URL.String()])), Request: r}
	if code == http.StatusFound {
		res.Header.Set("Location", "https://consent.google.com/m")
	}
	return res, nil
}

func withStores(t *testing.T) (fixture, *web) {
	t.Helper()
	f := setup(t)
	t.Setenv("HOME", f.dir)
	settingstest.Write(t, f.dir, settingstest.Example())
	// One app's version differs, so a row cannot pass with another app's reading.
	f.write("asc-1000000002.stdout", edit(t, captured(t, "asc-review-status.json"), `"version": "1.0"`, `"version": "1.0.0"`))
	w := &web{status: map[string]int{playAlpha: 404, playBeta: 200, playGamma: 200, itchBeta: 200, tapGamma: 404}, body: map[string]string{}}
	real := http.DefaultTransport
	http.DefaultTransport = w
	t.Cleanup(func() { http.DefaultTransport = real })
	return f, w
}

func runStores(t *testing.T, wantCode int, args ...string) string {
	t.Helper()
	var out strings.Builder
	if code := command(append([]string{"stores"}, args...), &out); code != wantCode {
		t.Fatalf("exit %d, want %d; printed: %s", code, wantCode, out.String())
	}
	return out.String()
}

func TestStoresListsEveryStoreWithWhenItWasRead(t *testing.T) {
	withStores(t)
	before := time.Now().Add(-time.Second)
	out := runStores(t, 0, "--json")
	var got struct {
		Stores []map[string]string `json:"stores"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var rows []string
	for _, s := range got.Stores {
		at, err := time.Parse(time.RFC3339, s["read_at"])
		if err != nil || at.Before(before) || at.After(time.Now()) {
			t.Errorf("%s %s read_at %q is not the time of this read", s["app"], s["store"], s["read_at"])
		}
		rows = append(rows, strings.Join([]string{s["app"], s["store"], s["status"], s["detail"], s["url"]}, " | "))
	}
	const (
		apple = "submission UNRESOLVED_ISSUES submitted 2026-12-20T21:47:22.917Z"
		play  = "public page only; review and track state need a Play key"
	)
	want := []string{
		"Alpha | App Store | REJECTED | version 1.0, " + apple + " | https://apps.apple.com/app/id1000000001",
		"Alpha | Google Play | not public | " + play + " | " + playAlpha,
		"Beta | App Store | REJECTED | version 1.0.0, " + apple + " | https://apps.apple.com/app/id1000000002",
		"Beta | Google Play | public | " + play + " | " + playBeta,
		"Beta | itch.io | public | public page only | " + itchBeta,
		"Gamma | App Store | REJECTED | version 1.0, " + apple + " | https://apps.apple.com/app/id1000000003",
		"Gamma | Google Play | public | " + play + " | " + playGamma,
		"Gamma | TapTap | not public | public page only | " + tapGamma,
	}
	equal(t, strings.Join(rows, "\n")+"\n", strings.Join(want, "\n")+"\n")
}

// A store that did not answer must never read as "not public", or a redirect
// to a consent page as "public".
func TestStoresSaysUnreadWhenAStoreCannotBeRead(t *testing.T) {
	f, w := withStores(t)
	w.status[playBeta] = http.StatusFound
	w.status[tapGamma] = http.StatusTooManyRequests
	f.write("asc-1000000003.stderr", captured(t, "asc-unknown-app.txt"))
	out := regexp.MustCompile(`"\d{4}-\d\d-\d\dT[\d:]+Z",`).ReplaceAllString(runStores(t, 1), "READ_AT,")
	for _, want := range []string{
		"stores[8]{app,store,status,detail,read_at,url}:\n",
		"  Alpha,Google Play,not public,",
		`  Beta,Google Play,unread,the page answered HTTP 302,READ_AT,"` + playBeta + `"` + "\n",
		`  Gamma,App Store,unread,"asc: Error: review status: fetch app store versions: The specified resource does not exist: There is no resource of type 'apps' with id '1'",READ_AT,`,
		`  Gamma,TapTap,unread,the page answered HTTP 429,READ_AT,"` + tapGamma + `"` + "\n",
		"error: 3 of 8 listings not read\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestStoresOnlyReadsWithAutomaticWebSignInOff(t *testing.T) {
	// The caller's own setting must not be what keeps asc from signing in.
	t.Setenv("ASC_WEB_NO_AUTO_LOGIN", "0")
	f, w := withStores(t)
	runStores(t, 0)
	lines := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(f.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Split(strings.TrimSpace(string(raw)), "\n")
		slices.Sort(all)
		return strings.Join(all, "\n") + "\n"
	}
	equal(t, lines("calls"), "asc review status --app 1000000001 --output json\n"+
		"asc review status --app 1000000002 --output json\n"+
		"asc review status --app 1000000003 --output json\n")
	equal(t, lines("sign-in"), strings.Repeat("ASC_WEB_NO_AUTO_LOGIN=1\n", 3))
	for _, r := range w.requests {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("%s %s with %v is not a plain read", r.Method, r.URL, r.Header)
		}
	}
}

func TestStoresReadsNothingWithoutItsSettings(t *testing.T) {
	f, w := withStores(t)
	s := settingstest.Example()
	s.Stores = nil
	settingstest.Write(t, f.dir, s)
	out := runStores(t, 1, "--json")
	if !strings.Contains(out, `no \"stores\" section`) {
		t.Errorf("printed: %s", out)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "calls")); !os.IsNotExist(err) || len(w.requests) > 0 {
		t.Errorf("something was read: %v, %d pages", err, len(w.requests))
	}
}
