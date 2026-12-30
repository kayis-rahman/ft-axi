// Intent (the goal of `colab test`): run a listed repository's test command on a
// shared Colab runtime without a GPU, account 2 first, sending no key or .env
// file, within a monthly cap and above a floor on account 2, never on this Mac.
package colabgpu

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// checkout is a working copy with a GitHub origin and each kind of file a run
// may meet.
func checkout(t *testing.T, repo string) Checkout {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("remote", "add", "origin", "git@github.com:"+repo+".git")
	write(".gitignore", "build/\n")
	write("pkg/code.go", "package pkg\n")
	write("fastlane/play.env", "PLAY_PACKAGE=com.example\n")
	write("tools/ci/godot-version.env", "# version and checksum\nGODOT_VERSION=4.7.2\nGODOT_SHA512="+strings.Repeat("0123456789abcdef", 8)+"\n")
	write("config/service.env", "SERVICE_TOKEN=not-a-real-token\n")
	write("deploy/.env.example", "TOKEN=\n")
	write("certs/release.jks", "keystore")
	write("notes/leaked.txt", "-----BEGIN RSA PRIVATE KEY-----\nabc\n")
	write("removed.txt", "gone")
	git("add", "-A")
	git("commit", "-qm", "base")
	write("pkg/code.go", "package pkg // edited\n")
	write("pkg/new_test.go", "package pkg\n")
	write(".env", "SECRET=1\n")
	write("build/out.bin", "ignored")
	if err := os.Remove(filepath.Join(dir, "removed.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(dir, "hosts")); err != nil {
		t.Fatal(err)
	}
	c, err := FindCheckout(context.Background(), filepath.Join(dir, "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func testConfig() *settings.ColabTest {
	return &settings.ColabTest{FirstAccount: "2", MonthlyUnits: 30, Account2Floor: 25,
		Repos: []settings.ColabRepo{{Repo: "example/game"}}}
}

// testTool is a fake tool with both accounts signed in and the fake's runtimes
// kept in files.
func testTool(t *testing.T) (*Tool, func() string, string) {
	t.Helper()
	tool, stdout, log := fakeTool(t, "demo-288")
	t.Setenv("FAKE_COLAB_SESSIONS", filepath.Join(t.TempDir(), "sessions"))
	signIn := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(signIn, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool.SignIn2 = signIn
	tool.Ledger = filepath.Join(tool.StateDir, "test-ledger.json")
	tool.Idle = TestIdle
	tool.Retry = 10 * time.Millisecond
	return tool, func() string { s := stdout.String(); stdout.Reset(); return s }, log
}

// rents returns the accounts "new" was asked of, in order.
func rents(t *testing.T, log string) []string {
	t.Helper()
	raw, _ := os.ReadFile(log)
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "new "):
			out = append(out, "1")
		case strings.HasPrefix(line, "--auth ") && strings.Contains(line, " new -s "):
			out = append(out, "2")
		}
	}
	return out
}

// stopped counts the stop calls on either account.
func stopped(t *testing.T, log string) int {
	t.Helper()
	raw, _ := os.ReadFile(log)
	return strings.Count("\n"+string(raw), "\nstop -s ") + strings.Count(string(raw), " stop -s fmtest-2-")
}

func runTests(tool *Tool, c Checkout) error {
	return tool.Test(context.Background(), testConfig(), TestJob{Checkout: c, Command: []string{"go", "test", "./..."}, Timeout: time.Minute})
}

// records reads the run record, and fails on a line that holds anything from
// the command, the run's output or the working copy.
func records(t *testing.T, tool *Tool) []testRecord {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(tool.Ledger), "test-runs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"go test", "example.com/pkg", "SECRET", ".env", "code.go", os.TempDir()} {
		if strings.Contains(string(raw), strings.TrimSuffix(text, "/")) {
			t.Errorf("the run record holds %q:\n%s", text, raw)
		}
	}
	var all []testRecord
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var r testRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		all = append(all, r)
	}
	return all
}

