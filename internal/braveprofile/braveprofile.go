// Package braveprofile starts Brave on one of the kept sign-in profiles with its
// own remote-debugging port, so agents can attach with CDP.
package braveprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// BravePath is the browser to launch; tests put a stand-in here.
var BravePath = "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"

// Profiles is where start puts each profile and how its window is labelled, and
// CacheDir the folder on another drive for their caches. Use fills both from the
// settings file. A Brave already running may answer on another port, so callers
// ask URL rather than read one.
var (
	Profiles = map[string]settings.Profile{}
	CacheDir string
)

// Use takes the settings' browser section.
func Use(b *settings.Browser) { Profiles, CacheDir = b.Profiles, b.CacheDir }

// Names lists the known profiles in a stable order.
func Names() []string {
	n := make([]string, 0, len(Profiles))
	for k := range Profiles {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// ProfileRoot is where the kept Brave user-data dirs are.
func ProfileRoot() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".local", "share", "fm-browser-profiles"), nil
}

// MoveCache returns where Brave should keep a closed profile's Cache and Code
// Cache, and deletes the profile's own copies, which Brave stops reading once
// told to cache elsewhere. "" with no error means offload is not there; it is never
// made, since that is how a missing drive is told apart.
//
// The result goes to --disk-cache-dir because a symlinked Cache folder does not
// work: Brave opens but writes nothing through the link.
func MoveCache(profileDir, offload string) (string, error) {
	if st, err := os.Stat(offload); err != nil || !st.IsDir() {
		return "", nil
	}
	cache := filepath.Join(offload, "brave-cache", filepath.Base(profileDir))
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	for _, n := range []string{"Cache", "Code Cache"} {
		if err := os.RemoveAll(filepath.Join(profileDir, "Default", n)); err != nil {
			return "", err
		}
	}
	return cache, nil
}

// Args builds Brave's command line. Headless keeps the window off screen; the
// profile's cookies still apply. userAgent, when not "", replaces the one a
// headless Brave sends (see hiddenUserAgent). It never passes flags that touch
// Brave's own default profile: --user-data-dir always points at the kept
// directory.
func Args(dir, cacheDir, userAgent string, port int, headed bool) []string {
	a := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + dir,
		"--no-first-run",
		"--no-default-browser-check",
		// macOS puts a background tab's renderer in its lowest priority band, where
		// on a busy computer one driver call can take over 10 s or lose the tab.
		"--disable-renderer-backgrounding",
	}
	if cacheDir != "" {
		a = append(a, "--disk-cache-dir="+cacheDir)
	}
	if !headed {
		a = append(a, "--headless=new")
		if userAgent != "" {
			a = append(a, "--user-agent="+userAgent)
		}
	}
	return append(a, "about:blank")
}

// Version is the part of /json/version we use.
type Version struct {
	Browser   string `json:"Browser"`
	UserAgent string `json:"User-Agent"`
}

var version = regexp.MustCompile(`(\d+)(\.\d+){3}`)

// hiddenUserAgent is what a Brave window of this --version output sends. A
// headless Brave calls itself HeadlessChrome instead, and x.com answers that
// with HTTP 403. Chromium fixes every part but the major version. "" when the
// output has no version.
//
// With --user-agent Brave sends empty Sec-CH-UA headers; x.com accepts that.
func hiddenUserAgent(versionOutput string) string {
	m := version.FindStringSubmatch(versionOutput)
	if m == nil {
		return ""
	}
	return "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + m[1] + ".0.0.0 Safari/537.36"
}

// warnHeadless tells the caller to show the window before using a site that
// refuses HeadlessChrome: a Brave keeps the user agent it started with.
func warnHeadless(res *Result, v *Version) {
	if !strings.Contains(v.UserAgent, "HeadlessChrome") {
		return
	}
	w := fmt.Sprintf("this hidden Brave calls itself HeadlessChrome, which x.com refuses with HTTP 403: run show %s --owner <key> before using X", res.Profile)
	if res.Warning != "" {
		w = res.Warning + "; " + w
	}
	res.Warning = w
}

