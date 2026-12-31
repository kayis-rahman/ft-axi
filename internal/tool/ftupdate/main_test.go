package ftupdate

// Intent, the user's ask (architecture review, self-installing fleet tools):
// a scheduled job on each Mac installs newly merged ft-axi from the kept
// checkout when the Mac is idle, signed with the existing certificate, only
// through `ft-axi install`, never over another identity, and every loaded
// timer still starts it.
//
// `security`, `codesign` and `launchctl` are the stand-ins of internal/standin
// under a scratch HOME, so no keychain or agent is touched, and GitHub's public
// API is a local server answering with testdata. `git`, `go` and `plutil` are
// real: "merged main" is a repository in a scratch folder.

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/cijob"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/reload"
	"github.com/kayis-rahman/ft-axi/internal/standin"
)

func TestMain(m *testing.M) { standin.Main(m) }

var names = []string{"fm-sim", "fm-guard"}

// The installed program of the scratch project records how it was run.
const source = `package main

import (
	"os"
	"strings"
)

var version = "%s"

func main() {
	// Stands in for a build that cannot start.
	if version == "broken" {
		os.Exit(1)
	}
	if len(os.Args) > 1 {
		os.Stdout.WriteString(version + "\n")
	}
	if f := os.Getenv("STANDIN"); f != "" && len(os.Args) > 1 {
		os.WriteFile(f+"/ran", []byte(version+" "+strings.Join(os.Args[1:], " ")), 0o600)
	}
}
`

type mac struct {
	t                                    *testing.T
	home, merged, kept, state, launchctl string
	processes                            processes
	notices                              []string
	clock                                time.Time
	github                               *github
}

func run1(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v: %s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// commit changes the program in dir and returns the new commit.
func commit(t *testing.T, dir, version string) string {
	t.Helper()
	write(t, filepath.Join(dir, "cmd", "ft-axi", "main.go"), strings.Replace(source, "%s", version, 1))
	run1(t, dir, "git", "add", "-A")
	run1(t, dir, "git", "commit", "-qm", version)
	return run1(t, dir, "git", "rev-parse", "HEAD")
}

// scratch is a Mac with main merged once, a kept checkout of it and a signed
// install built from that checkout.
func scratch(t *testing.T) *mac {
	t.Helper()
	goCache := run1(t, ".", "go", "env", "GOCACHE")
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	gitTool, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &mac{t: t, home: filepath.Join(root, "home"), merged: filepath.Join(root, "merged"),
		kept: filepath.Join(root, "kept checkout"), state: filepath.Join(root, "state"),
		clock: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	standIns := filepath.Join(root, "stand-ins")
	for _, dir := range []string{m.home, m.state, m.merged} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	standin.Install(t, standIns)
	t.Setenv("HOME", m.home)
	t.Setenv("STANDIN", m.state)
	t.Setenv("XPC_SERVICE_NAME", "")
	t.Setenv("PATH", strings.Join([]string{standIns, filepath.Dir(goTool), filepath.Dir(gitTool), "/usr/bin", "/bin"}, string(os.PathListSeparator)))
	t.Setenv("GOCACHE", goCache)
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	for _, key := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(key, "Test")
	}
	for _, key := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(key, "test@example.com")
	}
	run1(t, m.merged, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(m.merged, "go.mod"), "module github.com/kayis-rahman/ft-axi\n\ngo 1.24.0\n")
	write(t, filepath.Join(m.merged, ".gitignore"), "/bin/\n")
	commit(t, m.merged, "one")
	run1(t, root, "git", "clone", "-q", m.merged, m.kept)
	if err := os.MkdirAll(filepath.Dir(m.installed()), 0o755); err != nil {
		t.Fatal(err)
	}
	run1(t, m.kept, "go", "build", "-o", m.installed(), "./cmd/ft-axi")
	write(t, filepath.Join(m.state, "key"), "")
	write(t, filepath.Join(m.state, "certificate"), "")
	write(t, filepath.Join(m.state, "installed"), standin.SignedRequirement(standin.Hash))

	m.github = standInGitHub(t)
	oldNow, oldRead, oldNotify, oldSource, oldStart, oldAPI, oldLimit := now, read, notify, sourceURL, startHelper, apiURL, startLimit
	t.Cleanup(func() {
		now, read, notify, sourceURL, startHelper, apiURL, startLimit = oldNow, oldRead, oldNotify, oldSource, oldStart, oldAPI, oldLimit
	})
	apiURL = func(string) (string, error) { return m.github.URL, nil }
	startLimit = time.Second
	now = func() time.Time { return m.clock }
	read = func(context.Context) (processes, error) { return m.processes, nil }
	notify = func(text string) error { m.notices = append(m.notices, text); return nil }
	sourceURL = func(string) (string, error) { return m.merged, nil }
	startHelper = (*exec.Cmd).Run
	return m
}