// told is what a record says of its call, without the times.
func told(r testRecord) string {
	exit := "none"
	if r.Exit != nil {
		exit = strconv.Itoa(*r.Exit)
	}
	return fmt.Sprintf("%s %s account=%q reused=%t exit=%s refused=%q failed=%q", r.Repo, r.Owner, r.Account, r.Reused, exit, r.Refused, r.Failed)
}

// Intent (record every Colab test run for a week's measurement): each call
// appends one line with its time, repository, owner, account, waiting and
// running seconds, exit status and whether the runtime was reused.
func TestEveryRunIsRecorded(t *testing.T) {
	tool, _, _ := testTool(t)
	c := checkout(t, "example/game")
	// Each wait is just over a second, so whole seconds can show it.
	for _, env := range []string{"FAKE_COLAB_GRANT", "FAKE_COLAB_RUN"} {
		t.Setenv(env, filepath.Join(t.TempDir(), "go"))
	}
	go func() {
		for _, env := range []string{"FAKE_COLAB_GRANT", "FAKE_COLAB_RUN"} {
			time.Sleep(1200 * time.Millisecond)
			_ = os.WriteFile(os.Getenv(env), nil, 0o600)
		}
	}()
	before := time.Now()
	if err := runTests(tool, c); err != nil {
		t.Fatal(err)
	}
	tool.Owner = "DEMO-289"
	t.Setenv("FAKE_TEST_EXIT", "3")
	if err := runTests(tool, c); err == nil {
		t.Fatal("a failing test command passed")
	}
	all := records(t, tool)
	want := []string{
		`example/game demo-288 account="2" reused=false exit=0 refused="" failed=""`,
		`example/game demo-289 account="2" reused=true exit=3 refused="" failed="tests failed"`,
	}
	if len(all) != len(want) {
		t.Fatalf("%d lines, want %d: %+v", len(all), len(want), all)
	}
	for i, r := range all {
		if got := told(r); got != want[i] {
			t.Errorf("line %d: %s, want %s", i+1, got, want[i])
		}
	}
	if r := all[0]; r.Queue < 1 || r.Run < 1 || r.Time.Before(before) || r.Time.After(before.Add(time.Second)) {
		t.Errorf("first run waited %d s and ran %d s from %s, want at least 1 s each from %s", r.Queue, r.Run, r.Time, before)
	}
}

