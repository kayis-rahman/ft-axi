package linefree

import (
	"os"
	"testing"
)

// Intent: the approved plan's list tool reads the Mac mini's own readings
// (goal: "Checked by Go tests on readings recorded on the Mac mini"). The
// fixtures under testdata are those readings, copied from the Mac mini's
// its task's evidence folder and its heavy-run line record.

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParsePSReadsEveryRowOfTheMiniReading(t *testing.T) {
	procs, err := ParsePS(readFixture(t, "mini-ps.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The recorded reading has 1163 rows, one per process.
	if len(procs) != 1163 {
		t.Fatalf("rows = %d, want 1163", len(procs))
	}
	var brave Proc
	for _, p := range procs {
		if p.PID == 66381 {
			brave = p
		}
	}
	want := Proc{PID: 66381, PPID: 1, PGID: 66381, ResidentBytes: 112496 * 1024, Started: "Wed Dec 23 19:43:13 2026", Name: "Brave Browser"}
	if brave != want {
		t.Fatalf("brave row = %+v, want %+v", brave, want)
	}
}

func TestParsePSKeepsNamesWithSpaces(t *testing.T) {
	procs, err := ParsePS([]byte("9693  9668  9668 312624 Tue Dec 22 22:59:01 2026     Infinitary Helpe\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(procs) != 1 || procs[0].Name != "Infinitary Helpe" || procs[0].Started != "Tue Dec 22 22:59:01 2026" {
		t.Fatalf("got %+v", procs)
	}
}

func TestParsePSRejectsARowWithoutABirth(t *testing.T) {
	if _, err := ParsePS([]byte("9693  9668  9668 312624 Tue Dec\n")); err == nil {
		t.Fatal("a row cut short in its birth must be an error, not a shorter process list")
	}
}

func TestParseLsofCwdReadsEveryWorkingFolder(t *testing.T) {
	cwds, err := ParseLsofCwd(readFixture(t, "mini-lsof-cwd.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The recorded reading has one working folder for each of its 967 processes.
	if len(cwds) != 967 {
		t.Fatalf("working folders = %d, want 967", len(cwds))
	}
	const taskWorktree = "/Users/example/Library/Application Support/infinitary/worktrees/09d0ba73"
	if cwds[2481] != taskWorktree {
		t.Fatalf("pid 2481 folder = %q, want %q", cwds[2481], taskWorktree)
	}
}

func TestParseHoldsReadsTheMiniLine(t *testing.T) {
	holds, err := ParseHolds(readFixture(t, "mini-holds.json"))
	if err != nil {
		t.Fatal(err)
	}
	// The line record on the Mac mini held 13 runs when it was recorded.
	if len(holds) != 13 {
		t.Fatalf("runs = %d, want 13", len(holds))
	}
	want := Hold{
		ID:      "10f6bf17-7514-4c16-8af5-a9d5b2c5e081",
		TaskID:  "1ee592b3",
		PID:     9452,
		Started: "Wed Dec 23 19:33:24 2026",
		State:   "waiting",
	}
	if holds[0] != want {
		t.Fatalf("first run = %+v, want %+v", holds[0], want)
	}
}

func TestParseHoldsRejectsAnUnknownState(t *testing.T) {
	data := []byte(`[{"id":"a","taskId":"1ee592b3","pid":9452,"started":"Wed Dec 23 19:33:24 2026","state":"paused"}]`)
	if _, err := ParseHolds(data); err == nil {
		t.Fatal("a run in a state the app does not write must make the record unreadable")
	}
}

func TestParseLeftoversKeepsProgramsAndStopLabelsOnly(t *testing.T) {
	data := []byte(`{"stops":[{"id":"s1","label":"Pi preview dashboard","command":"do not show this","outcome":"failed","exitCode":255}],"programs":[{"pid":2601,"name":"SimulatorTrampol","started":"Tue Dec 22 20:07:09 2026"}]}`)
	rec, err := ParseLeftovers("4b18c0c7", data)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Task != "4b18c0c7" || len(rec.Stops) != 1 || rec.Stops[0] != "Pi preview dashboard" {
		t.Fatalf("stops = %+v", rec.Stops)
	}
	want := Program{PID: 2601, Name: "SimulatorTrampol", Started: "Tue Dec 22 20:07:09 2026"}
	if len(rec.Programs) != 1 || rec.Programs[0] != want {
		t.Fatalf("programs = %+v, want [%+v]", rec.Programs, want)
	}
}

func TestParseLeftoversRejectsAProgramWithoutABirth(t *testing.T) {
	if _, err := ParseLeftovers("4b18c0c7", []byte(`{"programs":[{"pid":2601,"name":"x"}]}`)); err == nil {
		t.Fatal("a kept program with no birth cannot be matched, so the record must be unreadable")
	}
}

func TestParseLsofPIDsReadsListeningProcesses(t *testing.T) {
	pids, err := ParseLsofPIDs([]byte("p80\nf5\nn*:8080\np443\nf6\nn*:443\n"))
	if err != nil {
		t.Fatal(err)
	}
	// Only "p" lines name processes; the file number 5 is not a process.
	if len(pids) != 2 || !pids[80] || !pids[443] {
		t.Fatalf("listening = %v, want processes 80 and 443 only", pids)
	}
}
