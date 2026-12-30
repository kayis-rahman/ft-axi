package fmbraveprofile

// Intent (the approved plan against stray tabs, with the captain's answer to
// close website tabs after a day): in a hidden profile nobody else is using,
// close-all closes the unlisted blank tabs, and the unlisted website tabs first
// seen over a day ago; status shows the unlisted tabs by site; tab open can
// attach the driver to its own tab.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// rawOpen makes a tab around the keeper, as a driver or a launch does.
func (b *brave) rawOpen(address string) string {
	b.t.Helper()
	req, err := http.NewRequest(http.MethodPut, fmt.Sprintf("http://127.0.0.1:%d/json/new?%s", b.port, url.PathEscape(address)), nil)
	if err != nil {
		b.t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	var p page
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil || p.ID == "" {
		b.t.Fatalf("new tab %s: %s %v", address, resp.Status, err)
	}
	b.wait(func() bool {
		got := b.pages()[p.ID]
		return got.URL != "" && (!strings.HasPrefix(address, "http") || got.Title == "page")
	}, address+" to load")
	return p.ID
}

func stateFile(t *testing.T) string {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(home, ".local", "state", "fm-brave-profile", "tabs.json")
}

// age moves a website tab's first sight into the past, as time passing would.
func age(t *testing.T, id string, by time.Duration) {
	t.Helper()
	data, err := os.ReadFile(stateFile(t))
	if err != nil {
		t.Fatal(err)
	}
	var list map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	seen, _ := list["unlisted"].([]any)
	for _, u := range seen {
		if m := u.(map[string]any); m["id"] == id {
			m["seen"], found = time.Now().Add(-by).UTC().Format(time.RFC3339Nano), true
		}
	}
	if !found {
		t.Fatalf("no first sight of tab %s in %s", id, data)
	}
	out, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile(t), out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCloseAllClosesUnlistedBlankTabs(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	launch := b.ids()[0]
	blank := b.rawOpen("about:blank")
	newTab := b.rawOpen("chrome://newtab/")
	web := b.rawOpen(url + "/someone")
	kept := b.open(url+"/kept", "B", "--keep")
	// A sign-in's blank popup is the kept tab's, though it is not listed.
	popup := b.popup(kept, "about:blank")
	mine := b.open(url+"/mine", "A")
	b.wantTabs(launch, blank, newTab, web, kept, popup, mine)

	out := mustTool(t, "tab", "close-all", "--owner", "A")
	wantLines(t, out, "tabs: closed 1 of A", "unlisted_closed[1]{profile,blank,websites}:\n  work,3,0")
	b.wantTabs(web, kept, popup)
}

func TestCloseAllLeavesTheOnlyBlankTab(t *testing.T) {
	b := hiddenBrave(t)
	only := b.ids()[0]
	out := mustTool(t, "tab", "close-all", "--owner", "A")
	if strings.Contains(out, "unlisted_closed") {
		t.Errorf("output = %q, want nothing closed", out)
	}
	b.wantTabs(only)
}

func TestCloseAllClosesAWebsiteTabADayAfterFirstSeeingIt(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	old := b.rawOpen(url + "/old")
	recent := b.rawOpen(url + "/recent")
	mine := b.open(url+"/mine", "A", "--keep")
	launch := b.ids()

	mustTool(t, "tab", "close-all", "--owner", "A") // first sight of both
	age(t, old, 25*time.Hour)
	age(t, recent, 23*time.Hour)
	later := b.rawOpen(url + "/later")

	out := mustTool(t, "tab", "close-all", "--owner", "A")
	wantLines(t, out, "work,0,1")
	b.wantTabs(recent, later, mine)
	if len(launch) != 4 {
		t.Errorf("tabs before the first close-all = %v", launch)
	}
}

func TestCloseAllLeavesStraysInAProfileInUse(t *testing.T) {
	for name, use := range map[string]func(t *testing.T, b *brave, url string){
		"another owner's tab": func(t *testing.T, b *brave, url string) { b.open(url+"/b", "B") },
		"a connected program": func(t *testing.T, b *brave, url string) { connect(t, b.port) },
		"a window": func(t *testing.T, b *brave, url string) {
			mustTool(t, "show", "work", "--owner", "B")
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, url := hiddenBrave(t), site(t)
			b.rawOpen("about:blank")
			web := b.rawOpen(url + "/someone")
			mustTool(t, "tab", "close-all", "--owner", "A") // closes the blanks of a free profile
			age(t, web, 25*time.Hour)
			b.rawOpen("about:blank")
			use(t, b, url)
			before := b.urls()

			out := mustTool(t, "tab", "close-all", "--owner", "A")
			if strings.Contains(out, "unlisted_closed") {
				t.Errorf("output = %q, want nothing closed", out)
			}
			if got := b.urls(); strings.Join(got, " ") != strings.Join(before, " ") {
				t.Errorf("tabs = %v, want %v", got, before)
			}
		})
	}
}

// connect attaches another program to the port until the test ends.
func connect(t *testing.T, port int) {
	t.Helper()
	cmd := exec.Command(link(t, standInClient), strconv.Itoa(port))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	if _, err := out.Read(make([]byte, len("connected"))); err != nil {
		t.Fatal(err)
	}
}

func TestStatusNamesUnlistedTabsBySiteAndChangesNothing(t *testing.T) {
	b, url := hiddenBrave(t), site(t)
	b.rawOpen(url + "/private/path?token=abc")
	b.rawOpen(url + "/another")
	b.open(url+"/listed", "A")
	before := b.ids()
	list, err := os.ReadFile(stateFile(t))
	if err != nil {
		t.Fatal(err)
	}

	out := mustTool(t, "status")
	host := strings.TrimPrefix(url, "http://")
	wantLines(t, out, "{name,port,state,window,unlisted,sites}", fmt.Sprintf(`work,%d,up,hidden,3,"%s x2, blank"`, b.port, host))
	for _, secret := range []string{"private", "token", "another", "page"} {
		if strings.Contains(out, secret) {
			t.Errorf("status shows %q:\n%s", secret, out)
		}
	}
	b.wantTabs(before...)
	if after, err := os.ReadFile(stateFile(t)); err != nil || string(after) != string(list) {
		t.Errorf("status changed the tab list: %v\n%s", err, after)
	}
}

func TestTabOpenAttachesTheDriverToItsOwnTab(t *testing.T) {
	driver, err := exec.LookPath(driverTool)
	if err != nil {
		t.Skip("agent-browser is not installed")
	}
	b := startBrave(t)
	ab := func(args ...string) (string, error) {
		out, err := exec.Command(driver, append([]string{"--session", "A"}, args...)...).CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { ab("close") })
	const form = `data:text/html,<title>empty</title><input id=n oninput="document.title=value">`
	first := b.ids()[0]

	one := must(t, "open", "work", form, "--owner", "A", "--session", "A")
	b.wantTabs(first, one) // attaching opened nothing
	two := must(t, "open", "work", form, "--owner", "A", "--session", "A")
	b.wantTabs(first, one, two)
	if out, err := ab("fill", "#n", "typed"); err != nil {
		t.Fatalf("fill: %v %s", err, out)
	}
	b.wait(func() bool { return b.pages()[two].Title == "typed" }, "the text in the newest tab")
	if got := b.pages()[one].Title; got != "empty" {
		t.Errorf("the other tab's title = %q", got)
	}
	must(t, "close", two, "--owner", "A")
	if out, err := ab("fill", "#n", "lost"); err == nil || !strings.Contains(out, "tab_gone") {
		t.Errorf("fill after the tab closed = %v %q, want tab_gone", err, out)
	}
}

func TestTabOpenLeavesNoTabItCouldNotAttach(t *testing.T) {
	b := startBrave(t)
	first := b.ids()[0]
	t.Setenv("PATH", filepath.Dir(link(t, driverTool))+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, session := range []string{"B", "no good"} {
		if _, _, code := tool("tab", "open", "work", "--owner", "A", "--session", session); code != 2 {
			t.Errorf("--session %q exited %d, want 2", session, code)
		}
	}
	t.Setenv("FM_TEST_DRIVER_FAILS", "1")
	out, _, code := tool("tab", "open", "work", "--owner", "A", "--session", "A")
	if code != 1 || !strings.Contains(out, "attach refused") {
		t.Errorf("exited %d with %q, want 1 and the driver's words", code, out)
	}
	b.wantTabs(first)
	if got := must(t, "list", "--owner", "A"); !strings.HasPrefix(got, "count: 0\n") {
		t.Errorf("list = %q, want no tab", got)
	}
}