func (m *mac) installed() string { return filepath.Join(m.home, ".local", "bin", "ft-axi") }

func (m *mac) revision() string {
	revision, _ := build(m.installed())
	return revision
}

func (m *mac) head() string { return run1(m.t, m.kept, "git", "rev-parse", "HEAD") }

func (m *mac) tick(args ...string) (string, int) {
	var out bytes.Buffer
	code := run(context.Background(), append([]string{"tick", "--checkout", m.kept}, args...), names, &out)
	return out.String(), code
}

func (m *mac) ran(start string) []string {
	return slices.DeleteFunc(standin.Calls(m.t, m.state), func(call string) bool { return !strings.HasPrefix(call, start) })
}

func TestTickInstallsNewlyMergedMain(t *testing.T) {
	m := scratch(t)
	merged := commit(t, m.merged, "two")
	out, code := m.tick()
	if code != 0 || !strings.Contains(out, "installed "+merged[:7]) {
		t.Fatalf("exit %d: %s", code, out)
	}
	if m.revision() != merged || m.head() != merged {
		t.Errorf("installed %s from a checkout at %s, want %s", m.revision(), m.head(), merged)
	}
	if signed := m.ran("codesign --force"); len(signed) != 1 || !strings.HasPrefix(signed[0], "codesign --force --sign "+standin.Hash+" --identifier com.kayisrahman.ft-axi ") {
		t.Errorf("signed with %q", signed)
	}
	// The yes covers signing with the certificate that is there, nothing more.
	if more := append(m.ran("openssl"), m.ran("security import")...); len(more) != 0 {
		t.Errorf("wrote to the keychain: %q", more)
	}
	// The next tick has nothing to do and says nothing new.
	m.tick()
	if again, code := m.tick(); code != 0 || again != "" || len(m.ran("codesign --force")) != 1 {
		t.Errorf("exit %d, said %q", code, again)
	}
}

func TestTickHolds(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(m *mac)
		wants string
	}{
		{"uncommitted change", func(m *mac) {
			write(m.t, filepath.Join(m.kept, "go.mod"), "module github.com/kayis-rahman/ft-axi\n\ngo 1.24.1\n")
		}, "uncommitted or untracked"},
		{"untracked file", func(m *mac) { write(m.t, filepath.Join(m.kept, "cmd", "ft-axi", "extra.go"), "package main\n") }, "uncommitted or untracked"},
		{"another branch", func(m *mac) { run1(m.t, m.kept, "git", "switch", "-qc", "topic") }, "not on main"},
		{"unmerged commit in the checkout", func(m *mac) { commit(m.t, m.kept, "unmerged") }, "commits that main does not"},
		{"installed branch build", func(m *mac) {
			run1(m.t, m.kept, "git", "switch", "-qc", "topic")
			commit(m.t, m.kept, "unmerged")
			run1(m.t, m.kept, "go", "build", "-o", m.installed(), "./cmd/ft-axi")
			run1(m.t, m.kept, "git", "switch", "-q", "main")
		}, "work that main does not"},
		{"installed build of uncommitted work", func(m *mac) {
			write(m.t, filepath.Join(m.kept, "cmd", "ft-axi", "main.go"), "package main\n\nfunc main() {}\n")
			run1(m.t, m.kept, "go", "build", "-o", m.installed(), "./cmd/ft-axi")
			run1(m.t, m.kept, "git", "restore", ".")
		}, "work that main does not"},
		{"unsigned install", func(m *mac) { write(m.t, filepath.Join(m.state, "installed"), standin.AdHocRequirement) }, "not signed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			commit(t, m.merged, "two")
			c.set(m)
			before := m.revision()
			out, code := m.tick()
			again, _ := m.tick()
			if code != 0 || !strings.Contains(out, c.wants) || again != "" {
				t.Errorf("exit %d: %q then %q", code, out, again)
			}
			if m.revision() != before || len(m.ran("codesign --force")) != 0 {
				t.Errorf("installed over %s", before)
			}
			if len(m.notices) != 1 || !strings.Contains(m.notices[0], c.wants) {
				t.Errorf("notices: %q", m.notices)
			}
		})
	}
}

