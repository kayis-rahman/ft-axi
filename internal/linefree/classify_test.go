package linefree

import (
	"testing"
)

// Intent: the approved plan's list part. It lists finished-task leftovers and
// large kept programs with their resident memory and the reason each is kept,
// and it never names a program as closable. Protected kinds (Infinitary and
// its programs, browsers, simulators, CI runners) keep their reason even when
// the line or a port also applies.

const mib = 1 << 20

// miniInput reads the Mac mini's recorded reading through the real parsers.
func miniInput(t *testing.T, minBytes uint64) Input {
	t.Helper()
	procs, err := ParsePS(readFixture(t, "mini-ps.txt"))
	if err != nil {
		t.Fatal(err)
	}
	cwds, err := ParseLsofCwd(readFixture(t, "mini-lsof-cwd.txt"))
	if err != nil {
		t.Fatal(err)
	}
	holds, err := ParseHolds(readFixture(t, "mini-holds.json"))
	if err != nil {
		t.Fatal(err)
	}
	return Input{Procs: procs, Cwds: cwds, Listening: map[int]bool{}, Holds: holds, MinBytes: minBytes}
}

func programByPID(t *testing.T, rep Report, pid int) ProgramLine {
	t.Helper()
	for _, p := range rep.Programs {
		if p.PID == pid {
			return p
		}
	}
	t.Fatalf("pid %d is not listed; listed: %v", pid, listedPIDs(rep))
	return ProgramLine{}
}

func listedPIDs(rep Report) []int {
	var out []int
	for _, p := range rep.Programs {
		out = append(out, p.PID)
	}
	return out
}

func TestLargeProgramsOnTheMiniAreListedLargestFirstWithTheirReason(t *testing.T) {
	rep := Classify(miniInput(t, 256*mib))

	// The reading has five programs of 256 MiB or more; their numbers and
	// resident sizes are read from the recorded reading.
	want := []struct {
		pid    int
		reason string
	}{
		{22590, ReasonUnknown},    // VBCSCompiler, 2661648 KiB, its parent is launchd
		{30530, ReasonInfinitary}, // Infinitary Backg, the app's background process
		{74952, ReasonUnknown},    // SpringBoard, a system program
		{24539, ReasonUnknown},    // Demo iOS, parent 74948 is not identified
		{9693, ReasonInfinitary},  // Infinitary Helpe, a child of the app
	}
	if len(rep.Programs) != len(want) {
		t.Fatalf("listed %d programs, want %d: %v", len(rep.Programs), len(want), listedPIDs(rep))
	}
	for i, w := range want {
		got := rep.Programs[i]
		if got.PID != w.pid || got.Reason != w.reason {
			t.Errorf("program %d = pid %d reason %q, want pid %d reason %q", i, got.PID, got.Reason, w.pid, w.reason)
		}
	}
	if got := programByPID(t, rep, 22590).ResidentBytes; got != 2661648*1024 {
		t.Errorf("resident bytes = %d, want %d", got, 2661648*1024)
	}
}

func TestProtectedKindsKeepTheirReasonOnTheMiniReading(t *testing.T) {
	rep := Classify(miniInput(t, 0))

	cases := []struct {
		pid    int
		reason string
		task   string
	}{
		{66381, ReasonBrowser, ""},  // Brave Browser, a root process of the browser
		{5362, ReasonBrowser, ""},   // com.apple.Safari
		{2601, ReasonSimulator, ""}, // SimulatorTrampol
		{21960, ReasonRunner, ""},   // Runner.Listener of a CI job
		{59963, ReasonInfinitary, ""},
		// Line runs 9452 and working folder 2481 are descendants of the app, so
		// the app's protection is the reason they are kept.
		{9452, ReasonInfinitary, ""},
		{2481, ReasonInfinitary, ""},
	}
	for _, c := range cases {
		var got ProgramLine
		found := false
		for _, p := range rep.Programs {
			if p.PID == c.pid {
				got, found = p, true
			}
		}
		if !found {
			t.Errorf("pid %d is not listed at size 0", c.pid)
			continue
		}
		if got.Reason != c.reason || got.Task != c.task {
			t.Errorf("pid %d reason = %q task = %q, want %q task %q", c.pid, got.Reason, got.Task, c.reason, c.task)
		}
	}
}