// Intent: the same measurement counts refusals and failures, each with why.
func TestRefusalsAndFailuresAreRecordedWithTheirReason(t *testing.T) {
	refusedLine := func(repo, why string) string {
		return fmt.Sprintf(`%s demo-288 account="" reused=false exit=none refused=%q failed=""`, repo, why)
	}
	failedLine := func(account, exit, why string) string {
		return fmt.Sprintf(`example/game demo-288 account=%q reused=false exit=%s refused="" failed=%q`, account, exit, why)
	}
	for _, tc := range []struct {
		name, repo, want string
		arrange          func(*testing.T, *Tool)
	}{
		{"unlisted repository", "example/other", refusedLine("example/other", "repository not on the settings list"), nil},
		{"monthly cap", "example/game", refusedLine("example/game", "monthly unit cap reached"), func(t *testing.T, tool *Tool) {
			// 31 full days of one runtime a day ago is far past 30 units at 0.08 an hour.
			var all []rental
			for range 400 {
				all = append(all, rental{Start: time.Now(), End: time.Now().Add(time.Hour)})
			}
			raw, err := json.Marshal(all)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tool.Ledger, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"account floor", "example/game", refusedLine("example/game", "account 2 at its floor or balance unreadable"), func(t *testing.T, tool *Tool) {
			tool.Account = "2"
			t.Setenv("FAKE_COLAB_BALANCE2", "25.00")
		}},
		{"no exit status", "example/game", failedLine("2", "none", "no exit status reported"), func(t *testing.T, _ *Tool) {
			t.Setenv("FAKE_TEST_EXIT", "none")
		}},
		{"setup", "example/game", failedLine("2", "1", "setup failed"), func(t *testing.T, _ *Tool) {
			t.Setenv("FAKE_TEST_EXIT", "1")
			t.Setenv("FAKE_TEST_STAGE", "setup")
		}},
		{"lost link", "example/game", failedLine("2", "0", "connection lost"), func(t *testing.T, _ *Tool) {
			t.Setenv("FAKE_COLAB_EXEC", "lost")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, _, _ := testTool(t)
			if tc.arrange != nil {
				tc.arrange(t, tool)
			}
			if err := runTests(tool, checkout(t, tc.repo)); err == nil {
				t.Fatal("the run passed")
			}
			all := records(t, tool)
			if len(all) != 1 || told(all[0]) != tc.want {
				t.Errorf("recorded %+v, want one line: %s", all, tc.want)
			}
		})
	}
}

func TestRunPastItsTimeLimitIsRecorded(t *testing.T) {
	tool, _, _ := testTool(t)
	t.Setenv("FAKE_COLAB_RUN", filepath.Join(t.TempDir(), "never"))
	err := tool.Test(context.Background(), testConfig(), TestJob{Checkout: checkout(t, "example/game"), Command: []string{"true"}, Timeout: time.Second})
	if err == nil {
		t.Fatal("the run passed")
	}
	if all := records(t, tool); len(all) != 1 || all[0].Failed != "passed --timeout" || all[0].Run < 1 {
		t.Errorf("recorded %+v", all)
	}
}

// Giving up while Colab grants nothing is where a long wait ends, so the wait
// must be in the line.
func TestGivingUpOnARuntimeRecordsTheWait(t *testing.T) {
	tool, _, _ := testTool(t)
	t.Setenv("FAKE_COLAB_FULL", "CPU")
	c := checkout(t, "example/game")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(1200*time.Millisecond, cancel)
	if err := tool.Test(ctx, testConfig(), TestJob{Checkout: c, Command: []string{"true"}}); err == nil {
		t.Fatal("the run passed")
	}
	if all := records(t, tool); len(all) != 1 || all[0].Failed != "interrupted" || all[0].Queue < 1 || all[0].Account != "" {
		t.Errorf("recorded %+v", all)
	}
}

func TestPackSendsTrackedAndNewFilesAndNoSecrets(t *testing.T) {
	c := checkout(t, "example/game")
	if c.Repo != "example/game" || c.Sub != "pkg" {
		t.Fatalf("checkout = %+v", c)
	}
	dst := filepath.Join(t.TempDir(), "code.tar.gz")
	leftOut, err := pack(context.Background(), c.Root, dst)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(leftOut)
	if want := []string{".env", "certs/release.jks", "config/service.env", "deploy/.env.example", "notes/leaked.txt"}; !slices.Equal(leftOut, want) {
		t.Errorf("left out %v, want %v", leftOut, want)
	}
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zip, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	sent := map[string]string{}
	for r := tar.NewReader(zip); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		sent[h.Name] = string(body) + h.Linkname
		if h.Uname != "" || h.Uid != 0 {
			t.Errorf("%s carries this machine's user %q %d", h.Name, h.Uname, h.Uid)
		}
	}
	want := map[string]string{".gitignore": "build/\n", "pkg/code.go": "package pkg // edited\n", "pkg/new_test.go": "package pkg\n",
		"fastlane/play.env":          "PLAY_PACKAGE=com.example\n",
		"tools/ci/godot-version.env": "# version and checksum\nGODOT_VERSION=4.7.2\nGODOT_SHA512=" + strings.Repeat("0123456789abcdef", 8) + "\n",
		"hosts":                      "/etc/hosts"} // the link itself, not what it points at
	if !maps.Equal(sent, want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
}

func TestUnlistedRepositoryIsRefusedBeforeAnythingIsSent(t *testing.T) {
	tool, _, log := testTool(t)
	err := runTests(tool, checkout(t, "example/other"))
	if err == nil || !strings.Contains(err.Error(), "example/other is not on the settings list") {
		t.Fatalf("err = %v", err)
	}
	if raw, _ := os.ReadFile(log); len(raw) != 0 {
		t.Errorf("colab was called: %s", raw)
	}
}

// The warm runtime is rented on account 2, reused by another owner's next run,
// and kept when the tests fail.
func TestRunsShareOneWarmRuntime(t *testing.T) {
	tool, out, log := testTool(t)
	c := checkout(t, "example/game")
	if err := runTests(tool, c); err != nil {
		t.Fatal(err)
	}
	first := out()
	for _, want := range []string{"exit: 0", `account: "2"`, "reused: false", "not_sent[5]"} {
		if !strings.Contains(first, want) {
			t.Errorf("no %q in:\n%s", want, first)
		}
	}
	tool.Owner = "demo-289"
	t.Setenv("FAKE_TEST_EXIT", "3")
	err := runTests(tool, c)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("err = %v", err)
	}
	if second := out(); !strings.Contains(second, "reused: true") || !strings.Contains(second, "ok  example.com/pkg") {
		t.Errorf("second run:\n%s", second)
	}
	if got := rents(t, log); !slices.Equal(got, []string{"2"}) {
		t.Errorf("rented on %v, want account 2 once", got)
	}
	if n := stopped(t, log); n != 0 {
		t.Errorf("%d stops of a warm runtime", n)
	}
}

