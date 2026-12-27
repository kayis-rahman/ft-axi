// The intent under test, as asked: before the nightly starts an Xcode Cloud
// build, set the product's next build number to the commit's YYMMDDHH number;
// run asc with its automatic sign-in off and never sign in; refuse when the
// counter is already above the number; fail clearly when the web session has
// ended. The counter's 62 and 26122721 and the ended session's answer are
// readings of asc 7.19.2 on 27 December 2026; the shape of its counter answers
// is the one asc's source prints.
package ftrelease

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	product = "00000000-0000-0000-0000-000000000000"
	live    = `{"authenticated":true,"passwordStored":true,"autoSignIn":false}`
	ended   = `{"authenticated":false,"passwordStored":true,"autoSignIn":false}`

	counterArgs = "web xcode-cloud settings next-build-number "
	statusCall  = "1 web auth status --output json"
	showCall    = "1 " + counterArgs + "show --product-id " + product + " --output json"
	setCall     = "1 " + counterArgs + "set --product-id " + product + " --output json --value 26122721 --confirm"
)

// TestMain also answers as asc: the tests link that name to this binary. It
// keeps the counter in a file and logs each call, led by the sign-in setting it
// was run with.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) != "asc" {
		os.Exit(m.Run())
	}
	dir := os.Getenv("FT_RELEASE_STAND_IN")
	file := func(name string) string { return filepath.Join(dir, name) }
	log, err := os.OpenFile(file("calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	words := strings.Join(os.Args[1:], " ")
	fmt.Fprintln(log, os.Getenv("ASC_WEB_NO_AUTO_LOGIN"), words)
	log.Close()
	read := func(name string) string {
		data, _ := os.ReadFile(file(name))
		return string(data)
	}
	switch {
	case strings.HasPrefix(words, "web auth status "):
		fmt.Println(read("session"))
	case strings.HasPrefix(words, counterArgs+"show "):
		fmt.Printf(`{"productId":%q,"nextBuildNumber":%s}`, product, read("counter"))
	case strings.HasPrefix(words, counterArgs+"set "):
		if why := read("refusal"); why != "" {
			fmt.Fprintln(os.Stderr, why)
			os.Exit(1)
		}
		value := os.Args[slices.Index(os.Args, "--value")+1]
		previous := read("counter")
		if err := os.WriteFile(file("counter"), []byte(value), 0o600); err != nil {
			panic(err)
		}
		fmt.Printf(`{"productId":%q,"previousNextBuildNumber":%s,"nextBuildNumber":%s,"updated":true}`, product, previous, value)
	default:
		fmt.Fprintln(os.Stderr, "unexpected call")
		os.Exit(2)
	}
	os.Exit(0)
}

// standIn is an app at commit number 26122721 with only the stand-in asc and git
// within reach.
func standIn(t *testing.T, session, counter string) app {
	t.Helper()
	a := newApp(t)
	bin := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"asc": self, "git": git} {
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	dir := t.TempDir()
	t.Setenv("FT_RELEASE_STAND_IN", dir)
	// A caller that allows signing in must not reach asc with it.
	t.Setenv("ASC_WEB_NO_AUTO_LOGIN", "0")
	for name, text := range map[string]string{"session": session, "counter": counter} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func calls(t *testing.T, want ...string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("FT_RELEASE_STAND_IN"), "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var got []string
	if len(data) > 0 {
		got = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
	if !slices.Equal(got, want) {
		t.Errorf("asc was run as:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func setNumber(a app, code int) string {
	a.t.Helper()
	return a.run(code, "set-xcode-number", "--product-id", product)
}

func TestTheNextXcodeCloudBuildNumberBecomesTheCommits(t *testing.T) {
	a := standIn(t, live, "62")
	has(t, setNumber(a, 0), "build: 26122721\n", "previous_next_build: 62\n", "next_build: 26122721\n", "changed: true")
	calls(t, statusCall, showCall, setCall)
}

// A second run before the build starts: asc refuses to set an equal value.
func TestACounterAlreadyAtTheNumberIsLeftAlone(t *testing.T) {
	a := standIn(t, live, "26122721")
	has(t, setNumber(a, 0), "previous_next_build: 26122721\n", "changed: false")
	calls(t, statusCall, showCall)
}

func TestACounterAboveTheNumberIsRefused(t *testing.T) {
	a := standIn(t, live, "26122722")
	has(t, setNumber(a, 1), "already above", "26122722", "26122721", "cannot be lowered")
	calls(t, statusCall, showCall)
}

func TestAnEndedWebSessionStopsBeforeTheCounterIsAsked(t *testing.T) {
	a := standIn(t, ended, "62")
	has(t, setNumber(a, 1), "the Apple web session has ended", "asc web auth login")
	calls(t, statusCall)
}

// An answer with no number must not read as a counter below every commit.
func TestAnAnswerWithoutANumberChangesNothing(t *testing.T) {
	a := standIn(t, live, "null")
	has(t, setNumber(a, 1), "no nextBuildNumber")
	calls(t, statusCall, showCall)
}

func TestAFailedSetIsReportedWithWhatAscSaid(t *testing.T) {
	a := standIn(t, live, "62")
	const why = "changing the next build number requires the App Store Connect Admin or App Manager role"
	if err := os.WriteFile(filepath.Join(os.Getenv("FT_RELEASE_STAND_IN"), "refusal"), []byte(why), 0o600); err != nil {
		t.Fatal(err)
	}
	has(t, setNumber(a, 1), "setting the next build number to 26122721", why)
}

func TestSettingTheNumberNeedsAProduct(t *testing.T) {
	a := standIn(t, live, "62")
	a.run(2, "set-xcode-number")
	calls(t)
}
