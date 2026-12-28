// Intent (the captain's chosen option in the OpenRunner switch plan): one command
// says whether a CI job is running under either runner, and it is at least as
// strict as the guard the nightly cleanup had, which matched command lines
// against Runner.Worker or "openrunner run" and left out its own ancestors.
package cijob

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// reading is one GitHub job recorded on the Mac mini's runner pool, with the
// paths renamed and the registration tokens cut: the pool 23110, its run.sh
// 9474 and run-helper.sh 9483, Runner.Listener 9491, Runner.Worker 10605 and a
// step's shell 12794.
func reading(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/github-job-ps.txt")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// openRunner is the recorded reading with the job moved to OpenRunner: one
// process, started as the pool's source starts it (<job folder>/openrunner run
// --jitconfig), with the step's shell below it.
func openRunner(t *testing.T, program string) []byte {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(string(reading(t)), "\n") {
		switch f := strings.Fields(line); {
		case len(f) == 0 || f[0] == "9474" || f[0] == "9483" || f[0] == "10605":
			continue
		case f[0] == "9491":
			line = " 9491 23110 /Users/example/ci-pool/jobs/job-1798479120-23110-139/" + program + " run --jitconfig JIT"
		case f[0] == "12794":
			line = strings.Replace(line, "10605", " 9491", 1)
		}
		lines = append(lines, line)
	}
	return []byte(strings.Join(lines, "\n"))
}

func jobs(t *testing.T, data []byte, self int) []Job {
	t.Helper()
	procs, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return Jobs(procs, self)
}

func TestARunningJobOfEitherRunnerIsFound(t *testing.T) {
	for name, c := range map[string]struct {
		data []byte
		want []Job
	}{
		"github":               {reading(t), []Job{{10605, GitHub}}},
		"openrunner":           {openRunner(t, "openrunner"), []Job{{9491, OpenRunner}}},
		"openrunner versioned": {openRunner(t, "openrunner-993f52a"), []Job{{9491, OpenRunner}}},
	} {
		if got := jobs(t, c.data, 1); !slices.Equal(got, c.want) {
			t.Errorf("%s: jobs = %v, want %v", name, got, c.want)
		}
	}
}

// The runner of a job that is not running yet, and programs that only carry a
// runner's name, are not jobs.
func TestAnIdleRunnerIsNoJob(t *testing.T) {
	idle := strings.Join(strings.Split(string(reading(t)), "\n")[:5], "\n")
	for name, data := range map[string]string{
		"listener waiting":    idle,
		"openrunner register": "1 0 /sbin/launchd\n50 1 /usr/local/bin/openrunner register",
		"similar name":        "1 0 /sbin/launchd\n50 1 /usr/local/bin/openrunner-tools/list run",
	} {
		if got := jobs(t, []byte(data), 1); len(got) != 0 {
			t.Errorf("%s: jobs = %v, want none", name, got)
		}
	}
}

// The cleanup runs inside a job: that job must not count, and another beside it
// must.
func TestTheCallersOwnJobDoesNotCount(t *testing.T) {
	if got := jobs(t, reading(t), 12794); len(got) != 0 {
		t.Errorf("asked from inside the only job: jobs = %v, want none", got)
	}
	if got := jobs(t, openRunner(t, "openrunner"), 12794); len(got) != 0 {
		t.Errorf("asked from inside the only OpenRunner job: jobs = %v, want none", got)
	}
	second := string(reading(t)) + "27043     1 /Users/example/ci-pool/jobs/job-1798478367-23110-129/runner/bin/Runner.Worker spawnclient 151 154\n"
	if got := jobs(t, []byte(second), 12794); !slices.Equal(got, []Job{{27043, GitHub}}) {
		t.Errorf("beside the hosting job: jobs = %v, want the other one", got)
	}
}

// A reading that shows nothing must never pass for "no job".
func TestAReadingWithNoProcessIsAnError(t *testing.T) {
	for _, data := range []string{"", "\n  \n", "ps: illegal option -- w\n"} {
		if procs, err := Parse([]byte(data)); err == nil {
			t.Errorf("Parse(%q) = %v, want an error", data, procs)
		}
	}
}

func TestACommandWithANewlineStaysOneProcess(t *testing.T) {
	data := []byte("1 0 /sbin/launchd\n50 1 /bin/sh -c cd /x\n/x/openrunner run\n")
	if got := jobs(t, data, 1); !slices.Equal(got, []Job{{50, OpenRunner}}) {
		t.Errorf("jobs = %v, want the process that holds the line", got)
	}
}
