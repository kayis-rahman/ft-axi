package braveprofile

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// Intent: Brave must use the kept dir, never its default profile.
func TestArgs(t *testing.T) {
	a := strings.Join(Args("/p/work", "", "", 9253, false), " ")
	for _, w := range []string{"--remote-debugging-port=9253", "--user-data-dir=/p/work", "--headless=new", "--remote-debugging-address=127.0.0.1"} {
		if !strings.Contains(a, w) {
			t.Errorf("missing %s in %s", w, a)
		}
	}
	if strings.Contains(strings.Join(Args("/p/work", "", "", 9253, true), " "), "--headless") {
		t.Error("headed run must not be headless")
	}
}

// Intent: X still loads in a Brave restarted hidden: it refuses a user agent
// that says HeadlessChrome. The input is what Brave --version printed.
func TestHiddenUserAgent(t *testing.T) {
	ua := hiddenUserAgent("Brave Browser 159.1.101.68 \n")
	want := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
	if ua != want {
		t.Fatalf("user agent = %q, want %q", ua, want)
	}
	if a := Args("/p/work", "", ua, 9253, false); !slices.Contains(a, "--user-agent="+want) {
		t.Errorf("hidden Brave not given it: %q", a)
	}
	// A window sends the right one itself.
	if a := strings.Join(Args("/p/work", "", ua, 9253, true), " "); strings.Contains(a, "--user-agent") {
		t.Errorf("window given a user agent: %s", a)
	}
}

