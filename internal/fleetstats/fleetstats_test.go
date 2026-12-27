package fleetstats

// Intent, for every test here unless it says otherwise: fm-stats 'tokens'
// prints spend by task and model, the first mate's cost by wake kind,
// pictures read and reports per task; 'review --project KEY' writes one
// summary of merged work, waits, rework and spend; it only reads and never
// prints message or log content.
//
// testdata/record holds answers the app's record gave to these queries, with
// task keys and titles replaced. testdata/firstmate and testdata/task are
// lines of real session logs cut to the fields read, with every message text
// and file name replaced.

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var queryFile = map[string]string{
	"models": "models", "task spend": "spend", "task list": "tasks", "reports": "reports", "report totals": "report_totals",
	"project": "project", "merged": "merged", "closed": "closed", "waits": "waits",
	"longest waits": "waiters", "rework": "rework", "captain replies": "replies",
	"project spend": "pspend",
}

func recorded(t *testing.T) Record {
	t.Helper()
	return func(q Query, params ...string) ([]Row, error) {
		f, err := os.Open(filepath.Join("testdata", "record", queryFile[q.Name]+".jsonl"))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		rows, err := ParseRows(bufio.NewScanner(f))
		if err != nil {
			return nil, err
		}
		// The record applies a query's own limit and offset.
		offset, limit, n := 0, len(rows), len(params)
		if strings.HasSuffix(q.SQL, "LIMIT ? OFFSET ?") {
			limit, _ = strconv.Atoi(params[n-2])
			offset, _ = strconv.Atoi(params[n-1])
		} else if strings.HasSuffix(q.SQL, "LIMIT ?") {
			limit, _ = strconv.Atoi(params[n-1])
		}
		offset = min(offset, len(rows))
		return rows[offset:min(offset+limit, len(rows))], nil
	}
}

func copyInto(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// firstMateDir holds the three recorded sessions, and the first once more as
// a resumed session repeats it.
func firstMateDir(t *testing.T, dir string) string {
	t.Helper()
	copyInto(t, "testdata/firstmate/a.jsonl", filepath.Join(dir, "a.jsonl"))
	copyInto(t, "testdata/firstmate/b.jsonl", filepath.Join(dir, "b.jsonl"))
	copyInto(t, "testdata/firstmate/c.jsonl", filepath.Join(dir, "c.jsonl"))
	copyInto(t, "testdata/firstmate/a.jsonl", filepath.Join(dir, "resumed.jsonl"))
	return dir
}

func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }

func TestEachModelCallIsBookedOnceToTheWakeBeforeIt(t *testing.T) {
	got, err := FirstMateWakes(firstMateDir(t, t.TempDir()), day(15), day(26))
	if err != nil {
		t.Fatal(err)
	}
	// Added up by hand from the usage numbers in testdata/firstmate, counting
	// each message id once.
	want := map[string]Wake{
		WakeReport:     {Wakes: 5, Calls: 6, Tokens: 681803},
		WakeNotice:     {Wakes: 2, Calls: 5, Tokens: 553260},
		WakeLineWait:   {Wakes: 1, Calls: 2, Tokens: 302259},
		WakeCaptain:    {Wakes: 2, Calls: 3, Tokens: 512480},
		WakeAutomation: {Wakes: 1, Calls: 1, Tokens: 107639},
		WakeScheduled:  {Wakes: 1, Calls: 1, Tokens: 106599},
	}
	if len(got) != len(want) {
		t.Errorf("kinds = %v", got)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %+v, want %+v", k, got[k], w)
		}
	}
}

func TestWakesOutsideTheWindowAreLeftOut(t *testing.T) {
	end := time.Date(2026, 12, 17, 17, 30, 0, 0, time.UTC)
	got, err := FirstMateWakes(firstMateDir(t, t.TempDir()), day(17), end)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Wake{
		WakeReport:    {Wakes: 1, Calls: 1, Tokens: 106121},
		WakeScheduled: {Wakes: 1, Calls: 1, Tokens: 106599},
	}
	if len(got) != len(want) || got[WakeReport] != want[WakeReport] || got[WakeScheduled] != want[WakeScheduled] {
		t.Errorf("kinds = %+v, want %+v", got, want)
	}
}

func TestOnlyTheAppsOwnMarkerStartsAWake(t *testing.T) {
	if k, ok := wakeKind("the report said FIRSTMATE_OP: v1 wake agent: was seen"); ok {
		t.Errorf("a quoted marker started a %q wake", k)
	}
}

func TestPicturesReadCountsPictureReadsOnly(t *testing.T) {
	dir := t.TempDir()
	// Twice, as a resumed session repeats its history.
	copyInto(t, "testdata/task/s.jsonl", filepath.Join(dir, "s.jsonl"))
	copyInto(t, "testdata/task/s.jsonl", filepath.Join(dir, "resumed.jsonl"))
	// The fixture has 14 reads of pictures and 3 of other files; 10 of the
	// pictures were read before 22:34.
	for _, c := range []struct {
		until time.Time
		want  int
	}{{day(27), 14}, {time.Date(2026, 12, 25, 22, 34, 0, 0, time.UTC), 10}} {
		n, found, err := PicturesRead(dir, day(25), c.until)
		if err != nil || !found || n != c.want {
			t.Errorf("until %v: n = %d found = %v err = %v, want %d", c.until, n, found, err, c.want)
		}
	}
}

