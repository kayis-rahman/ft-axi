package fmbraveprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/braveprofile"

	"github.com/coder/websocket"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// The test binary also stands in for the app's stops tool and for a running
// script, so no test needs a script file.
func TestMain(m *testing.M) {
	standIn()
	if filepath.Base(os.Args[0]) == stopsTool {
		if os.Args[1] == "list" {
			listStops()
		}
		b, _ := json.Marshal(os.Args[1:])
		f, err := os.OpenFile(os.Getenv("FM_TEST_STOPS_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			os.Exit(1)
		}
		f.Write(append(b, '\n'))
		f.Close()
		if os.Getenv("FM_TEST_STOPS_FAIL") != "" {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("FM_TEST_SLEEP") != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// listStops answers as the app's stops tool lists what was added to the log.
func listStops() {
	if os.Getenv("FM_TEST_STOPS_FAIL") != "" {
		os.Exit(1)
	}
	data, _ := os.ReadFile(os.Getenv("FM_TEST_STOPS_LOG"))
	var rows []string
	for line := range strings.Lines(string(data)) {
		var c []string // add --label <label> <command>
		if json.Unmarshal([]byte(line), &c) == nil && len(c) == 4 {
			rows = append(rows, fmt.Sprintf("  s%d,%s,%s\n", len(rows)+1, c[2], c[3]))
		}
	}
	fmt.Printf("stops[%d]{id,label,command}:\n%s", len(rows), strings.Join(rows, ""))
	os.Exit(0)
}

// brave is a throwaway headless Brave on a throwaway profile named like a kept
// one, on a port it picks, so no real profile or port is touched.
type brave struct {
	t    *testing.T
	port int
	cmd  *exec.Cmd
	log  string // what the stand-in stops tool was called with
}

// testHome gives the test its own HOME and stops tool.
func testHome(t *testing.T) (home, log string) {
	home = t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settingstest.Example())
	// close-all ends the owner's agent-browser session: never a real task's.
	// Unix socket paths are short, so not under the long test HOME.
	sockets, err := os.MkdirTemp("", "ab")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockets) })
	t.Setenv("AGENT_BROWSER_SOCKET_DIR", sockets)
	bin := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(bin, stopsTool)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	log = filepath.Join(home, "stops.log")
	t.Setenv("FM_TEST_STOPS_LOG", log)
	return home, log
}