// Another identity is refused by `ft-axi install` itself, which the job runs.
func TestTickKeepsTheIdentity(t *testing.T) {
	m := scratch(t)
	write(t, filepath.Join(m.state, "installed"), standin.SignedRequirement(strings.Repeat("B", 40)))
	commit(t, m.merged, "two")
	before := m.revision()
	out, code := m.tick()
	if code != 1 || !strings.Contains(out, "nothing installed") || m.revision() != before {
		t.Errorf("exit %d: %s", code, out)
	}
}

func TestTickWaitsForAnIdleMac(t *testing.T) {
	for _, c := range []struct {
		name string
		p    processes
		want string
	}{
		{"CI job", processes{all: []cijob.Proc{{PID: 7, Command: "/Users/x/actions-runner/bin/Runner.Worker spawnclient 1 2"}}}, "a CI job is running"},
		{"a timer's run", processes{programs: []process{{8, "/Users/x/.local/bin/ft-axi"}}}, "ft-axi is running"},
		{"an old name's run", processes{programs: []process{{9, "/Users/x/Library/Application Support/kept/bin/fm-sim"}}}, "fm-sim is running"},
		{"a job beside a chat server", processes{all: []cijob.Proc{{PID: 8, Command: "/Users/x/.local/bin/ft-axi colab video a fox chat --api"}}, programs: []process{{8, "/Users/x/.local/bin/ft-axi"}}}, "ft-axi is running"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			merged := commit(t, m.merged, "two")
			m.processes = c.p
			before, head := m.revision(), m.head()
			out, code := m.tick()
			if code != 0 || !strings.Contains(out, "waiting to install "+merged[:7]+": "+c.want) {
				t.Errorf("exit %d: %s", code, out)
			}
			if m.revision() != before || m.head() != head {
				t.Errorf("changed while busy: %s, %s", m.revision(), m.head())
			}
			m.processes = processes{programs: []process{{10, "/Users/x/.local/bin/fm-guard"}, {os.Getpid(), m.installed()}}}
			if out, code := m.tick(); code != 0 || m.revision() != merged {
				t.Errorf("once idle: exit %d: %s", code, out)
			}
		})
	}
}

// A chat server stays up until someone stops it, so it must not hold updates
// back.
func TestAChatServerDoesNotKeepTheMacBusy(t *testing.T) {
	for _, command := range []string{
		// As `colab up --api` starts it, and as a person starts one.
		"/Users/x/.local/bin/ft-axi colab chat --api 8474 --owner k --max-units 5 --idle 30m0s",
		"/Users/x/.local/bin/fm-colab-gpu chat --owner k --api=8475",
	} {
		m := scratch(t)
		merged := commit(t, m.merged, "two")
		program, _, _ := strings.Cut(command, " ")
		m.processes = processes{all: []cijob.Proc{{PID: 8, Command: command}}, programs: []process{{8, program}}}
		if out, code := m.tick(); code != 0 || m.revision() != merged {
			t.Errorf("beside %s: exit %d: %s", command, code, out)
		}
	}
}

// Updates must not stop for good with only a log line.
func TestABuildThatWaitedADayIsNotified(t *testing.T) {
	m := scratch(t)
	commit(t, m.merged, "two")
	m.processes = processes{programs: []process{{8, "/Users/x/.local/bin/ft-axi"}}}
	m.tick()
	m.clock = m.clock.Add(23 * time.Hour)
	// A newer merge does not start the day over.
	commit(t, m.merged, "three")
	m.tick()
	if len(m.notices) != 0 {
		t.Errorf("told within a day: %q", m.notices)
	}
	m.clock = m.clock.Add(2 * time.Hour)
	m.tick()
	m.tick()
	if len(m.notices) != 1 || !strings.Contains(m.notices[0], "waited a day to install: ft-axi is running") {
		t.Errorf("notices: %q", m.notices)
	}
	// Once installed, the next wait has its own day.
	busy := m.processes
	m.processes = processes{}
	m.tick()
	m.processes = busy
	commit(t, m.merged, "four")
	m.tick()
	if len(m.notices) != 1 {
		t.Errorf("told at the start of a new wait: %q", m.notices)
	}
	m.clock = m.clock.Add(25 * time.Hour)
	m.tick()
	if len(m.notices) != 2 {
		t.Errorf("the new wait after a day: %q", m.notices)
	}
}

