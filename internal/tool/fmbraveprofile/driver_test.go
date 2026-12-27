package fmbraveprofile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// Intent (task: trial agent-browser as the Brave driver): driven as AGENTS.md
// says, it works in the tab the keeper opened and in no other, a closed tab is
// an error rather than a move to another tab, and task end stops its helper
// without quitting Brave.
func TestAgentBrowserStaysInItsTabAndEndsWithItsOwner(t *testing.T) {
	driver, err := exec.LookPath(driverTool)
	if err != nil {
		t.Skip("agent-browser is not installed")
	}
	if driver, err = filepath.EvalSymlinks(driver); err != nil {
		t.Fatal(err)
	}
	b := startBrave(t)
	sockets := os.Getenv("AGENT_BROWSER_SOCKET_DIR")
	run := func(args ...string) (string, error) {
		out, err := exec.Command(driver, args...).CombinedOutput()
		return string(out), err
	}
	ab := func(owner string, args ...string) string {
		t.Helper()
		out, err := run(append([]string{"--session", owner}, args...)...)
		if err != nil {
			t.Fatalf("agent-browser %s %v: %v %s", owner, args, err, out)
		}
		return out
	}
	t.Cleanup(func() { run("close", "--all") })
	helper := func(owner string) int {
		data, err := os.ReadFile(filepath.Join(sockets, owner+".pid"))
		if err != nil {
			return 0
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		if syscall.Kill(pid, 0) != nil {
			return 0
		}
		return pid
	}

	const form = `data:text/html,<title>empty</title><input id=n oninput="document.title=value">`
	first := b.ids()[0]
	one := must(t, "open", "work", form, "--owner", "A")
	two := must(t, "open", "work", form, "--owner", "B")
	url := fmt.Sprintf("http://127.0.0.1:%d", b.port)
	for owner, tab := range map[string]string{"A": one, "B": two} {
		ab(owner, "--cdp", url, "--idle-timeout", "30m", "tab", tab)
		ab(owner, "--pin-tab", "get", "title")
	}
	b.wantTabs(first, one, two) // attaching opened nothing

	ab("A", "fill", "#n", "from-A")
	b.wait(func() bool { return b.pages()[one].Title == "from-A" }, "A's text in A's tab")
	if got := b.pages()[two].Title; got != "empty" {
		t.Errorf("B's tab title = %q after A typed, want it untouched", got)
	}

	// The task-close stop may not have the install folder on PATH.
	home, _ := os.UserHomeDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(driver, filepath.Join(bin, driverTool)); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", "/usr/bin:/bin")
	if helper("A") == 0 || helper("B") == 0 {
		t.Fatal("no helper running before close-all")
	}
	must(t, "close-all", "--owner", "A")
	t.Setenv("PATH", path)
	b.wait(func() bool { return helper("A") == 0 }, "A's helper to stop")
	if helper("B") == 0 {
		t.Error("B's helper stopped with A's task")
	}
	b.wantTabs(first, two)

	must(t, "close", two, "--owner", "B")
	if out, err := run("--session", "B", "fill", "#n", "lost"); err == nil || !strings.Contains(out, "tab_gone") {
		t.Errorf("fill after B's tab closed = %v %q, want tab_gone", err, out)
	}
	if got := b.pages()[first].Title; got == "lost" {
		t.Error("B typed into another tab")
	}
	// agent-browser refuses such a name, so there is no session to close.
	must(t, "close-all", "--owner", "nightly.sync")
}