// Intent: pictures read counts every task's reads, whichever agent ran it.
func TestPicturesReadCountsPiLogs(t *testing.T) {
	dir := t.TempDir()
	copyInto(t, "testdata/task/pi.jsonl", filepath.Join(dir, "pi.jsonl"))
	// The fixture has 3 reads of pictures and 1 of another file.
	n, found, err := PicturesRead(dir, day(14), day(26))
	if err != nil || !found || n != 3 {
		t.Errorf("n = %d found = %v err = %v, want 3", n, found, err)
	}
}

// Intent: a long window answers, though the record cuts long answers.
func TestEveryRowReadsPastOnePage(t *testing.T) {
	rows, err := everyRow(recorded(t), qRework, 4, "0", "1", "DEMO")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, r := range rows {
		keys = append(keys, r.Str("key"))
	}
	if got, want := strings.Join(keys, " "), "DEMO-1 DEMO-10 DEMO-4 DEMO-2 DEMO-3 DEMO-11"; got != want {
		t.Errorf("keys = %q, want %q", got, want)
	}
}

func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	rest := out
	for _, l := range lines {
		i := strings.Index(rest, l+"\n")
		if i < 0 {
			t.Errorf("no line %q in order in:\n%s", l, out)
			return
		}
		rest = rest[i+len(l):]
	}
}

func TestTokensPrintsSpendWakesPicturesAndReports(t *testing.T) {
	data := t.TempDir()
	firstMateDir(t, filepath.Join(data, "firstmate", "claude"))
	copyInto(t, "testdata/task/s.jsonl", filepath.Join(data, "crewmates", "aaaa0002", "sessions", "s.jsonl"))
	var b strings.Builder
	if err := Tokens(&b, recorded(t), data, Window{day(15), day(26)}, 3, nil); err != nil {
		t.Fatal(err)
	}
	// Totals are the sums of the rows in testdata/record; the wake dollars are
	// each kind's share of the logged tokens times the first mate's 72.12.
	wantLines(t, b.String(),
		"  claude-sonnet-5-6,2611.4M,681.98",
		"  gemini-4-carbon,9.8M,null",
		"total:\n  tokens: 2887.5M\n  usd: 760.93",
		"first_mate:\n  tokens: 433.0M\n  usd: 72.12",
		"  DEMO-12,claude-opus-5-6,64.5M,45.31",
		"  crew report,5,0.7M,21.72",
		"  heavy-run waiting notice,1,0.3M,9.63",
		`wakes_logged: the logs here hold 2.3M of the 433.0M first mate tokens in the record (1%); usd splits the recorded cost by token share`,
		`pictures: 14 pictures read by 1 tasks; session logs on this computer cover 1 of 2 tasks with spend`,
		"  DEMO-6,14",
		`reports: "1512 reports from 238 tasks, 6.4 per reporting task"`,
		`reports_by_task_count: 3 of 238 tasks that reported`,
		"  DEMO-4,77",
		"  DEMO-7,37",
	)
	if strings.Contains(b.String(), "DEMO-8") {
		t.Error("the fourth report row is listed though 3 were asked for")
	}
	for _, private := range []string{"redacted", "has waited 31 minutes"} {
		if strings.Contains(b.String(), private) {
			t.Errorf("log content %q was printed", private)
		}
	}
}

func TestReviewSummarisesMergedWorkWaitsReworkAndSpend(t *testing.T) {
	var b strings.Builder
	if err := Review(&b, recorded(t), "DEMO", Window{day(19), day(26)}, 2, nil); err != nil {
		t.Fatal(err)
	}
	// Sums and orders worked out by hand from testdata/record.
	wantLines(t, b.String(),
		`merged_total: 3 tasks merged; they cost 10.12 USD in all`,
		"  DEMO-3,3.67,Title of DEMO-3",
		"  merged,3",
		"  waiting-on-you,9.6,7",
		"  DEMO-10,9.9",
		`  DEMO-3,5.4`,
		`rework_count: "2 of 6 tasks with rework, after the row for all of them"`,
		"rework[3]{task,total,findings,replies}:",
		"  all,18,1,12",
		"  DEMO-4,10,0,7",
		"  DEMO-1,4,0,4",
		"  claude-sonnet-5-6,12,116.3M,28.69",
		"spend_total:\n  tokens: 116.6M\n  usd: 28.87",
	)
}

func TestReviewOfAnUnknownProjectFails(t *testing.T) {
	none := func(Query, ...string) ([]Row, error) { return nil, nil }
	var b strings.Builder
	if err := Review(&b, none, "NOPE", Window{day(19), day(26)}, 2, nil); err == nil || b.Len() > 0 {
		t.Errorf("err = %v, printed %q", err, b.String())
	}
}