// A kept checkout may sit in a folder with spaces in its name, and its run must
// still be seen.
func TestAProgramPathWithSpacesStaysWhole(t *testing.T) {
	// Rows as `ps -axww -o pid=,comm=` prints them.
	listing := "    1 /sbin/launchd\n  812 /Users/x/Library/Application Support/kept checkout/bin/fm-sim\n"
	want := []process{{1, "/sbin/launchd"}, {812, "/Users/x/Library/Application Support/kept checkout/bin/fm-sim"}}
	if got := parsePrograms(listing); !slices.Equal(got, want) {
		t.Errorf("read %v", got)
	}
}

// The real process table is read in that form.
func TestTheProcessTableNamesThisProgram(t *testing.T) {
	p, err := readProcesses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(p.programs, func(x process) bool { return x.pid == os.Getpid() && filepath.Base(x.path) == filepath.Base(self) }) {
		t.Errorf("this process is not listed as %s", self)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	m := scratch(t)
	merged := commit(t, m.merged, "two")
	before, head := m.revision(), m.head()
	out, code := m.tick("--dry-run")
	if code != 0 || !strings.Contains(out, "would install "+merged[:7]) {
		t.Errorf("exit %d: %s", code, out)
	}
	if out, code := m.tick("--dry-run=true"); code != 2 {
		t.Errorf("a near miss exited %d: %s", code, out)
	}
	if m.revision() != before || m.head() != head || len(m.ran("codesign --force")) != 0 {
		t.Error("a dry run changed something")
	}
}

// A dry run stops where the job would, and keeps that to itself.
func TestDryRunSaysWhatHoldsTheJob(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(m *mac)
		wants string
	}{
		{"busy", func(m *mac) { m.processes = processes{programs: []process{{8, m.installed()}}} }, "would wait to install"},
		{"unmerged commit", func(m *mac) { commit(m.t, m.kept, "unmerged") }, "commits that main does not"},
		{"unsigned install", func(m *mac) { write(m.t, filepath.Join(m.state, "installed"), standin.AdHocRequirement) }, "not signed"},
		{"a failed install", func(m *mac) {
			write(m.t, filepath.Join(m.state, "locked"), "")
			m.tick()
			m.notices = nil
		}, "not trying"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			commit(t, m.merged, "two")
			c.set(m)
			for range 2 {
				if out, code := m.tick("--dry-run"); code != 0 || !strings.Contains(out, c.wants) || strings.Contains(out, "would install") {
					t.Errorf("exit %d: %s", code, out)
				}
			}
			if len(m.notices) != 0 {
				t.Errorf("a dry run notified: %q", m.notices)
			}
		})
	}
}

// A failure that needs a person, such as a locked keychain, is told once and not
// tried again all day.
func TestAFailedInstallIsNotRetriedAtOnce(t *testing.T) {
	m := scratch(t)
	merged := commit(t, m.merged, "two")
	write(t, filepath.Join(m.state, "locked"), "")
	before := m.revision()
	out, code := m.tick()
	if code != 1 || !strings.Contains(out, "User interaction is not allowed") || len(m.notices) != 1 {
		t.Fatalf("exit %d, %q: %s", code, m.notices, out)
	}
	m.clock = m.clock.Add(23 * time.Hour)
	if out, code := m.tick(); code != 0 || len(m.ran("security find-identity")) != 1 {
		t.Errorf("tried again after 23 hours: %s", out)
	}
	if err := os.Remove(filepath.Join(m.state, "locked")); err != nil {
		t.Fatal(err)
	}
	m.clock = m.clock.Add(2 * time.Hour)
	if out, code := m.tick(); code != 0 || m.revision() != merged || before == merged {
		t.Errorf("after a day: exit %d: %s", code, out)
	}
}

// A keychain window nobody answers must not hold the job for good.
func TestAWaitingKeychainWindowEndsTheInstall(t *testing.T) {
	m := scratch(t)
	commit(t, m.merged, "two")
	write(t, filepath.Join(m.state, "prompt"), "")
	old := installLimit
	t.Cleanup(func() { installLimit = old })
	installLimit = 8 * time.Second
	before := m.revision()
	out, code := m.tick()
	if code != 1 || !strings.Contains(out, "codesign --force: signal: killed") || m.revision() != before || len(m.notices) != 1 {
		t.Errorf("exit %d, %q: %s", code, m.notices, out)
	}
}

