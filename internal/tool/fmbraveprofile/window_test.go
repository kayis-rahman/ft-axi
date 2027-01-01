package fmbraveprofile

// Intent (the approved plan for show and hide, with the captain's answers): a
// running browser is restarted as a window or hidden with its pages back once
// each and each tab still its owner's; a browser others use is refused, naming
// them; a shown browser is hidden when the task that showed it ends, or once
// the others are done with it.

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

const (
	standInBrave  = "brave-standin"
	standInClient = "cdp-client-standin"
)

// standIn is what the test binary does when run as Brave or as another program
// attached to a debugging port.
//
// No test may open a window, so a launch without --headless=new gets the
// single-dash spelling: Brave honours it, and the tool, which looks for the
// double dash it passes itself, reads that browser as a window.
func standIn() {
	switch filepath.Base(os.Args[0]) {
	case driverTool:
		// Only a test that puts it on the PATH runs the driver as this.
		if os.Getenv("FM_TEST_DRIVER_FAILS") != "" {
			fmt.Fprintln(os.Stderr, "attach refused")
			os.Exit(1)
		}
		os.Exit(0)
	case standInBrave:
		real := os.Getenv("FM_TEST_BRAVE")
		args := append([]string{real}, os.Args[1:]...)
		if !slices.Contains(args, "--headless=new") && !slices.Contains(args, "--version") {
			if os.Getenv("FM_TEST_NO_WINDOW") != "" {
				os.Exit(1)
			}
			args = append(args, "-headless=new")
		}
		// The mock keychain keeps a fresh profile out of the person's Keychain.
		args = append(args, "--use-mock-keychain", "--password-store=basic")
		err := syscall.Exec(real, args, os.Environ())
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	case standInClient:
		conn, err := net.Dial("tcp", "127.0.0.1:"+os.Args[1])
		if err != nil {
			os.Exit(1)
		}
		defer conn.Close()
		fmt.Println("connected")
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

func link(t *testing.T, name string) string {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.Symlink(exe, path); err != nil {
		t.Fatal(err)
	}
	return path
}

// hiddenBrave starts the work profile through the tool, as a task does.
func hiddenBrave(t *testing.T) *brave {
	if _, err := os.Stat(braveprofile.BravePath); err != nil {
		t.Skip("Brave is not installed")
	}
	home, log := testHome(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	s := settingstest.Example()
	p := s.Browser.Profiles["work"]
	p.Port, p.Label = port, ""
	s.Browser.Profiles["work"] = p
	settingstest.Write(t, home, s)
	dir := filepath.Join(home, ".local", "share", "fm-browser-profiles", "work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	real := braveprofile.BravePath
	t.Setenv("FM_TEST_BRAVE", real)
	braveprofile.BravePath = link(t, standInBrave)
	t.Cleanup(func() { braveprofile.BravePath = real })

	b := &brave{t: t, port: port, log: log}
	t.Cleanup(func() {
		pid := b.pid()
		if pid == 0 {
			return
		}
		syscall.Kill(-pid, syscall.SIGTERM)
		b.wait(func() bool { return syscall.Kill(-pid, 0) != nil }, "Brave to exit")
	})
	mustTool(t, "start", "work")
	b.wait(func() bool { return len(b.pages()) == 1 }, "the first tab")
	return b
}

// pid is the process Chromium's lock names.
func (b *brave) pid() int {
	home, _ := os.UserHomeDir()
	target, err := os.Readlink(filepath.Join(home, ".local", "share", "fm-browser-profiles", "work", "SingletonLock"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(target[strings.LastIndex(target, "-")+1:])
	return pid
}

func (b *brave) urls() []string {
	var u []string
	for _, p := range b.pages() {
		u = append(u, p.URL)
	}
	sort.Strings(u)
	return u
}

func (b *brave) open(url, owner string, more ...string) string {
	b.t.Helper()
	id := must(b.t, append([]string{"open", "work", url, "--owner", owner}, more...)...)
	b.wait(func() bool { return b.pages()[id].Title == "page" }, url+" to load")
	return id
}

// owned is the addresses of the tabs listed for the owner.
func (b *brave) owned(owner string) []string {
	b.t.Helper()
	var u []string
	pages := b.pages()
	for _, line := range strings.Split(must(b.t, "list", "--owner", owner), "\n") {
		id, _, ok := strings.Cut(strings.TrimSpace(line), ",work,")
		if ok {
			u = append(u, pages[id].URL)
		}
	}
	sort.Strings(u)
	return u
}

func tool(args ...string) (string, string, int) {
	var out, warn bytes.Buffer
	code := run(context.Background(), args, &out, &warn)
	return out.String(), warn.String(), code
}

func mustTool(t *testing.T, args ...string) string {
	t.Helper()
	out, warn, code := tool(args...)
	if code != 0 || warn != "" {
		t.Fatalf("%v exited %d: %s %s", args, code, out, warn)
	}
	return out
}

func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l) {
			t.Errorf("output lacks %q:\n%s", l, out)
		}
	}
}

// Intent: X still loads after the profile is restarted hidden, or the caller is
// told to show the window first. X refuses a user agent saying HeadlessChrome.
func TestHiddenBraveDoesNotCallItselfHeadless(t *testing.T) {
	b := hiddenBrave(t)
	sent := func() string {
		v, up := braveprofile.Probe(t.Context(), b.port)
		if !up {
			t.Fatal("Brave does not answer")
		}
		return v.UserAgent
	}
	check := func(when string) {
		if ua := sent(); !strings.Contains(ua, " Chrome/") || strings.Contains(ua, "Headless") {
			t.Errorf("%s: user agent = %q", when, ua)
		}
	}
	check("started hidden")
	mustTool(t, "show", "work", "--owner", "A")
	mustTool(t, "hide", "work", "--owner", "A")
	check("hidden again")
}

func TestStartSaysToShowABraveStillCallingItselfHeadless(t *testing.T) {
	// startBrave passes no user agent, as a Brave left running by an older build.
	b := startBrave(t)
	s := settingstest.Example()
	p := s.Browser.Profiles["work"]
	p.Port = b.port
	s.Browser.Profiles["work"] = p
	home, _ := os.UserHomeDir()
	settingstest.Write(t, home, s)

	out, warn, code := tool("start", "work")
	if code != 0 {
		t.Fatalf("start exited %d: %s", code, out)
	}
	wantLines(t, warn, "HeadlessChrome", "show work --owner")
}

func TestShowRestartsWithEachPageOnceAndItsOwner(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	one := b.open(url+"/one", "A")
	b.open(url+"/kept", "A", "--keep")
	b.popup(one, url+"/popup")
	before, pid := b.urls(), b.pid()

	wantLines(t, mustTool(t, "start", "work", "--headed"), "state: reused", "window: hidden", "show work --owner")
	out := mustTool(t, "show", "work", "--owner", "A")
	wantLines(t, out, "window: window", `pages: "4 came back, 0 opened again"`)
	if b.pid() == pid {
		t.Fatal("Brave was not restarted")
	}
	if got := b.urls(); !slices.Equal(got, before) {
		t.Errorf("pages after show = %v, want %v", got, before)
	}
	wantLines(t, mustTool(t, "status"), fmt.Sprintf("work,%d,up,window", b.port))
	// The popup lost its opener in the restart, so it is now A's by name.
	if got, want := b.owned("A"), []string{url + "/kept", url + "/one", url + "/popup"}; !slices.Equal(got, want) {
		t.Errorf("A's tabs = %v, want %v", got, want)
	}

	pid = b.pid()
	wantLines(t, mustTool(t, "show", "work", "--owner", "B"), "window: window")
	if b.pid() != pid {
		t.Error("show of a window restarted it")
	}

	exe, _ := os.Executable()
	hide := "'" + exe + "' hide 'work' --task-end --owner 'A'"
	var registered []string
	for _, c := range stops(t, b.log) {
		if strings.Contains(c[len(c)-1], "--task-end") {
			registered = append(registered, c[len(c)-1])
		}
	}
	if !slices.Equal(registered, []string{hide}) {
		t.Errorf("hide stops = %v, want %v", registered, []string{hide})
	}

	// Another owner's stop leaves A's window alone.
	mustTool(t, "hide", "work", "--task-end", "--owner", "B")
	if b.pid() != pid {
		t.Fatal("B's task end restarted A's window")
	}
	wantLines(t, mustTool(t, "hide", "work", "--task-end", "--owner", "A"), "window: hidden")
	wantLines(t, mustTool(t, "status"), fmt.Sprintf("work,%d,up,hidden", b.port))
	if got := b.urls(); !slices.Equal(got, before) {
		t.Errorf("pages after hide = %v, want %v", got, before)
	}

	// The launch's blank tab is on no list, and nobody else uses the browser.
	must(t, "close-all", "--owner", "A")
	if got, want := b.urls(), []string{url + "/kept"}; !slices.Equal(got, want) {
		t.Errorf("pages after close-all = %v, want %v", got, want)
	}
}

func TestShowRefusesABusyBrowserAndSaysWhoUsesIt(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	b.open(url+"/b", "B")
	attach := func(session string) int {
		cmd := exec.Command(link(t, standInClient), strconv.Itoa(b.port))
		ready, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		if _, err := bufio.NewReader(ready).ReadString('\n'); err != nil {
			t.Fatal("the program did not connect: ", err)
		}
		if session != "" {
			file := filepath.Join(os.Getenv("AGENT_BROWSER_SOCKET_DIR"), session+".pid")
			if err := os.WriteFile(file, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return cmd.Process.Pid
	}
	script := attach("")
	attach("C")
	attach("A") // the asking owner's own helper is not other work
	pid, ids := b.pid(), b.ids()

	out, _, code := tool("show", "work", "--owner", "A")
	if code != 1 {
		t.Errorf("show of a busy browser exited %d", code)
	}
	wantLines(t, out, "nothing changed", "B has 1 open tab(s)", "C's agent-browser helper",
		fmt.Sprintf("(pid %d) is connected", script), "--interrupt")
	if strings.Contains(out, "A's agent-browser") {
		t.Errorf("the owner's own helper counted:\n%s", out)
	}
	if b.pid() != pid {
		t.Fatal("a refused show restarted Brave")
	}
	b.wantTabs(ids...)

	mustTool(t, "show", "work", "--owner", "A", "--interrupt")
	if b.pid() == pid {
		t.Fatal("--interrupt did not restart")
	}
	if got, want := b.owned("B"), []string{url + "/b"}; !slices.Equal(got, want) {
		t.Errorf("B's tabs = %v, want %v", got, want)
	}
}

func TestTaskEndHidesOnceOthersAreDone(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	mustTool(t, "show", "work", "--owner", "A")
	b.open(url+"/b", "B")
	pid := b.pid()

	out, _, code := tool("hide", "work", "--task-end", "--owner", "A")
	if code != 1 || b.pid() != pid {
		t.Fatalf("A's task end with B's tab open: exit %d, restarted %v: %s", code, b.pid() != pid, out)
	}
	wantLines(t, out, "B has 1 open tab(s)")

	must(t, "close-all", "--owner", "B")
	if b.pid() == pid {
		t.Fatal("the window was not hidden once B was done")
	}
	wantLines(t, mustTool(t, "status"), fmt.Sprintf("work,%d,up,hidden", b.port))
}

// Intent (the close-all order): a close-all that hides a window whose task has
// ended closes that profile's blank strays in the same run, not a later one.
func TestCloseAllHidesAnEndedWindowThenClosesItsStrays(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	mustTool(t, "show", "work", "--owner", "A")
	b.rawOpen("about:blank")
	b.open(url+"/b", "B")
	pid := b.pid()

	out, _, code := tool("hide", "work", "--task-end", "--owner", "A")
	if code != 1 || b.pid() != pid {
		t.Fatalf("A's task end with B's tab open: exit %d, restarted %v: %s", code, b.pid() != pid, out)
	}
	wantLines(t, out, "B has 1 open tab(s)")

	out = mustTool(t, "tab", "close-all", "--owner", "B")
	wantLines(t, out, "tabs: closed 1 of B", "unlisted_closed[1]{profile,blank,websites}:\n  work,1,0")
	wantLines(t, mustTool(t, "status"), fmt.Sprintf("work,%d,up,hidden", b.port))
	left := b.pages()
	if len(left) != 1 {
		t.Fatalf("tabs left = %v, want the one blank tab", left)
	}
	for _, p := range left {
		if p.URL != "about:blank" {
			t.Errorf("tab left at %s, want about:blank", p.URL)
		}
	}
}

func TestShowThatCannotOpenAWindowLeavesTheBrowserRunning(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	b.open(url+"/one", "A")
	before := b.urls()
	t.Setenv("FM_TEST_NO_WINDOW", "1")

	out, _, code := tool("show", "work", "--owner", "A")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	wantLines(t, out, "no window", "running hidden again")
	if got := b.urls(); !slices.Equal(got, before) {
		t.Errorf("pages = %v, want %v", got, before)
	}
	if got, want := b.owned("A"), []string{url + "/one"}; !slices.Equal(got, want) {
		t.Errorf("A's tabs = %v, want %v", got, want)
	}
}