// Intent: reuse a running Brave rather than launch a second one.
func TestProbe(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"Browser":"Chrome/150.0","webSocketDebuggerUrl":"ws://x"}`))
	}))
	defer ok.Close()
	if v, up := probeURL(context.Background(), ok.URL); !up || v.Browser != "Chrome/150.0" {
		t.Fatalf("probe = %v %v", v, up)
	}
	bad := httptest.NewServer(http.NotFoundHandler())
	defer bad.Close()
	if _, up := probeURL(context.Background(), bad.URL); up {
		t.Fatal("404 endpoint counted as up")
	}
}

// Intent: never launch a second Brave on a profile another Brave holds.
func TestProfileLocked(t *testing.T) {
	d := t.TempDir()
	if ProfileLocked(d) {
		t.Fatal("no lock but reported locked")
	}
	os.Symlink("host-"+strconv.Itoa(os.Getpid()), filepath.Join(d, "SingletonLock"))
	if !ProfileLocked(d) {
		t.Fatal("live pid lock not detected")
	}
	d2 := t.TempDir()
	os.Symlink("host-2147483646", filepath.Join(d2, "SingletonLock"))
	if ProfileLocked(d2) {
		t.Fatal("stale lock reported locked")
	}
}

// realProfile lays out the files of a kept profile that matter here.
func realProfile(t *testing.T) string {
	d := filepath.Join(t.TempDir(), "work")
	for _, f := range []string{
		"Default/Cache/Cache_Data/index",
		"Default/Code Cache/js/index",
		"Default/Cookies",
		"Default/Login Data",
		"Local State",
	} {
		p := filepath.Join(d, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func files(t *testing.T, d string) []string {
	var got []string
	err := filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			r, _ := filepath.Rel(d, p)
			got = append(got, r)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Intent (the browser-cache move): kept profiles cache on the named other
// drive, the old caches are freed, and sign-ins stay as they are.
func TestMoveCacheToDrive(t *testing.T) {
	profile, offload := realProfile(t), t.TempDir()
	cache, err := MoveCache(profile, offload)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(offload, "brave-cache", "work"); cache != want {
		t.Fatalf("cache dir = %q, want %q", cache, want)
	}
	if st, err := os.Stat(cache); err != nil || !st.IsDir() {
		t.Fatalf("cache dir not made: %v", err)
	}
	if got, want := files(t, profile), []string{"Default/Cookies", "Default/Login Data", "Local State"}; !slices.Equal(got, want) {
		t.Errorf("profile holds %q, want %q", got, want)
	}
	if a := Args(profile, cache, "", 9252, false); !slices.Contains(a, "--disk-cache-dir="+cache) {
		t.Errorf("Brave not told to cache on the drive: %q", a)
	}
}

// Intent (same ask): with the drive not mounted the profile still opens, keeping
// its caches where they are and creating nothing where the drive would be.
func TestMoveCacheWithoutDrive(t *testing.T) {
	profile, offload := realProfile(t), filepath.Join(t.TempDir(), "missing drive", "offload")
	before := files(t, profile)
	cache, err := MoveCache(profile, offload)
	if err != nil || cache != "" {
		t.Fatalf("MoveCache = %q, %v; want no cache dir and no error", cache, err)
	}
	if got := files(t, profile); !slices.Equal(got, before) {
		t.Errorf("profile holds %q, want %q", got, before)
	}
	if _, err := os.Stat(offload); !os.IsNotExist(err) {
		t.Errorf("made %s", offload)
	}
	if a := strings.Join(Args(profile, cache, "", 9252, false), " "); strings.Contains(a, "--disk-cache-dir") {
		t.Errorf("cache flag without a drive: %s", a)
	}
}

// Intent: never erase sign-ins or cookies: labelling changes only
// name and colour keys and keeps everything else in both files.
func TestApplyLabelKeepsOtherData(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Default"), 0o755)
	prefs := `{"profile":{"name":"Personal","avatar_index":26,"password_account_storage_settings":{"x":1}},"browser":{"theme":{"color_scheme2":0}},"signin":{"allowed":true}}`
	state := `{"profile":{"info_cache":{"Default":{"name":"Personal","gaia_id":"keepme"}}},"other":1}`
	os.WriteFile(filepath.Join(dir, "Default", "Preferences"), []byte(prefs), 0o600)
	os.WriteFile(filepath.Join(dir, "Local State"), []byte(state), 0o600)
	label := settings.Profile{Port: 9301, Label: "Example - Work", Colour: "#1A73E8"}
	if err := ApplyLabel(dir, label); err != nil {
		t.Fatal(err)
	}
	p, _ := readJSON(filepath.Join(dir, "Default", "Preferences"))
	if sub(p, "profile")["name"] != "Example - Work" {
		t.Errorf("label not written: %v", p["profile"])
	}
	if sub(sub(p, "profile"), "password_account_storage_settings")["x"] != float64(1) || sub(p, "signin")["allowed"] != true {
		t.Errorf("unrelated prefs lost: %v", p)
	}
	if sub(sub(p, "browser"), "theme")["color_scheme2"] != float64(0) || sub(sub(p, "browser"), "theme")["user_color2"] != float64(int32(-0xE58C18)) {
		t.Errorf("theme wrong: %v", sub(p, "browser"))
	}
	s, _ := readJSON(filepath.Join(dir, "Local State"))
	e := sub(sub(sub(s, "profile"), "info_cache"), "Default")
	if e["gaia_id"] != "keepme" || e["name"] != "Example - Work" || s["other"] != float64(1) {
		t.Errorf("local state wrong: %v", s)
	}
}

// Intent: a browser in use, such as one mid sign-up, is left alone: a profile held by a running Brave is never rewritten.
func TestApplyLabelRefusesRunningProfile(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Default"), 0o755)
	os.WriteFile(filepath.Join(dir, "Default", "Preferences"), []byte(`{}`), 0o600)
	os.WriteFile(filepath.Join(dir, "Local State"), []byte(`{}`), 0o600)
	os.Symlink(fmt.Sprintf("host-%d", os.Getpid()), filepath.Join(dir, "SingletonLock"))
	if err := ApplyLabel(dir, settings.Profile{Port: 9301, Label: "Example - Work", Colour: "#1A73E8"}); err == nil {
		t.Fatal("expected refusal")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "Default", "Preferences"))
	if string(b) != "{}" {
		t.Errorf("preferences changed: %s", b)
	}
}

func TestDetachedDoesNotSitInItsStartersFolder(t *testing.T) {
	t.Chdir(t.TempDir())
	out, err := detached("/bin/pwd").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "/" {
		t.Fatalf("started in %s, not /", got)
	}
}