func startBrave(t *testing.T) *brave {
	if _, err := os.Stat(braveprofile.BravePath); err != nil {
		t.Skip("Brave is not installed")
	}
	home, log := testHome(t)
	dir := filepath.Join(home, ".local", "share", "fm-browser-profiles", "work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The mock keychain keeps a fresh profile out of the person's Keychain.
	args := append(braveprofile.Args(dir, "", "", 0, false), "--use-mock-keychain", "--password-store=basic")
	cmd := exec.Command(braveprofile.BravePath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	b := &brave{t: t, cmd: cmd, log: log}
	t.Cleanup(b.stop)
	b.wait(func() bool {
		data, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
		if err != nil {
			return false
		}
		first, _, _ := strings.Cut(string(data), "\n")
		b.port, _ = strconv.Atoi(first)
		return b.port != 0
	}, "Brave to write its port")
	b.wait(func() bool { return len(b.pages()) == 1 }, "the first tab")
	return b
}

func (b *brave) stop() {
	if b.cmd == nil {
		return
	}
	syscall.Kill(-b.cmd.Process.Pid, syscall.SIGTERM)
	done := make(chan struct{})
	go func() { b.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
	// Helpers outlive the browser process briefly and still write the profile.
	for i := 0; i < 500 && syscall.Kill(-b.cmd.Process.Pid, 0) == nil; i++ {
		if i == 250 {
			syscall.Kill(-b.cmd.Process.Pid, syscall.SIGKILL)
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.cmd = nil
}

func (b *brave) wait(ok func() bool, what string) {
	b.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

type page struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	Socket string `json:"webSocketDebuggerUrl"`
	Title  string `json:"title"`
}

// pages reads the tabs over HTTP, not through the code under test.
func (b *brave) pages() map[string]page {
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", b.port))
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var all []page
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		return nil
	}
	m := map[string]page{}
	for _, p := range all {
		if p.Type == "page" {
			m[p.ID] = p
		}
	}
	return m
}

func (b *brave) ids() []string {
	var ids []string
	for id := range b.pages() {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (b *brave) wantTabs(ids ...string) {
	b.t.Helper()
	sort.Strings(ids)
	if got := b.ids(); !slices.Equal(got, ids) {
		b.t.Errorf("open tabs = %v, want %v", got, ids)
		for id, p := range b.pages() {
			b.t.Log(id, p.URL)
		}
	}
}

// send makes one DevTools call on a socket, as a driver would.
func (b *brave) send(socket, method string, params map[string]any) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, socket, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	defer conn.CloseNow()
	msg, _ := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
		b.t.Fatal(err)
	}
	if _, _, err := conn.Read(ctx); err != nil {
		b.t.Fatal(err)
	}
}

// popup has the tab open a popup, as a sign-in or share button does.
func (b *brave) popup(opener, url string) string {
	b.t.Helper()
	before := b.ids()
	b.send(b.pages()[opener].Socket, "Runtime.evaluate",
		map[string]any{"expression": fmt.Sprintf("window.open(%q, '_blank', 'popup') && 1", url), "userGesture": true})
	var id string
	b.wait(func() bool {
		for got, p := range b.pages() {
			if !slices.Contains(before, got) && p.URL == url {
				id = got
			}
		}
		return id != ""
	}, "the popup "+url)
	return id
}

// rawClose closes a tab around the keeper, as a driver would.
func (b *brave) rawClose(id string) {
	b.t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/close/%s", b.port, id))
	if err != nil {
		b.t.Fatal(err)
	}
	resp.Body.Close()
	b.wait(func() bool { _, ok := b.pages()[id]; return !ok }, "tab "+id+" to close")
}

func cli(args ...string) (string, string, error) {
	var out, warn bytes.Buffer
	var err error
	if run(context.Background(), append([]string{"tab"}, args...), &out, &warn) != 0 {
		err = errors.New(out.String())
	}
	return strings.TrimSpace(out.String()), warn.String(), err
}

func must(t *testing.T, args ...string) string {
	t.Helper()
	out, warn, err := cli(args...)
	if err != nil || warn != "" {
		t.Fatalf("tab %v: %v %s", args, err, warn)
	}
	return out
}

// stops reads the calls the stand-in stops tool got.
func stops(t *testing.T, log string) [][]string {
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c []string
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

func site(t *testing.T) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<title>page</title>")
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// Intent (the approved plan, the tab-list part): at task end only the
// owner's unkept tabs and the popups they opened close; kept tabs, other
// owners' tabs and tabs never listed stay.
func TestCloseAllClosesOnlyTheOwnersTabsAndPopups(t *testing.T) {
	b, url := startBrave(t), site(t)
	first := b.ids()[0]

	one := must(t, "open", "work", url+"/one", "--owner", "A")
	gone := must(t, "open", "work", url+"/gone", "--owner", "A")
	kept := must(t, "open", "work", url+"/kept", "--owner", "A", "--keep")
	later := must(t, "open", "work", url+"/later", "--owner", "A")
	must(t, "keep", later, "--owner", "A")
	other := must(t, "open", "work", url+"/other", "--owner", "B")
	b.wait(func() bool {
		p := b.pages()
		return p[one].URL == url+"/one" && p[gone].URL == url+"/gone" && p[kept].URL == url+"/kept" && p[other].URL == url+"/other"
	}, "the pages to load")

	popup := b.popup(one, url+"/popup")
	b.popup(popup, url+"/popup-of-popup")
	b.popup(gone, url+"/orphan")
	b.rawClose(gone) // the driver closed the opener itself
	ofKept := b.popup(kept, url+"/of-kept")
	ofOther := b.popup(other, url+"/of-other")
	listedPopup := b.popup(one, url+"/b-takes-this")
	must(t, "add", "work", listedPopup, "--owner", "B")

	must(t, "close-all", "--owner", "A")
	b.wantTabs(first, kept, later, other, ofKept, ofOther, listedPopup)

	if got := must(t, "list", "--owner", "A"); got != listed("A", kept+",work,kept", later+",work,kept") {
		t.Errorf("A's list = %q", got)
	}
	if got := must(t, "list", "--owner", "B"); got != listed("B", other+",work,closes", listedPopup+",work,closes") {
		t.Errorf("B's list = %q", got)
	}

	// Each owner's first tab, and only that one, registered its task-close stop.
	exe, _ := os.Executable()
	want := [][]string{
		{"add", "--label", "close browser tabs of A", "'" + exe + "' tab close-all --owner 'A'"},
		{"add", "--label", "close browser tabs of B", "'" + exe + "' tab close-all --owner 'B'"},
	}
	if got := stops(t, b.log); !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("stops = %q, want %q", got, want)
	}
}

// Intent (same plan): a profile's last tab is replaced by a blank one and the
// browser is never quit.
func TestLastTabIsReplacedByABlankOne(t *testing.T) {
	for _, verb := range []string{"close-all", "close"} {
		t.Run(verb, func(t *testing.T) {
			b := startBrave(t)
			first := b.ids()[0]
			a := must(t, "open", "work", "--owner", "A")
			c := must(t, "open", "work", "--owner", "A")
			b.rawClose(first)

			if verb == "close" {
				must(t, "close", a, "--owner", "A")
				b.wantTabs(c)
				must(t, "close", c, "--owner", "A")
			} else {
				must(t, "close-all", "--owner", "A")
			}

			left := b.pages()
			if len(left) != 1 {
				t.Fatalf("tabs left = %v, want one blank tab", left)
			}
			for id, p := range left {
				if id == a || id == c || p.URL != "about:blank" {
					t.Errorf("left %s at %s, want a new blank tab", id, p.URL)
				}
			}
		})
	}
}

// Intent (same plan): a tab is closed, kept or claimed only by its owner, and an
// unlisted tab is never closed.
func TestOtherOwnersAndUnlistedTabsAreRefused(t *testing.T) {
	b := startBrave(t)
	unlisted := b.ids()[0]
	a := must(t, "open", "work", "--owner", "A")
	for _, args := range [][]string{
		{"close", a, "--owner", "B"},
		{"keep", a, "--owner", "B"},
		{"add", "work", a, "--owner", "B"},
		{"close", unlisted, "--owner", "A"},
		{"add", "work", "no-such-tab", "--owner", "A"},
	} {
		if _, _, err := cli(args...); err == nil {
			t.Errorf("tab %v succeeded", args)
		}
	}
	must(t, "close-all", "--owner", "B")
	b.wantTabs(unlisted, a)
	if got := must(t, "list", "--owner", "A"); got != listed("A", a+",work,closes") {
		t.Errorf("A's list = %q", got)
	}
}

// Intent (same plan): a script outside a task registers no stop, and a later
// call closes its unkept tabs once its process is gone.
func TestEndedScriptsTabsCloseOnALaterCall(t *testing.T) {
	b := startBrave(t)
	first := b.ids()[0]
	exe, _ := os.Executable()
	script := exec.Command(exe)
	script.Env = append(os.Environ(), "FM_TEST_SLEEP=1")
	if err := script.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { script.Process.Kill() })
	pid := strconv.Itoa(script.Process.Pid)

	tab := must(t, "open", "work", "--owner", "nightly", "--pid", pid)
	kept := must(t, "open", "work", "--owner", "nightly", "--pid", pid, "--keep")
	// Another caller with another time zone and locale does not take it as ended.
	t.Setenv("TZ", "Asia/Tokyo")
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	must(t, "list", "--owner", "someone-else")
	b.wantTabs(first, tab, kept) // still running

	script.Process.Kill()
	script.Wait()
	must(t, "list", "--owner", "someone-else")
	b.wantTabs(first, kept)
	if got := stops(t, b.log); got != nil {
		t.Errorf("stops = %q, want none", got)
	}
	if _, _, err := cli("open", "work", "--owner", "nightly", "--pid", pid); err == nil {
		t.Error("opened a tab for a process that is gone")
	}
	b.wantTabs(first, kept)
}

// Intent (same plan): if the stop cannot be registered, the tab still opens and
// the command to run is printed; the next tab tries again.
func TestFailedStopRegistrationPrintsTheCommand(t *testing.T) {
	b := startBrave(t)
	t.Setenv("FM_TEST_STOPS_FAIL", "1")
	exe, _ := os.Executable()
	for range 2 {
		out, warn, err := cli("open", "work", "--owner", "A")
		if err != nil || out == "" {
			t.Fatalf("open = %q, %v", out, err)
		}
		if want := "'" + exe + "' tab close-all --owner 'A'"; !strings.Contains(warn, want) {
			t.Errorf("warning %q does not give %s", warn, want)
		}
	}
	if got := len(stops(t, b.log)); got != 2 {
		t.Errorf("registration tried %d times, want 2", got)
	}
}

// Intent (same plan): the list is locked, so tabs opened at once are all listed
// and all close.
func TestTabsOpenedAtOnceAreAllListed(t *testing.T) {
	b := startBrave(t)
	first := b.ids()[0]
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, warn, err := cli("open", "work", "--owner", "A"); err != nil || warn != "" {
				t.Errorf("open: %v %s", err, warn)
			}
		}()
	}
	wg.Wait()
	if got := must(t, "list", "--owner", "A"); !strings.HasPrefix(got, "count: 8\n") {
		t.Errorf("list = %q, want 8 tabs", got)
	}
	must(t, "close-all", "--owner", "A")
	b.wantTabs(first)
}

// Intent (same plan): url and start use the running Brave that holds the
// profile, whatever its port, so nothing is restarted. A closed browser took its
// tabs with it.
func TestRunningBraveIsFoundOnItsOwnPort(t *testing.T) {
	b := startBrave(t)
	ctx := context.Background()
	want := fmt.Sprintf("http://127.0.0.1:%d", b.port)
	if got, err := braveprofile.URL(ctx, "work"); err != nil || got != want {
		t.Errorf("url = %q, %v; want %q", got, err, want)
	}
	r, err := braveprofile.Start(ctx, "work", false)
	if err != nil || !r.Reused || r.URL != want {
		t.Errorf("start = %+v, %v; want the running Brave reused at %s", r, err, want)
	}
	if got := braveprofile.Status(ctx)["work"]; got != (braveprofile.State{Port: b.port, Up: true}) {
		t.Errorf("status = %+v", got)
	}

	must(t, "open", "work", "--owner", "A")
	b.stop()
	must(t, "close-all", "--owner", "A")
	if got := must(t, "list", "--owner", "A"); got != "count: 0\ntabs: 0 tabs listed for owner A" {
		t.Errorf("list after the browser closed = %q", got)
	}
	if _, _, err := cli("open", "work", "--owner", "A"); err == nil || !strings.Contains(err.Error(), "start work") {
		t.Errorf("open with no Brave = %v", err)
	}
}

// Intent (the approved plan for tabs): one port list, the settings file's.
func TestURLOfAClosedProfileIsItsListedPort(t *testing.T) {
	testHome(t)
	for name, want := range map[string]string{
		"work": "http://127.0.0.1:9301",
		"play": "http://127.0.0.1:9302",
	} {
		var out, warn bytes.Buffer
		if code := run(context.Background(), []string{"url", name}, &out, &warn); code != 0 || strings.TrimSpace(out.String()) != want {
			t.Errorf("url %s exited %d with %q, want %q", name, code, out.String(), want)
		}
	}
}

// Intent (the approved plan against stray tabs, task-end stops): a tab's stop
// is registered when the task's own stop list lacks it, whatever was registered
// for that owner before, and not added twice.
func TestStopIsRegisteredWhenTheTasksListLacksIt(t *testing.T) {
	b := startBrave(t)
	must(t, "open", "work", "--owner", "A")
	must(t, "open", "work", "--owner", "A")
	if got := len(stops(t, b.log)); got != 1 {
		t.Fatalf("stop added %d times for two tabs, want 1", got)
	}
	// The stop ran and left the list, or the owner's last task is another's.
	if err := os.Remove(b.log); err != nil {
		t.Fatal(err)
	}
	must(t, "open", "work", "--owner", "A")
	if got := len(stops(t, b.log)); got != 1 {
		t.Errorf("stop added %d times to a list without it, want 1", got)
	}
}

// listed is what tab list prints for these rows, as TOON writes a table.
func listed(owner string, rows ...string) string {
	return fmt.Sprintf("count: %d\ntabs[%d]{id,profile,mark}:\n  %s\nhelp[1]: Run `fm-brave-profile tab close <id> --owner %s` when a step is done",
		len(rows), len(rows), strings.Join(rows, "\n  "), owner)
}

// Intent (task: a tab opened by tab open answers its driver promptly on a busy
// computer): no renderer of a Brave started with start's arguments is in macOS's
// background band, where it waits behind all other work.
func TestBackgroundTabsAreNotAtBackgroundPriority(t *testing.T) {
	const backgroundBand = 4 // the priority ps shows for a background task on macOS
	b, url := startBrave(t), site(t)
	var tabs []string
	for range 4 {
		tabs = append(tabs, must(t, "open", "work", url, "--owner", "A"))
	}
	b.wait(func() bool {
		p := b.pages()
		return !slices.ContainsFunc(tabs, func(id string) bool { return p[id].Title != "page" })
	}, "the pages to load")

	out, err := exec.Command("ps", "-axo", "pgid=,pri=,command=").Output()
	if err != nil {
		t.Fatal(err)
	}
	renderers := 0
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] != strconv.Itoa(b.cmd.Process.Pid) || !strings.Contains(line, "--type=renderer") {
			continue
		}
		renderers++
		if pri, err := strconv.Atoi(f[1]); err != nil || pri <= backgroundBand {
			t.Errorf("a renderer runs at priority %q, want above %d", f[1], backgroundBand)
		}
	}
	if renderers == 0 {
		t.Fatal("no renderer found")
	}
}