func TestLineRunsSumTheirGroupsOnTheMiniReading(t *testing.T) {
	rep := Classify(miniInput(t, 256*mib))

	if rep.LineState != "read" || len(rep.Line) != 13 {
		t.Fatalf("line state %q with %d runs, want read with 13", rep.LineState, len(rep.Line))
	}
	byPID := map[int]LineRun{}
	for _, r := range rep.Line {
		byPID[r.PID] = r
	}
	// Group sizes are the rows of the recorded reading whose group is the run's
	// program: five rows, 128016 KiB for the running run of pid 59963. Task
	// 3a70ba05 holds two runs, so runs are looked up by program number.
	running := byPID[59963]
	if !running.LeaderPresent || running.Task != "3a70ba05" || running.Processes != 5 || running.ResidentBytes != 128016*1024 {
		t.Errorf("run of pid 59963 = %+v", running)
	}
	waiting := byPID[9452]
	if waiting.State != "waiting" || waiting.Task != "1ee592b3" || waiting.Processes != 5 || waiting.ResidentBytes != 10512*1024 {
		t.Errorf("run of pid 9452 = %+v", waiting)
	}
}

// A program in the line that no application process is its parent of keeps
// the line's reason. The row is pid 9452's, re-parented to launchd, since the
// recorded reading has no such program outside the app's tree.
func TestLineMembershipGivesItsReasonOutsideTheAppTree(t *testing.T) {
	in := miniInput(t, 0)
	for i := range in.Procs {
		if in.Procs[i].PID == 9452 {
			in.Procs[i].PPID = 1
		}
	}
	rep := Classify(in)
	want := ReasonLine + ", waiting for task 1ee592b3"
	if got := programByPID(t, rep, 9452).Reason; got != want {
		t.Errorf("pid 9452 reason = %q, want %q", got, want)
	}
}

// The recorded reading has no task folder for pid 24539, so this test gives it
// one to check the working-folder reason.
func TestWorkingFolderOfATaskNamesTheTaskWhenNotInTheAppTree(t *testing.T) {
	in := miniInput(t, 256*mib)
	in.Cwds[24539] = "/Users/example/Library/Application Support/infinitary/worktrees/09d0ba73"
	rep := Classify(in)
	p := programByPID(t, rep, 24539)
	if p.Reason != ReasonFolder+" (task 09d0ba73)" || p.Task != "09d0ba73" {
		t.Errorf("pid 24539 = reason %q task %q", p.Reason, p.Task)
	}
}

func TestLeftoverProgramCountsAsRunningOnlyWithItsSavedBirth(t *testing.T) {
	in := miniInput(t, 0)
	in.Records = []TaskRecord{{
		Task:  "4b18c0c7",
		Stops: []string{"Pi preview dashboard"},
		Programs: []Program{
			{PID: 2601, Name: "SimulatorTrampol", Started: "Tue Dec 22 20:07:09 2026"},
			{PID: 2601, Name: "SimulatorTrampol", Started: "Mon Dec 21 09:00:00 2026"}, // number reused by a newer program
			{PID: 99999, Name: "gone", Started: "Tue Dec 22 20:07:09 2026"},
		},
	}}
	rep := Classify(in)

	if len(rep.KeptStops) != 1 || rep.KeptStops[0] != (KeptStops{Task: "4b18c0c7", Count: 1}) {
		t.Errorf("kept stops = %+v", rep.KeptStops)
	}
	if len(rep.Leftovers) != 3 {
		t.Fatalf("leftovers = %d, want 3", len(rep.Leftovers))
	}
	// Sorted by task, then program number; the reused number is the second
	// one saved, and only the saved birth matches the running program.
	var running, reused, gone Leftover
	for _, l := range rep.Leftovers {
		switch {
		case l.PID == 99999:
			gone = l
		case l.Started == "Tue Dec 22 20:07:09 2026":
			running = l
		default:
			reused = l
		}
	}
	if !running.Running || running.ResidentBytes != 864*1024 {
		t.Errorf("running leftover = %+v", running)
	}
	if reused.Running {
		t.Errorf("a number reused by a newer program is not the kept one: %+v", reused)
	}
	if gone.Running {
		t.Errorf("a program that is gone is listed as running: %+v", gone)
	}
	for _, p := range rep.Programs {
		if p.PID == 2601 {
			t.Errorf("a program listed as a leftover must not also be listed as large: %+v", p)
		}
	}
}