// agent writes a loaded launch agent that runs the installed program.
func (m *mac) agent(name string, words ...string) string {
	m.t.Helper()
	file := filepath.Join(m.home, "Library", "LaunchAgents", name+".plist")
	write(m.t, file, launchd.PlistWords(name, filepath.Join(m.home, "log"), 300, append([]string{m.installed()}, words...)))
	write(m.t, filepath.Join(m.state, "loaded-"+name), "")
	return file
}

// The update job cannot unload itself, so a helper of the new build does it.
func TestTheUpdateJobIsLoadedAgainByAHelper(t *testing.T) {
	m := scratch(t)
	timer := m.agent("com.fleet-tools.cache-trim", "cache", "trim")
	self := m.agent(label, "timer", "update", "tick")
	t.Setenv("XPC_SERVICE_NAME", label)
	write(t, filepath.Join(m.state, "running-"+label), "")
	commit(t, m.merged, "two")
	out, code := m.tick()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if calls := m.ran("launchctl bootstrap"); len(calls) != 1 || !strings.HasSuffix(calls[0], " "+timer+"\n") {
		t.Errorf("loaded by the tick: %q", calls)
	}
	ran, err := os.ReadFile(filepath.Join(m.state, "ran"))
	if want := "two timer update reload " + label + " " + self; string(ran) != want {
		t.Errorf("helper ran %q, %v; want %q", ran, err, want)
	}
}

func TestTheHelperLoadsTheJobAgain(t *testing.T) {
	for _, refused := range []bool{false, true} {
		m := scratch(t)
		file := m.agent(label, "timer", "update", "tick")
		if err := reload.Mark([]reload.Job{{Label: label, Plist: file}}); err != nil {
			t.Fatal(err)
		}
		if refused {
			write(t, filepath.Join(m.state, "refused-"+label), "")
		}
		var out bytes.Buffer
		code := run(context.Background(), []string{"reload", label, file}, names, &out)
		pending, err := reload.Pending()
		if err != nil {
			t.Fatal(err)
		}
		if out, in := m.ran("launchctl bootout"), m.ran("launchctl bootstrap"); len(out) != 1 || len(in) == 0 {
			t.Errorf("ran %q then %q", out, in)
		}
		if (code != 0) != refused || (len(pending) != 0) != refused || (len(m.notices) != 0) != refused {
			t.Errorf("refused %v: exit %d, pending %v, notices %q", refused, code, pending, m.notices)
		}
	}
}

// An agent left because it had a run under way is loaded at a later tick.
func TestALaterTickLoadsTheAgentLeftBehind(t *testing.T) {
	m := scratch(t)
	file := m.agent("com.fleet-tools.nightly-timer", "timer", "nightly", "tick")
	if err := reload.Mark([]reload.Job{{Label: "com.fleet-tools.nightly-timer", Plist: file}}); err != nil {
		t.Fatal(err)
	}
	running := filepath.Join(m.state, "running-com.fleet-tools.nightly-timer")
	write(t, running, "")
	m.tick()
	if calls := m.ran("launchctl bootstrap"); len(calls) != 0 {
		t.Errorf("unloaded a run: %q", calls)
	}
	if err := os.Remove(running); err != nil {
		t.Fatal(err)
	}
	m.tick()
	if pending, err := reload.Pending(); err != nil || len(pending) != 0 || len(m.ran("launchctl bootstrap")) != 1 {
		t.Errorf("pending %v, %v, ran %q", pending, err, m.ran("launchctl"))
	}
}

func TestInstallLoadsTheJobFromAKeptSignedCheckout(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(m *mac)
		wants string
	}{
		{"kept and signed", func(*mac) {}, ""},
		{"unsigned", func(m *mac) { write(m.t, filepath.Join(m.state, "installed"), standin.AdHocRequirement) }, "not a signed install"},
		{"a task's worktree", func(m *mac) {
			tree := m.kept + "-tree"
			run1(m.t, m.kept, "git", "worktree", "add", "-q", "-b", "task", tree)
			m.t.Chdir(tree)
		}, "not a kept checkout"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			t.Chdir(m.kept)
			if err := os.MkdirAll(filepath.Join(m.home, "Library", "LaunchAgents"), 0o755); err != nil {
				t.Fatal(err)
			}
			c.set(m)
			var out bytes.Buffer
			code := run(context.Background(), []string{"install"}, names, &out)
			plist := filepath.Join(m.home, "Library", "LaunchAgents", label+".plist")
			if c.wants != "" {
				if _, err := os.Stat(plist); code != 1 || !strings.Contains(out.String(), c.wants) || !os.IsNotExist(err) {
					t.Errorf("exit %d, %v: %s", code, err, out.String())
				}
				return
			}
			var words []string
			for i := range 6 {
				words = append(words, run1(t, ".", "/usr/bin/plutil", "-extract", "ProgramArguments."+string(rune('0'+i)), "raw", "-o", "-", plist))
			}
			if want := []string{m.installed(), "timer", "update", "tick", "--checkout", m.kept}; code != 0 || !slices.Equal(words, want) {
				t.Errorf("exit %d, job runs %q", code, words)
			}
			if calls := m.ran("launchctl bootstrap"); len(calls) != 1 {
				t.Errorf("loaded: %q", calls)
			}
		})
	}
}