func TestBusyWarmRuntimeGetsASecond(t *testing.T) {
	tool, out, log := testTool(t)
	c := checkout(t, "example/game")
	if err := runTests(tool, c); err != nil {
		t.Fatal(err)
	}
	name := strings.TrimSpace(strings.Split(strings.Split(out(), "runtime: ")[1], "\n")[0])
	lanes, err := tool.testLanes(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := lanes[0].lockRuntime(strings.Trim(name, `"`))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := runTests(tool, c); err != nil {
		t.Fatal(err)
	}
	if got := rents(t, log); len(got) != 2 {
		t.Errorf("rented %v, want a second while the first is busy", got)
	}
}

func TestRuntimeThatReportsNoExitStatusIsStopped(t *testing.T) {
	tool, out, log := testTool(t)
	t.Setenv("FAKE_TEST_EXIT", "none")
	err := runTests(tool, checkout(t, "example/game"))
	if err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("err = %v", err)
	}
	if n := stopped(t, log); n != 1 {
		t.Errorf("%d stops, want 1", n)
	}
	if o := out(); o != "" {
		t.Errorf("printed a result for a run that did not finish: %s", o)
	}
}

func TestAccountTwoBelowItsFloorIsLeftAlone(t *testing.T) {
	tool, _, log := testTool(t)
	t.Setenv("FAKE_COLAB_BALANCE2", "25.00")
	if err := runTests(tool, checkout(t, "example/game")); err != nil {
		t.Fatal(err)
	}
	if got := rents(t, log); !slices.Equal(got, []string{"1"}) {
		t.Errorf("rented on %v, want account 1 only", got)
	}
}

func TestMonthlyCapRefusesBeforeRenting(t *testing.T) {
	tool, _, log := testTool(t)
	// 400 hours at 0.08 units an hour is 32 units.
	now := time.Now()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	var all []rental
	for i := range 400 {
		all = append(all, rental{Name: "old", Account: "2", Start: from.Add(time.Duration(i) * time.Nanosecond), End: from.Add(time.Hour)})
	}
	raw, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tool.Ledger, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	err = runTests(tool, checkout(t, "example/game"))
	if err == nil || !strings.Contains(err.Error(), "of this month's 30 units") {
		t.Fatalf("err = %v", err)
	}
	if got := rents(t, log); len(got) != 0 {
		t.Errorf("rented %v over the cap", got)
	}
}

func TestMonthUnitsCountsOnlyThisMonth(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	all := []rental{
		{Start: time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)}, // 4 h
		{Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},                                                      // never seen to stop: 24 h
	}
	if got, want := monthUnits(all, now), 28*0.08; got < want-1e-9 || got > want+1e-9 {
		t.Errorf("monthUnits = %v, want %v", got, want)
	}
}