func TestUnreadableLineKeepsEveryProgramAndNamesNoRun(t *testing.T) {
	in := miniInput(t, 256*mib)
	in.Holds = nil
	in.HoldsErr = "line record is not a list of runs"
	rep := Classify(in)

	if rep.LineState != "unreadable" || len(rep.Line) != 0 {
		t.Fatalf("line state %q with %d runs; an unreadable record must name no run", rep.LineState, len(rep.Line))
	}
	if len(rep.Programs) != 5 {
		t.Fatalf("listed %d programs, want all 5 kept with their reasons", len(rep.Programs))
	}
	if got := programByPID(t, rep, 30530).Reason; got != ReasonInfinitary {
		t.Errorf("pid 30530 reason = %q, want %q", got, ReasonInfinitary)
	}
	if len(rep.Warnings) == 0 {
		t.Error("an unreadable line record must say so in the warnings")
	}
}

func TestListeningProgramIsKeptForItsPort(t *testing.T) {
	in := miniInput(t, 256*mib)
	in.Listening = map[int]bool{24539: true}
	rep := Classify(in)
	if got := programByPID(t, rep, 24539).Reason; got != ReasonPort {
		t.Errorf("pid 24539 reason = %q, want %q", got, ReasonPort)
	}
}

func TestProtectedKindOutranksAListeningPort(t *testing.T) {
	in := miniInput(t, 0)
	in.Listening = map[int]bool{66381: true}
	rep := Classify(in)
	if got := programByPID(t, rep, 66381).Reason; got != ReasonBrowser {
		t.Errorf("pid 66381 reason = %q, want %q", got, ReasonBrowser)
	}
}

// ciJobInput reads one GitHub runner job recorded on the Mac mini: the pool's
// shell 70025, Runner.Listener 70036, Runner.Worker 70540, then the job's own
// bash 73044 and go 73045.
func ciJobInput(t *testing.T) Input {
	t.Helper()
	procs, err := ParsePS(readFixture(t, "mini-ci-job-ps.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return Input{Procs: procs, Listening: map[int]bool{}}
}

// Intent: the OpenRunner switch plan's free-up protection: a CI runner's job
// processes keep the runner's reason, whatever their own names.
func TestProgramsAJobStartedAreKeptAsTheRunnersJob(t *testing.T) {
	in := ciJobInput(t)
	in.Listening = map[int]bool{73045: true}
	rep := Classify(in)
	for _, pid := range []int{73044, 73045} {
		if got := programByPID(t, rep, pid).Reason; got != ReasonRunner {
			t.Errorf("pid %d reason = %q, want %q", pid, got, ReasonRunner)
		}
	}
	// The shell that started the runner is above it, not part of its job.
	if got := programByPID(t, rep, 70025).Reason; got != ReasonUnknown {
		t.Errorf("pid 70025 reason = %q, want %q", got, ReasonUnknown)
	}
}

// Intent: the same plan: OpenRunner and its job processes are protected.
// OpenRunner is one program, named openrunner, with no worker process of its
// own, so the recorded job's listener takes that name and the job's shell
// becomes its child.
func TestOpenRunnerAndItsJobAreKept(t *testing.T) {
	in := ciJobInput(t)
	var procs []Proc
	for _, p := range in.Procs {
		switch p.PID {
		case 70036:
			p.Name = "openrunner"
		case 70540:
			continue
		case 73044:
			p.PPID = 70036
		}
		procs = append(procs, p)
	}
	in.Procs = procs
	rep := Classify(in)
	for _, pid := range []int{70036, 73044, 73045} {
		if got := programByPID(t, rep, pid).Reason; got != ReasonRunner {
			t.Errorf("pid %d reason = %q, want %q", pid, got, ReasonRunner)
		}
	}
}
