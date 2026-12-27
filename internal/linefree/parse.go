// Package linefree lists what holds memory on this Mac and why each program
// is kept. It reads the process table, the open working folders, the
// listening ports, the heavy-run line record and the records finished tasks
// left, and it signals nothing.
package linefree

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Proc is one row of the process table: its number, parent, group, resident
// memory, birth as ps lists it, and its short name (ps truncates it).
type Proc struct {
	PID           int
	PPID          int
	PGID          int
	ResidentBytes uint64
	Started       string
	Name          string
}

// Hold is one run in the heavy-run line, as the app saves it in holds.json.
type Hold struct {
	ID      string
	TaskID  string
	PID     int
	Started string
	State   string
}

// Program is a program a finished task's close could not end.
type Program struct {
	PID     int
	Name    string
	Started string
}

// TaskRecord is what a finished task's close kept in its leftovers.json.
type TaskRecord struct {
	Task     string
	Programs []Program
	Stops    []string
}

// ParsePS reads rows of `ps -axo pid=,ppid=,pgid=,rss=,lstart=,ucomm=`: four
// numbers, five words of birth, then the short name, which may hold spaces.
func ParsePS(data []byte) ([]Proc, error) {
	var procs []Proc
	for n, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		rest := line
		var nums [4]int
		for i := range nums {
			var tok string
			tok, rest = nextToken(rest)
			v, err := strconv.Atoi(tok)
			if err != nil {
				return nil, fmt.Errorf("ps line %d: %q is not a number", n+1, tok)
			}
			nums[i] = v
		}
		var birth []string
		for i := 0; i < 5; i++ {
			var tok string
			tok, rest = nextToken(rest)
			if tok == "" {
				return nil, fmt.Errorf("ps line %d: birth is cut short", n+1)
			}
			birth = append(birth, tok)
		}
		name := strings.TrimSpace(rest)
		if name == "" {
			return nil, fmt.Errorf("ps line %d: no name", n+1)
		}
		procs = append(procs, Proc{
			PID:           nums[0],
			PPID:          nums[1],
			PGID:          nums[2],
			ResidentBytes: uint64(nums[3]) * 1024,
			Started:       strings.Join(birth, " "),
			Name:          name,
		})
	}
	return procs, nil
}

func nextToken(s string) (string, string) {
	s = strings.TrimLeft(s, " \t")
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i:]
}

// ParseLsofCwd reads `lsof -a -d cwd -Fpfn` and returns each process's
// working folder by number.
func ParseLsofCwd(data []byte) (map[int]string, error) {
	cwds := map[int]string{}
	pid := 0
	fd := ""
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		val := line[1:]
		switch line[0] {
		case 'p':
			v, err := strconv.Atoi(val)
			if err != nil {
				return nil, fmt.Errorf("lsof process line %q is not a number", line)
			}
			pid, fd = v, ""
		case 'f':
			fd = val
		case 'n':
			if fd == "cwd" && pid > 0 {
				cwds[pid] = val
			}
		}
	}
	return cwds, nil
}

// ParseLsofPIDs reads `lsof -nP -iTCP -sTCP:LISTEN -Fp` and returns the
// numbers of the processes that listen on a port.
func ParseLsofPIDs(data []byte) (map[int]bool, error) {
	pids := map[int]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "p") {
			continue
		}
		v, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, fmt.Errorf("lsof process line %q is not a number", line)
		}
		pids[v] = true
	}
	return pids, nil
}

type holdRow struct {
	ID      string `json:"id"`
	TaskID  string `json:"taskId"`
	PID     int    `json:"pid"`
	Started string `json:"started"`
	State   string `json:"state"`
}

// ParseHolds reads the heavy-run line record. Any row without a number, a
// task, a known state, or with a state other than waiting or running makes
// the whole record unreadable: nothing in it is trusted.
func ParseHolds(data []byte) ([]Hold, error) {
	var rows []holdRow
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("line record is not a list of runs: %w", err)
	}
	holds := make([]Hold, 0, len(rows))
	for i, r := range rows {
		switch {
		case r.PID <= 0:
			return nil, fmt.Errorf("line record run %d has no program number", i)
		case r.TaskID == "":
			return nil, fmt.Errorf("line record run %d has no task", i)
		case r.State != "waiting" && r.State != "running":
			return nil, fmt.Errorf("line record run %d has state %q", i, r.State)
		}
		holds = append(holds, Hold{
			ID:      r.ID,
			TaskID:  r.TaskID,
			PID:     r.PID,
			Started: normalizeBirth(r.Started),
			State:   r.State,
		})
	}
	return holds, nil
}

type leftoverRow struct {
	Stops []struct {
		Label string `json:"label"`
	} `json:"stops"`
	Programs []struct {
		PID     int    `json:"pid"`
		Name    string `json:"name"`
		Started string `json:"started"`
	} `json:"programs"`
}

// ParseLeftovers reads one finished task's leftovers.json. Stop commands are
// dropped on purpose: the list shows only that a stop was kept, never its
// command.
func ParseLeftovers(task string, data []byte) (TaskRecord, error) {
	var row leftoverRow
	if err := json.Unmarshal(data, &row); err != nil {
		return TaskRecord{}, fmt.Errorf("task %s leftovers are not readable: %w", task, err)
	}
	rec := TaskRecord{Task: task}
	for _, s := range row.Stops {
		rec.Stops = append(rec.Stops, s.Label)
	}
	for i, p := range row.Programs {
		if p.PID <= 0 || p.Started == "" {
			return TaskRecord{}, fmt.Errorf("task %s leftover program %d has no number or birth", task, i)
		}
		rec.Programs = append(rec.Programs, Program{
			PID:     p.PID,
			Name:    p.Name,
			Started: normalizeBirth(p.Started),
		})
	}
	return rec, nil
}

// normalizeBirth makes ps's padded day ("Dec  3") and the record's single
// space ("Dec 3") compare equal.
func normalizeBirth(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