// Colab refusing both accounts is asked again until one grants.
func TestRefusedRunAsksAgain(t *testing.T) {
	tool, out, log := testTool(t)
	sessions := os.Getenv("FAKE_COLAB_SESSIONS")
	// Account 1 holds all it may; account 2's list is full too until a stop.
	if err := os.WriteFile(sessions, []byte("other|L4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(tool.StateDir, "account2", "sessions.json")
	if err := os.MkdirAll(filepath.Dir(second), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("spare|T4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_COLAB_LIMIT", "1")
	go func() {
		for len(rents(t, log)) < 3 {
			time.Sleep(10 * time.Millisecond)
		}
		_ = os.WriteFile(second, nil, 0o600)
	}()
	if err := runTests(tool, checkout(t, "example/game")); err != nil {
		t.Fatal(err)
	}
	if got := rents(t, log); len(got) < 3 || got[0] != "2" || got[1] != "1" {
		t.Errorf("asked %v, want account 2, then 1, then again", got)
	}
	if !strings.Contains(out(), "exit: 0") {
		t.Error("no result after the wait")
	}
	all, err := tool.book(nil)
	if err != nil || len(all) != 1 {
		t.Errorf("ledger = %v, %v; a refused ask costs nothing", all, err)
	}
}

func TestIdleTestRuntimeStopsAndEndsItsRental(t *testing.T) {
	tool, _, log := testTool(t)
	if err := tool.Warm(context.Background(), testConfig()); err != nil {
		t.Fatal(err)
	}
	all, err := tool.book(nil)
	if err != nil || len(all) != 1 || !all[0].End.IsZero() {
		t.Fatalf("ledger = %+v, %v", all, err)
	}
	lanes, err := tool.testLanes(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	lanes[0].Idle = 100 * time.Millisecond
	if err := lanes[0].Reap(all[0].Name); err != nil {
		t.Fatal(err)
	}
	if n := stopped(t, log); n != 1 {
		t.Errorf("%d stops, want 1", n)
	}
	if all, _ = tool.book(nil); all[0].End.IsZero() {
		t.Error("the rental is still open")
	}
}

func TestStopLeavesABusyRuntimeAndGPURuntimes(t *testing.T) {
	tool, out, _ := testTool(t)
	if err := tool.Warm(context.Background(), testConfig()); err != nil {
		t.Fatal(err)
	}
	out()
	appendSession("fmgpu-demo-1-l4-1700000000", "L4")
	all, _ := tool.book(nil)
	lanes, err := tool.testLanes(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := lanes[0].lockRuntime(all[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := tool.StopTests(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if o := out(); !strings.Contains(o, "a run is on it") || strings.Contains(o, "fmgpu-") {
		t.Errorf("stop with a busy runtime:\n%s", o)
	}
	unlock()
	if err := tool.StopTests(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if o := out(); !strings.Contains(o, "stopped") {
		t.Errorf("stop:\n%s", o)
	}
}

// The cell itself, run by bash here with /content moved into a temporary folder:
// a tool is checked and unpacked, its environment set, the files committed with
// an identity, and the command's own exit status reported.
func TestCellRunsTheCommandAfterSetup(t *testing.T) {
	c := checkout(t, "example/game")
	for _, tc := range []struct {
		name, sum, command string
		code               int
		stage, says        string
	}{
		{"passes", "", `read -r typed; echo "typed=[$typed]"; greet && git log -1 --format=%an && cat code.go && echo "$NOTE"`, 0, "tests", "typed=[]\nhello\nCI\npackage pkg // edited\nhello $(id)"},
		{"fails", "", "echo before; exit 4", 4, "tests", "before"},
		{"bad checksum", strings.Repeat("0", 64), "echo unreachable", 1, "setup", "FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := t.TempDir()
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "greet"), []byte("#!/bin/sh\necho hello\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(t.TempDir(), "tool.tar.gz")
			if out, err := exec.Command("tar", "-czf", archive, "-C", bin, "greet").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			sum := tc.sum
			if sum == "" {
				out, err := exec.Command("shasum", "-a", "256", archive).Output()
				if err != nil {
					t.Fatal(err)
				}
				sum = strings.Fields(string(out))[0]
			}
			raw, err := testNotebook("run-1", c.Sub, tc.command, settings.ColabRepo{
				Tools: []settings.ColabTool{{Name: "greeter", URL: "file://" + archive, SHA256: sum}},
				Env:   map[string]string{"PATH": "$TOOLS/greeter:$PATH", "NOTE": "hello $(id)"},
			})
			if err != nil {
				t.Fatal(err)
			}
			packed := filepath.Join(t.TempDir(), "run-1.tar.gz")
			if _, err := pack(context.Background(), c.Root, packed); err != nil {
				t.Fatal(err)
			}
			// Parts far smaller than the archive, so the cell has many to join.
			if parts := sendInParts(t, packed, content, 16); parts < 11 {
				t.Fatalf("the archive went in %d parts", parts)
			}
			var notebook struct {
				Cells []struct{ Source []string }
			}
			if err := json.Unmarshal(raw, &notebook); err != nil {
				t.Fatal(err)
			}
			script := strings.Join(notebook.Cells[0].Source[1:], "") // without %%shell, which also runs it with bash -c
			cmd := exec.Command("bash", "-c", strings.ReplaceAll(script, "/content", content))
			cmd.Stdin = strings.NewReader("waiting for a person\n")
			// GIT_AUTHOR_NAME and friends outrank the identity the cell commits with.
			cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GIT_") })
			said, err := cmd.Output()
			if err != nil {
				t.Fatalf("%v: %s", err, said)
			}
			var heard strings.Builder
			output := &testOutput{w: &heard}
			_, _ = output.Write(said)
			if output.code != tc.code || output.stage != tc.stage || !strings.Contains(heard.String(), tc.says) {
				t.Errorf("exit %d in %q, want %d in %q; said:\n%s", output.code, output.stage, tc.code, tc.stage, heard.String())
			}
			if left, _ := filepath.Glob(filepath.Join(content, "ft-run", "*")); len(left) != 0 {
				t.Errorf("the run's folder is still there: %v", left)
			}
		})
	}
}

// sendInParts uploads file to a fake runtime whose /content is the folder
// content, in parts of at most size bytes, and returns how many arrived.
func sendInParts(t *testing.T, file, content string, size int64) int {
	t.Helper()
	tool, _, _ := testTool(t)
	old := uploadPartBytes
	uploadPartBytes = size
	t.Cleanup(func() { uploadPartBytes = old })
	t.Setenv("FAKE_COLAB_DIR", content)
	if err := tool.uploadInParts(context.Background(), "fmtest-1-1", file, "/content/"+filepath.Base(file)); err != nil {
		t.Fatal(err)
	}
	parts, err := filepath.Glob(filepath.Join(content, filepath.Base(file)+".part-*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(parts)
}

// Intent (a checkout too large for one request reaches the runtime): the archive
// goes in parts no larger than the bound, which joined in name order are the
// archive byte for byte, and a part the runtime refuses once is sent again.
func TestArchiveGoesInBoundedPartsAndJoinsBackExactly(t *testing.T) {
	const size = 1000
	for name, length := range map[string]int{"under one part": 999, "whole parts": 3 * size, "a short last part": 12*size + 1} {
		t.Run(name, func(t *testing.T) {
			body := make([]byte, length)
			_, _ = rand.Read(body)
			file := filepath.Join(t.TempDir(), "run-1.tar.gz")
			if err := os.WriteFile(file, body, 0o600); err != nil {
				t.Fatal(err)
			}
			pause := uploadPause
			uploadPause = time.Millisecond
			t.Cleanup(func() { uploadPause = pause })
			t.Setenv("FAKE_COLAB_REFUSE_ONCE", filepath.Join(t.TempDir(), "refused"))
			content := t.TempDir()
			if got, want := sendInParts(t, file, content, size), (length+size-1)/size; got != want {
				t.Fatalf("%d parts, want %d", got, want)
			}
			parts, _ := filepath.Glob(filepath.Join(content, "*"))
			var joined []byte
			for _, part := range parts { // Glob sorts, as the cell's shell does
				raw, err := os.ReadFile(part)
				if err != nil {
					t.Fatal(err)
				}
				if len(raw) > size {
					t.Errorf("%s holds %d bytes", filepath.Base(part), len(raw))
				}
				joined = append(joined, raw...)
			}
			if !bytes.Equal(joined, body) {
				t.Errorf("joined %d bytes differ from the %d sent", len(joined), len(body))
			}
		})
	}
}
