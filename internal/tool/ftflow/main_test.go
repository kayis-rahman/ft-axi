// The intent under test, from the approved plan's first part: a command records
// the Flow credit balance seen for one account (daily credits, monthly credits,
// billing day and time seen) in one local state file, with the account given as
// an argument, and it keeps the latest reading. The figures are the plan's: 50
// daily and 1,000 monthly credits on AI Pro.
package ftflow

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
)

var now = time.Date(2026, 12, 27, 19, 0, 0, 0, time.UTC)

// home gives the test an empty home folder and returns the state file's path.
func home(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	invocation.Set(false, []string{"flow"})
	t.Cleanup(func() { invocation.Set(false, nil) })
	return filepath.Join(dir, ".local", "state", "ft-axi", "flow-credits.json")
}

func run(t *testing.T, wantCode int, args ...string) string {
	t.Helper()
	var out strings.Builder
	if code := command(args, now, &out); code != wantCode {
		t.Fatalf("%v exited %d, want %d; printed: %s", args, code, wantCode, out.String())
	}
	return out.String()
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func equal(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got:\n%swant:\n%s", got, want)
	}
}

const table = "[1]{account,daily,monthly,billing_day,seen}:\n"

func TestRecordsTheBalanceSeenInTheStateFile(t *testing.T) {
	path := home(t)
	out := run(t, 0, "record", "main", "--daily", "50", "--monthly", "980", "--billing-day", "14")
	equal(t, out, "recorded"+table+"  main,50,980,14,\"2026-12-27T19:00:00Z\"\n")
	equal(t, read(t, path), `{
  "accounts": {
    "main": {
      "daily": 50,
      "monthly": 980,
      "billingDay": 14,
      "seen": "2026-12-27T19:00:00Z"
    }
  }
}
`)
}

func TestALaterReadingReplacesTheBalanceAndKeepsTheBillingDay(t *testing.T) {
	home(t)
	run(t, 0, "record", "main", "--daily", "50", "--monthly", "980", "--billing-day", "14", "--seen", "2026-12-27T09:00:00Z")
	run(t, 0, "record", "second", "--daily", "50", "--monthly", "400", "--billing-day", "3", "--seen", "2026-12-27T09:00:00Z")
	run(t, 0, "record", "main", "--daily", "0", "--monthly", "930")
	out := run(t, 0)
	want := "flow_credits[2]{account,daily,monthly,billing_day,seen}:\n" +
		"  main,0,930,14,\"2026-12-27T19:00:00Z\"\n" +
		"  second,50,400,3,\"2026-12-27T09:00:00Z\"\n"
	if !strings.Contains(out, want) {
		t.Errorf("no %q in:\n%s", want, out)
	}
}

func TestAnOlderReadingDoesNotReplaceANewerOne(t *testing.T) {
	path := home(t)
	run(t, 0, "record", "main", "--daily", "20", "--monthly", "930", "--billing-day", "14")
	before := read(t, path)
	out := run(t, 0, "record", "main", "--daily", "50", "--monthly", "980", "--seen", "2026-12-27T09:00:00Z")
	equal(t, out, "unchanged: a reading seen later is already kept\nkept"+table+"  main,20,930,14,\"2026-12-27T19:00:00Z\"\n")
	equal(t, read(t, path), before)
}

func TestAnIncompleteOrImpossibleReadingRecordsNothing(t *testing.T) {
	path := home(t)
	for _, c := range []struct{ args, want string }{
		{"--monthly 980 --billing-day 14", "--daily is required"},
		{"--daily 50 --billing-day 14", "--monthly is required"},
		{"--daily 50 --monthly 980", "--billing-day is required"},
		{"--daily -1 --monthly 980 --billing-day 14", "--daily cannot be below 0"},
		{"--daily 50 --monthly 980 --billing-day 32", "1 to 31"},
		{"--daily 50 --monthly 980 --billing-day 0", "1 to 31"},
		{"--daily 50 --monthly 980 --billing-day 14 --seen 6pm", "is not a time"},
		{"--daily 50 --monthly 980 --billing-day 14 --seen 2026-12-28T09:00:00Z", "in the future"},
	} {
		out := run(t, 2, append([]string{"record", "main"}, strings.Fields(c.args)...)...)
		if !strings.Contains(out, c.want) {
			t.Errorf("%s printed %q, without %q", c.args, out, c.want)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a refused reading was recorded: %v", err)
	}
}

// A file that cannot be parsed holds readings someone may still recover.
func TestADamagedStateFileIsNotOverwritten(t *testing.T) {
	path := home(t)
	run(t, 0, "record", "main", "--daily", "50", "--monthly", "980", "--billing-day", "14")
	cut := read(t, path)[:40]
	if err := os.WriteFile(path, []byte(cut), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 1, "record", "second", "--daily", "50", "--monthly", "400", "--billing-day", "3")
	equal(t, read(t, path), cut)
}

// Several crews share the one file, so two recording at once must both be kept.
func TestReadingsRecordedAtOnceAreAllKept(t *testing.T) {
	home(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out strings.Builder
			args := []string{"record", fmt.Sprintf("account-%02d", i), "--daily", "50", "--monthly", "1000", "--billing-day", "14"}
			if code := command(args, now, &out); code != 0 {
				t.Errorf("exit %d: %s", code, out.String())
			}
		}()
	}
	wg.Wait()
	if out := run(t, 0); !strings.Contains(out, "flow_credits[40]{") {
		t.Errorf("readings were lost:\n%s", out)
	}
}