// github answers as the public API does. A commit's check passed unless checks
// says otherwise.
type github struct {
	*httptest.Server
	t *testing.T
	// By commit: a testdata check-runs file without its "runs-", "pending" or
	// "none".
	checks map[string]string
	// The pull request that merged a commit, and its head.
	pulls  map[string]string
	job    string // the testdata job file a failed run's job is read from
	refuse int    // answer everything with this status
	header http.Header
	asked  []string
	signed bool // a request carried a sign-in
}

func standInGitHub(t *testing.T) *github {
	g := &github{t: t, checks: map[string]string{}, pulls: map[string]string{}, job: "job-ran.json", header: http.Header{}}
	g.Server = httptest.NewServer(http.HandlerFunc(g.answer))
	t.Cleanup(g.Close)
	return g
}

func (g *github) file(name string, replace ...string) []byte {
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		g.t.Error(err)
	}
	return []byte(strings.NewReplacer(replace...).Replace(string(data)))
}

func (g *github) answer(w http.ResponseWriter, r *http.Request) {
	g.asked = append(g.asked, r.URL.Path)
	g.signed = g.signed || r.Header.Get("Authorization") != ""
	for key, values := range g.header {
		w.Header()[key] = values
	}
	if g.refuse != 0 {
		w.WriteHeader(g.refuse)
		return
	}
	commit, what, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/commits/"), "/")
	switch {
	case strings.HasPrefix(r.URL.Path, "/actions/jobs/"):
		w.Write(g.file(g.job))
	case what == "check-runs":
		state, ok := g.checks[commit]
		switch {
		case !ok:
			w.Write(g.file("runs-failure.json", `"conclusion": "failure"`, `"conclusion": "success"`))
		case state == "none":
			fmt.Fprint(w, `{"total_count": 0, "check_runs": []}`)
		case state == "pending":
			w.Write(g.file("runs-failure.json", `"status": "completed"`, `"status": "in_progress"`, `"conclusion": "failure"`, `"conclusion": null`))
		default:
			w.Write(g.file("runs-" + state + ".json"))
		}
	case what == "pulls" && g.pulls[commit] != "":
		w.Write(g.file("pulls.json", "MERGE_SHA", commit, "HEAD_SHA", g.pulls[commit]))
	case what == "pulls":
		fmt.Fprint(w, "[]")
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// pull makes head, a commit beside main, the head of the pull request that
// merged commit: its files are main's when same.
func (m *mac) pull(commitSHA string, same bool) (head string) {
	m.t.Helper()
	tree := commitSHA + "^{tree}"
	if !same {
		tree = commitSHA + "~1^{tree}"
	}
	head = run1(m.t, m.merged, "git", "commit-tree", tree, "-p", commitSHA+"~1", "-m", "head")
	run1(m.t, m.merged, "git", "update-ref", "refs/pull/61/head", head)
	m.github.pulls[commitSHA] = head
	return head
}

// The ask: install a commit of main only when its required check passed, or,
// where it never ran there, when the pull request's passed on the same files.
func TestTickInstallsOnlyACheckedCommit(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(m *mac, merged string)
		want string // "" when it installs
		told int
	}{
		{"passed", func(*mac, string) {}, "", 0},
		{"failed", func(m *mac, merged string) { m.github.checks[merged] = "failure" }, "holding: the test check of ", 1},
		{"not finished", func(m *mac, merged string) { m.github.checks[merged] = "pending" }, "has not finished", 0},
		{"not listed", func(m *mac, merged string) { m.github.checks[merged] = "none" }, "is not listed yet", 0},
		{"cancelled, same files", func(m *mac, merged string) {
			m.github.checks[merged] = "cancelled"
			m.pull(merged, true)
		}, "", 0},
		{"no runner, same files", func(m *mac, merged string) {
			m.github.checks[merged] = "failure"
			m.github.job = "job-unrun.json"
			m.pull(merged, true)
		}, "", 0},
		{"cancelled, other files", func(m *mac, merged string) {
			m.github.checks[merged] = "cancelled"
			m.pull(merged, false)
		}, "checked on other files", 1},
		{"cancelled, the pull request's failed", func(m *mac, merged string) {
			m.github.checks[merged] = "cancelled"
			m.github.checks[m.pull(merged, true)] = "failure"
		}, "did not pass", 1},
		{"cancelled, no pull request", func(m *mac, merged string) { m.github.checks[merged] = "cancelled" }, "no merged pull request", 1},
		{"no answer", func(m *mac, _ string) { m.github.Close() }, "cannot be read", 0},
		{"sign-in wanted", func(m *mac, _ string) { m.github.refuse = http.StatusUnauthorized }, "401 Unauthorized", 0},
		{"server error", func(m *mac, _ string) { m.github.refuse = http.StatusBadGateway }, "502 Bad Gateway", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			merged := commit(t, m.merged, "two")
			c.set(m, merged)
			before := m.revision()
			out, code := m.tick()
			m.clock = m.clock.Add(2 * time.Hour)
			m.tick()
			if code != 0 || len(m.notices) != c.told {
				t.Errorf("exit %d, notices %q: %s", code, m.notices, out)
			}
			if c.want == "" {
				if m.revision() != merged {
					t.Errorf("not installed: %s", out)
				}
			} else if !strings.Contains(out, c.want) || m.revision() != before || m.head() != before {
				t.Errorf("want %q, installed %s: %s", c.want, m.revision(), out)
			}
			if m.github.signed {
				t.Error("a request carried a sign-in")
			}
		})
	}
}

