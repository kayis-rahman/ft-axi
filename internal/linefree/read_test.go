package linefree

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Intent: the list reads the same records the app writes, in the places the
// app keeps them on each computer, and reads nothing it cannot verify. A
// reading that fails keeps what it cannot tell apart and says so.

// miniRunner answers the three read-only commands from the Mac mini's recorded
// readings. Any other command is a test failure: the list must read only.
func miniRunner(t *testing.T, commands *[]string) Runner {
	t.Helper()
	return func(name string, args ...string) ([]byte, error) {
		*commands = append(*commands, name+" "+strings.Join(args, " "))
		switch {
		case name == psPath:
			return readFixture(t, "mini-ps.txt"), nil
		case name == lsofPath && strings.Contains(strings.Join(args, " "), "-d cwd"):
			return readFixture(t, "mini-lsof-cwd.txt"), nil
		case name == lsofPath && strings.Contains(strings.Join(args, " "), "-iTCP"):
			return nil, nil
		}
		t.Fatalf("the list ran %s %v; it may only read", name, args)
		return nil, nil
	}
}

// computerHome lays out the app's records as the Mac mini keeps them: the
// line record in infinitary/load, and one task that kept a program in
// infinitary/crewmates.
func computerHome(t *testing.T, holds []byte) string {
	t.Helper()
	home := t.TempDir()
	base := filepath.Join(home, "Library", "Application Support", "infinitary")
	mustWrite(t, filepath.Join(base, "load", "holds.json"), holds)
	marker := filepath.Join(base, "crewmates", ".left-behind")
	if err := os.MkdirAll(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(marker, "4b18c0c7"), nil)
	mustWrite(t, filepath.Join(base, "crewmates", "4b18c0c7", "leftovers.json"),
		[]byte(`{"stops":[{"id":"s1","label":"Pi preview dashboard","outcome":"failed","exitCode":255}],"programs":[{"pid":2601,"name":"SimulatorTrampol","started":"Tue Dec 22 20:07:09 2026"}]}`))
	return home
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGatherReadsTheMiniReadingEndToEnd(t *testing.T) {
	home := computerHome(t, readFixture(t, "mini-holds.json"))
	var commands []string
	rep := Gather(home, miniRunner(t, &commands), 256*mib)

	if rep.LineState != "read" || len(rep.Line) != 13 {
		t.Fatalf("line state %q with %d runs, want read with 13", rep.LineState, len(rep.Line))
	}
	if len(rep.Leftovers) != 1 || !rep.Leftovers[0].Running || rep.Leftovers[0].PID != 2601 {
		t.Fatalf("leftovers = %+v, want program 2601 of task 4b18c0c7 running", rep.Leftovers)
	}
	if len(rep.KeptStops) != 1 || rep.KeptStops[0].Count != 1 {
		t.Fatalf("kept stops = %+v", rep.KeptStops)
	}
	if len(rep.Programs) != 5 {
		t.Fatalf("listed %d large programs, want 5", len(rep.Programs))
	}
	if len(rep.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", rep.Warnings)
	}
	if len(commands) != 3 {
		t.Errorf("ran %d commands, want the three reads: %v", len(commands), commands)
	}
}

func TestGatherWithoutAProcessTableListsNothing(t *testing.T) {
	home := computerHome(t, readFixture(t, "mini-holds.json"))
	failing := func(name string, args ...string) ([]byte, error) {
		return nil, errors.New("ps exited 1")
	}
	rep := Gather(home, failing, 256*mib)

	if len(rep.Programs) != 0 || len(rep.Line) != 0 {
		t.Fatalf("with no process table the list shows nothing, got %d programs and %d runs", len(rep.Programs), len(rep.Line))
	}
	if len(rep.Warnings) == 0 || !strings.Contains(rep.Warnings[0], "process table") {
		t.Errorf("warnings = %v, want the process table named", rep.Warnings)
	}
}

func TestGatherKeepsProgramsWhenTheLineRecordIsBroken(t *testing.T) {
	home := computerHome(t, []byte(`{"runs": "not a list"}`))
	var commands []string
	rep := Gather(home, miniRunner(t, &commands), 256*mib)

	if rep.LineState != "unreadable" {
		t.Fatalf("line state = %q, want unreadable", rep.LineState)
	}
	if len(rep.Programs) != 5 {
		t.Fatalf("listed %d programs with a broken record, want all 5 kept", len(rep.Programs))
	}
	if len(rep.Warnings) == 0 {
		t.Error("a broken line record must be named in the warnings")
	}
}

func TestLocateRefusesTwoLineRecords(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, "Library", "Application Support", "infinitary")
	mustWrite(t, filepath.Join(base, "load", "holds.json"), []byte("[]"))
	mustWrite(t, filepath.Join(base, "work", "load", "holds.json"), []byte("[]"))

	p := Locate(home)
	if p.HoldsFile != "" || !strings.Contains(p.HoldsErr, "more than one") {
		t.Fatalf("locate = %+v, want two records refused", p)
	}
}

func TestLocateFindsTheWorkComputersRecord(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, "Library", "Application Support", "infinitary")
	want := filepath.Join(base, "work", "load", "holds.json")
	mustWrite(t, want, []byte("[]"))

	p := Locate(home)
	if p.HoldsErr != "" || p.HoldsFile != want {
		t.Fatalf("locate = %+v, want %s", p, want)
	}
}

func TestReadTaskRecordsReportsARecordItCannotRead(t *testing.T) {
	home := computerHome(t, []byte("[]"))
	root := filepath.Join(home, "Library", "Application Support", "infinitary", "crewmates")
	mustWrite(t, filepath.Join(root, ".left-behind", "9a9a9a9a"), nil)
	mustWrite(t, filepath.Join(root, "9a9a9a9a", "leftovers.json"), []byte(`{"programs":[{"pid":0}]}`))

	recs, warnings := ReadTaskRecords([]string{root})
	if len(recs) != 1 || recs[0].Task != "4b18c0c7" {
		t.Fatalf("records = %+v, want only the readable one", recs)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "9a9a9a9a") {
		t.Fatalf("warnings = %v, want the broken record named", warnings)
	}
}