// Probe reports whether a debugging endpoint answers on the port.
func Probe(ctx context.Context, port int) (*Version, bool) {
	return probeURL(ctx, fmt.Sprintf("http://127.0.0.1:%d", port))
}

func probeURL(ctx context.Context, base string) (*Version, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/json/version", nil)
	if err != nil {
		return nil, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var v Version
	if json.NewDecoder(resp.Body).Decode(&v) != nil || v.Browser == "" {
		return nil, false
	}
	return &v, true
}

// Result describes what Start did.
type Result struct {
	Profile string
	Port    int
	URL     string
	Reused  bool
	// Warning says why a launched Brave caches on the internal disk, or that
	// sites will refuse a hidden one.
	Warning string
}

// Start reuses the Brave that holds the profile, on whatever port it answers,
// and otherwise launches one detached so it outlives this command.
func Start(ctx context.Context, name string, headed bool) (*Result, error) {
	// A restart has the profile down for a moment; launching then would undo it.
	_, unlock, err := lockList()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return start(ctx, name, headed)
}

func start(ctx context.Context, name string, headed bool) (*Result, error) {
	profile, ok := Profiles[name]
	if !ok {
		return nil, fmt.Errorf("unknown profile %q (known: %v)", name, Names())
	}
	root, err := ProfileRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, name)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("profile directory %s not found", dir)
	}
	port := profile.Port
	res := &Result{Profile: name, Port: port, URL: baseURL(port)}
	if held, up := running(ctx, dir); up {
		res.Port, res.URL, res.Reused = held, baseURL(held), true
		if v, up := Probe(ctx, held); up {
			warnHeadless(res, v)
		}
		return res, nil
	}
	if ProfileLocked(dir) {
		return nil, fmt.Errorf("profile %s is open in a Brave with no answering debugging port; close that Brave first", name)
	}
	if _, up := Probe(ctx, port); up {
		return nil, fmt.Errorf("port %d is taken by a Brave that does not hold profile %s", port, name)
	}
	if profile.Label != "" {
		if err := ApplyLabel(dir, profile); err != nil {
			fmt.Fprintln(os.Stderr, "warning: label not applied:", err)
		}
	}
	var cache string
	if CacheDir != "" {
		cache, err = MoveCache(dir, CacheDir)
		switch {
		case err != nil:
			// The drive is an optimisation: a profile must open without it.
			res.Warning = fmt.Sprintf("cache stays on the internal disk: %v", err)
		case cache == "":
			res.Warning = "cache stays on the internal disk: " + CacheDir + " is not there"
		}
	}
	var userAgent string
	if !headed {
		// A failure leaves Brave's own, which warnHeadless reports.
		out, _ := exec.CommandContext(ctx, BravePath, "--version").Output()
		userAgent = hiddenUserAgent(string(out))
	}
	cmd := detached(BravePath, Args(dir, cache, userAgent, port, headed)...)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go cmd.Wait()
	for i := 0; i < 30; i++ {
		if v, up := Probe(ctx, port); up {
			if !headed {
				warnHeadless(res, v)
			}
			return res, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, errors.New("Brave did not open its debugging port within 30s")
}

// detached is a command that outlives its starter. The browser is shared between
// tasks, so it must not sit in one task's folder, where that task's cleanup
// would end it.
func detached(path string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// State is where a profile's Brave is, or would be started.
type State struct {
	Port int
	Up   bool
}

// Status reports, for every profile, whether a Brave holding it answers.
func Status(ctx context.Context) map[string]State {
	m := map[string]State{}
	for n, p := range Profiles {
		s := State{Port: p.Port}
		if dir, err := profileDir(n); err == nil {
			if held, up := running(ctx, dir); up {
				s = State{Port: held, Up: true}
			}
		}
		m[n] = s
	}
	return m
}
