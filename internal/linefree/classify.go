package linefree

import (
	"regexp"
	"sort"
	"strings"
)

// Reasons a program is kept, in the order Classify applies them. A program
// with one of the first protected reasons is never a candidate to close; the
// last reason is what a program gets when nothing identifies its owner.
const (
	ReasonInfinitary = "Infinitary or a program it started"
	ReasonBrowser    = "Browser; closing it could end a signed-in profile or its last window"
	ReasonSimulator  = "Simulator; shared through fm-sim"
	ReasonRunner     = "CI runner or its job"
	ReasonLine       = "In the heavy-run line"
	ReasonPort       = "Listens on a port; helpers may be shared"
	ReasonFolder     = "Working in a task folder whose state this tool does not read"
	ReasonUnknown    = "Owner unknown"
)

// Input is one reading of everything the list needs. The readers set the
// error flags when a reading failed, so Classify can say what it lacks.
type Input struct {
	Procs     []Proc
	Cwds      map[int]string
	CwdErr    bool
	Listening map[int]bool
	ListenErr bool
	Holds     []Hold
	HoldsErr  string
	Records   []TaskRecord
	// MinBytes is the resident memory a program needs to be listed.
	MinBytes uint64
}

// Report is what fm-line-free list prints. It has no field that names a
// program as closable: the list signals nothing and offers no close.
type Report struct {
	Warnings  []string      `json:"warnings"`
	LineState string        `json:"lineState"`
	Line      []LineRun     `json:"line"`
	Leftovers []Leftover    `json:"leftovers"`
	KeptStops []KeptStops   `json:"keptStops"`
	Programs  []ProgramLine `json:"programs"`
}

// LineRun is one run in the heavy-run line and what its group holds now.
type LineRun struct {
	Task          string `json:"task"`
	State         string `json:"state"`
	PID           int    `json:"pid"`
	LeaderPresent bool   `json:"leaderPresent"`
	Processes     int    `json:"processes"`
	ResidentBytes uint64 `json:"residentBytes"`
}

// Leftover is a program a finished task's close kept, and whether it still
// runs with the birth the record saved.
type Leftover struct {
	Task          string `json:"task"`
	PID           int    `json:"pid"`
	Name          string `json:"name"`
	Started       string `json:"started"`
	Running       bool   `json:"running"`
	ResidentBytes uint64 `json:"residentBytes"`
}

// KeptStops counts the stops a finished task kept without running them.
type KeptStops struct {
	Task  string `json:"task"`
	Count int    `json:"count"`
}

// ProgramLine is one program at or above the listing size, with the reason
// it is kept.
type ProgramLine struct {
	PID           int    `json:"pid"`
	PPID          int    `json:"ppid"`
	PGID          int    `json:"pgid"`
	Name          string `json:"name"`
	Started       string `json:"started"`
	ResidentBytes uint64 `json:"residentBytes"`
	Reason        string `json:"reason"`
	Task          string `json:"task,omitempty"`
}

var taskFolder = regexp.MustCompile(`/infinitary/(?:work/)?(?:tasks|crewmates|worktrees)/([A-Za-z0-9_-]{1,64})(?:/|$)`)

