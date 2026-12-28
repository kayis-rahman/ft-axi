// Package cijob knows the CI runners on this Mac by their processes: whether a
// GitHub runner or OpenRunner job is running, and which names are a runner's.
// The nightly cleanup and the free-up list both depend on it, so a doubt is
// answered with "running".
package cijob

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The two runners a job can run under.
const (
	GitHub     = "github"
	OpenRunner = "openrunner"
)

// A GitHub runner starts Runner.Worker only for a job. OpenRunner has no worker
// of its own and runs the job inside its one "openrunner run" process, so that
// process counts even while it still waits for a job: looking for a child step
// instead would miss the moments between steps. Its file name may carry a
// version suffix.
var jobPatterns = []struct {
	runner string
	re     *regexp.Regexp
}{
	{GitHub, regexp.MustCompile(`Runner\.Worker`)},
	{OpenRunner, regexp.MustCompile(`(^|/)openrunner[^/ ]* run( |$)`)},
}

// IsRunnerName reports whether a process's short name is a CI runner's, busy or
// idle: GitHub's, OpenRunner or CircleCI.
func IsRunnerName(name string) bool {
	name = strings.ToLower(name)
	for _, n := range []string{"runner.", "actions-runner", "openrunner", "circleci"} {
		if strings.Contains(name, n) {
			return true
		}
	}
	return false
}

// Proc is one process with its whole command line.
type Proc struct {
	PID, PPID int
	Command   string
}

// Job is a process that is a running CI job.
type Job struct {
	PID    int
	Runner string
}

var psLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s(.*)$`)

// Parse reads rows of `ps -axww -o pid=,ppid=,command=`. A line with no numbers
// continues the command above it, which holds a newline. A reading with no
// process is an error, since it would otherwise read as no job.
func Parse(data []byte) ([]Proc, error) {
	var procs []Proc
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := psLine.FindStringSubmatch(line)
		if m == nil {
			if len(procs) == 0 {
				return nil, fmt.Errorf("the process table starts with %q, not a process", line)
			}
			procs[len(procs)-1].Command += " " + line
			continue
		}
		pid, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, err
		}
		ppid, err := strconv.Atoi(m[2])
		if err != nil {
			return nil, err
		}
		procs = append(procs, Proc{PID: pid, PPID: ppid, Command: strings.TrimSpace(m[3])})
	}
	if len(procs) == 0 {
		return nil, fmt.Errorf("the process table is empty")
	}
	return procs, nil
}

// Jobs lists the jobs running apart from the caller's own: self and every
// process above it are left out, so that a job asking whether another one runs
// does not find itself.
func Jobs(procs []Proc, self int) []Job {
	parent := make(map[int]int, len(procs))
	for _, p := range procs {
		parent[p.PID] = p.PPID
	}
	own := map[int]bool{}
	for pid := self; pid > 0 && !own[pid]; pid = parent[pid] {
		own[pid] = true
	}
	var jobs []Job
	for _, p := range procs {
		if own[p.PID] {
			continue
		}
		for _, pattern := range jobPatterns {
			if pattern.re.MatchString(p.Command) {
				jobs = append(jobs, Job{PID: p.PID, Runner: pattern.runner})
				break
			}
		}
	}
	return jobs
}

// Read takes the process table, with every command line whole.
func Read() ([]Proc, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,ppid=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return Parse(out)
}