// An unreadable answer must not stop updates for good with only a log line.
func TestAnUnreadableCheckIsToldAfterADay(t *testing.T) {
	m := scratch(t)
	commit(t, m.merged, "two")
	m.github.refuse = http.StatusForbidden
	m.tick()
	m.clock = m.clock.Add(25 * time.Hour)
	m.tick()
	m.tick()
	if len(m.notices) != 1 || !strings.Contains(m.notices[0], "waited a day to install: its check cannot be read") {
		t.Errorf("notices: %q", m.notices)
	}
}

// GitHub allows 60 reads an hour without a sign-in.
func TestTickStaysWithinTheRateLimit(t *testing.T) {
	t.Run("a passed check is read once", func(t *testing.T) {
		m := scratch(t)
		commit(t, m.merged, "two")
		m.processes = processes{programs: []process{{8, m.installed()}}}
		m.tick()
		m.tick()
		if len(m.github.asked) != 1 {
			t.Errorf("asked %q", m.github.asked)
		}
	})
	t.Run("a held commit is read hourly", func(t *testing.T) {
		m := scratch(t)
		merged := commit(t, m.merged, "two")
		m.github.checks[merged] = "failure"
		for range 6 {
			m.tick()
			m.clock = m.clock.Add(10 * time.Minute)
		}
		asked := len(m.github.asked)
		// A rerun that passes is seen at the next hourly read.
		delete(m.github.checks, merged)
		if m.tick(); asked != 2 || m.revision() != merged {
			t.Errorf("asked %d times in an hour, installed %s", asked, m.revision())
		}
	})
	t.Run("a used up limit is left until it resets", func(t *testing.T) {
		m := scratch(t)
		merged := commit(t, m.merged, "two")
		m.github.refuse = http.StatusForbidden
		m.github.header.Set("X-RateLimit-Remaining", "0")
		m.github.header.Set("X-RateLimit-Reset", strconv.FormatInt(m.clock.Add(30*time.Minute).Unix(), 10))
		m.tick()
		m.github.refuse = 0
		m.clock = m.clock.Add(29 * time.Minute)
		m.tick()
		if len(m.github.asked) != 1 {
			t.Errorf("asked before the reset: %q", m.github.asked)
		}
		m.clock = m.clock.Add(2 * time.Minute)
		if m.tick(); m.revision() != merged {
			t.Errorf("after the reset: installed %s", m.revision())
		}
	})
}