// taskFromCwd names the task whose folder a working folder is inside.
func taskFromCwd(cwd string) (string, bool) {
	m := taskFolder.FindStringSubmatch(cwd)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// Classify turns one reading into the list. It is pure: the same reading
// always gives the same report.
func Classify(in Input) Report {
	rep := Report{Warnings: []string{}, Line: []LineRun{}, Leftovers: []Leftover{}, KeptStops: []KeptStops{}, Programs: []ProgramLine{}}

	byPID := make(map[int]Proc, len(in.Procs))
	for _, p := range in.Procs {
		byPID[p.PID] = p
	}
	if in.CwdErr {
		rep.Warnings = append(rep.Warnings, "working folders could not be read; programs show as owner unknown")
	}
	if in.ListenErr {
		rep.Warnings = append(rep.Warnings, "listening ports could not be read; port reasons are missing")
	}

	claimed := map[int]bool{}
	rep.LineState = "read"
	if in.HoldsErr != "" {
		rep.LineState = "unreadable"
		rep.Warnings = append(rep.Warnings, "heavy-run line record is unreadable; nothing is known to be in the line: "+in.HoldsErr)
	} else {
		rep.Line = lineRuns(in, byPID)
	}

	for _, rec := range in.Records {
		if len(rec.Stops) > 0 {
			rep.KeptStops = append(rep.KeptStops, KeptStops{Task: rec.Task, Count: len(rec.Stops)})
		}
		for _, prog := range rec.Programs {
			lo := Leftover{Task: rec.Task, PID: prog.PID, Name: prog.Name, Started: prog.Started}
			if p, ok := byPID[prog.PID]; ok && p.Started == prog.Started {
				lo.Running = true
				lo.ResidentBytes = p.ResidentBytes
				claimed[prog.PID] = true
			}
			rep.Leftovers = append(rep.Leftovers, lo)
		}
	}
	sort.SliceStable(rep.Leftovers, func(i, j int) bool {
		if rep.Leftovers[i].Task != rep.Leftovers[j].Task {
			return rep.Leftovers[i].Task < rep.Leftovers[j].Task
		}
		return rep.Leftovers[i].PID < rep.Leftovers[j].PID
	})

	for _, p := range in.Procs {
		if claimed[p.PID] || p.ResidentBytes < in.MinBytes {
			continue
		}
		reason, task := reasonFor(p, in, byPID)
		rep.Programs = append(rep.Programs, ProgramLine{
			PID:           p.PID,
			PPID:          p.PPID,
			PGID:          p.PGID,
			Name:          p.Name,
			Started:       p.Started,
			ResidentBytes: p.ResidentBytes,
			Reason:        reason,
			Task:          task,
		})
	}
	sort.SliceStable(rep.Programs, func(i, j int) bool {
		if rep.Programs[i].ResidentBytes != rep.Programs[j].ResidentBytes {
			return rep.Programs[i].ResidentBytes > rep.Programs[j].ResidentBytes
		}
		return rep.Programs[i].PID < rep.Programs[j].PID
	})
	return rep
}

// lineRuns sums each run's group: the program that holds the run and every
// process whose group it leads.
func lineRuns(in Input, byPID map[int]Proc) []LineRun {
	runs := make([]LineRun, 0, len(in.Holds))
	for _, h := range in.Holds {
		run := LineRun{Task: h.TaskID, State: h.State, PID: h.PID}
		if leader, ok := byPID[h.PID]; ok && leader.Started == h.Started {
			run.LeaderPresent = true
		}
		for _, p := range in.Procs {
			if p.PGID == h.PID {
				run.Processes++
				run.ResidentBytes += p.ResidentBytes
			}
		}
		runs = append(runs, run)
	}
	sort.SliceStable(runs, func(i, j int) bool {
		if runs[i].State != runs[j].State {
			return runs[i].State < runs[j].State
		}
		return runs[i].Task < runs[j].Task
	})
	return runs
}

// reasonFor gives the first reason that applies to a program. Protected
// kinds come first, so a program that matches several is shown as protected.
func reasonFor(p Proc, in Input, byPID map[int]Proc) (string, string) {
	if isInfinitary(p.Name) || hasAncestor(p, byPID, isInfinitary) {
		return ReasonInfinitary, ""
	}
	name := strings.ToLower(p.Name)
	switch {
	case containsAny(name, "brave", "chrome", "safari", "chromium"):
		return ReasonBrowser, ""
	case containsAny(name, "simulator", "coresim", "launchd_sim"):
		return ReasonSimulator, ""
	// A job runs programs of any name, so they are known by the runner above them.
	case isRunner(p.Name) || hasAncestor(p, byPID, isRunner):
		return ReasonRunner, ""
	}
	if in.HoldsErr == "" {
		for _, h := range in.Holds {
			if p.PID == h.PID || p.PGID == h.PID {
				return ReasonLine + ", " + h.State + " for task " + h.TaskID, h.TaskID
			}
		}
	}
	if in.Listening[p.PID] {
		return ReasonPort, ""
	}
	if cwd, ok := in.Cwds[p.PID]; ok {
		if task, ok := taskFromCwd(cwd); ok {
			return ReasonFolder + " (task " + task + ")", task
		}
	}
	return ReasonUnknown, ""
}

func isInfinitary(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), "infinitary")
}

// hasAncestor walks the parents up. The walk stops at a missing
// parent or after a bounded number of steps, so a cycle in a reading ends.
func hasAncestor(p Proc, byPID map[int]Proc, match func(string) bool) bool {
	cur := p
	for step := 0; step < 64; step++ {
		parent, ok := byPID[cur.PPID]
		if !ok || parent.PID == cur.PID {
			return false
		}
		if match(parent.Name) {
			return true
		}
		cur = parent
	}
	return false
}

// isRunner knows GitHub's runner, OpenRunner and CircleCI by name.
func isRunner(name string) bool {
	return containsAny(strings.ToLower(name), "runner.", "actions-runner", "openrunner", "circleci")
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}