// The ask: after an install, check that the build starts, and switch back,
// notify and never try that commit again when it does not.
func TestABuildThatDoesNotStartIsSwitchedBack(t *testing.T) {
	for _, c := range []struct {
		name, version string
		set           func(m *mac)
		why           string
	}{
		{"the program", "broken", func(*mac) {}, "`--version` failed"},
		{"a timer", "two", func(m *mac) { write(m.t, filepath.Join(m.state, "exit-com.fleet-tools.cache-trim"), "78: EX_CONFIG") }, "last exit code = 78"},
		{"an agent that will not load", "two", func(m *mac) { write(m.t, filepath.Join(m.state, "refused-com.fleet-tools.cache-trim"), "") }, "did not load again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := scratch(t)
			m.agent("com.fleet-tools.cache-trim", "cache", "trim")
			merged := commit(t, m.merged, c.version)
			c.set(m)
			before := m.revision()
			out, code := m.tick()
			if code != 1 || m.revision() != before || !strings.Contains(out, "switched back") {
				t.Fatalf("exit %d, installed %s: %s", code, m.revision(), out)
			}
			if len(m.notices) != 1 || !strings.Contains(m.notices[0], merged[:7]+" did not start and was switched back") || !strings.Contains(m.notices[0], c.why) {
				t.Errorf("notices: %q", m.notices)
			}
			signed := len(m.ran("codesign --force"))
			m.clock = m.clock.Add(48 * time.Hour)
			m.tick()
			if len(m.ran("codesign --force")) != signed || len(m.notices) != 1 {
				t.Errorf("tried the same commit again: %q", m.notices)
			}
			// A newer commit is tried.
			if err := os.RemoveAll(filepath.Join(m.state, "exit-com.fleet-tools.cache-trim")); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(m.state, "refused-com.fleet-tools.cache-trim")); err != nil {
				t.Fatal(err)
			}
			fixed := commit(t, m.merged, "three")
			if out, code := m.tick(); code != 0 || m.revision() != fixed {
				t.Errorf("a fixed main: exit %d: %s", code, out)
			}
		})
	}
}

// A run killed between the install and its check must not leave a build that
// was never seen to start.
func TestAnInstallCutShortIsCheckedByTheNextTick(t *testing.T) {
	m := scratch(t)
	m.agent("com.fleet-tools.cache-trim", "cache", "trim")
	commit(t, m.merged, "two")
	m.tick()
	installed := m.revision()
	s, err := loadState()
	if err != nil {
		t.Fatal(err)
	}
	s.Unchecked = installed
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(m.state, "exit-com.fleet-tools.cache-trim"), "2")
	if out, code := m.tick(); code != 1 || m.revision() == installed {
		t.Errorf("exit %d, still %s: %s", code, m.revision(), out)
	}
}

// The update job is loaded only after its tick, so its helper checks it.
func TestAnUpdateJobTheNewBuildCannotRunIsSwitchedBack(t *testing.T) {
	m := scratch(t)
	file := m.agent(label, "timer", "update", "tick")
	before := m.revision()
	commit(t, m.merged, "two")
	m.tick()
	if m.revision() == before {
		t.Fatal("not installed")
	}
	write(t, filepath.Join(m.state, "exit-"+label), "78: EX_CONFIG")
	m.notices = nil
	var out bytes.Buffer
	code := run(context.Background(), []string{"reload", label, file}, names, &out)
	if code != 1 || m.revision() != before || len(m.notices) != 1 || !strings.Contains(m.notices[0], "switched back") {
		t.Errorf("exit %d, installed %s, notices %q: %s", code, m.revision(), m.notices, out.String())
	}
}

// Settings the running build cannot read are the owner's to mend, not a reason
// to reject a newer build.
func TestUnreadableSettingsHoldTheInstall(t *testing.T) {
	m := scratch(t)
	commit(t, m.merged, "two")
	write(t, filepath.Join(m.home, ".config", "ft-axi", "settings.json"), `{"nonsense": 1}`)
	before := m.revision()
	out, code := m.tick()
	if code != 0 || m.revision() != before || !strings.Contains(out, "the settings cannot be read") || len(m.notices) != 1 {
		t.Errorf("exit %d, notices %q: %s", code, m.notices, out)
	}
}

// What the smoke check runs in the new build.
func TestSmokeReadsTheSettings(t *testing.T) {
	for _, c := range []struct {
		content string
		code    int
	}{{"", 0}, {`{"guard": {}}`, 0}, {`{"nonsense": 1}`, 1}} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		if c.content != "" {
			write(t, filepath.Join(home, ".config", "ft-axi", "settings.json"), c.content)
		}
		var out bytes.Buffer
		if code := run(context.Background(), []string{"smoke"}, names, &out); code != c.code {
			t.Errorf("%q: exit %d: %s", c.content, code, out.String())
		}
	}
}
