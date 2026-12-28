package linefree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// Runner runs one read-only system command and returns its standard output.
// The list passes it only commands that read; it never signals a program.
type Runner func(name string, args ...string) ([]byte, error)

// Command lines the list reads with. Absolute paths, so no environment is
// consulted to find them.
const (
	psPath   = "/bin/ps"
	lsofPath = "/usr/sbin/lsof"
)

var psArgs = []string{"-axo", "pid=,ppid=,pgid=,rss=,lstart=,ucomm="}

func ReadProcs(run Runner) ([]Proc, error) {
	out, err := run(psPath, psArgs...)
	if err != nil {
		return nil, err
	}
	return ParsePS(out)
}

// ReadOpenFiles lists, in lsof field form, every file the programs of one user
// work in, run from, map or hold open.
func ReadOpenFiles(run Runner, uid int) ([]byte, error) {
	return run(lsofPath, "-nP", "-u", strconv.Itoa(uid), "-Fpfn")
}

// RunOS runs a command with a time limit. lsof exits 1 when it finds nothing,
// which is an empty reading, not a failure.
func RunOS(name string, args ...string) ([]byte, error) {
	return runWithin(20*time.Second, name, args...)
}

// RunSlow is RunOS for a reading that gates deleting, where no one waits and a
// busy computer can hold lsof or hdiutil far past RunOS's limit.
func RunSlow(name string, args ...string) ([]byte, error) {
	return runWithin(2*time.Minute, name, args...)
}

func runWithin(limit time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if name == lsofPath && errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return out.Bytes(), nil
		}
		return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return out.Bytes(), nil
}

// Paths are where the app keeps its records on this computer. The home
// computer keeps them under infinitary/, a computer that runs work under
// infinitary/work/. Locate never guesses between two: two records make the
// line unreadable.
type Paths struct {
	HoldsFile string
	HoldsErr  string
	TaskRoots []string
}

// Locate finds the line record and the task folders that keep leftovers.
// home is the user's home folder; the caller supplies it.
func Locate(home string) Paths {
	base := filepath.Join(home, "Library", "Application Support", "infinitary")
	var p Paths

	var holds []string
	for _, c := range []string{
		filepath.Join(base, "load", "holds.json"),
		filepath.Join(base, "work", "load", "holds.json"),
	} {
		if isFile(c) {
			holds = append(holds, c)
		}
	}
	switch len(holds) {
	case 0:
		p.HoldsErr = "no line record found"
	case 1:
		p.HoldsFile = holds[0]
	default:
		p.HoldsErr = "more than one line record found"
	}

	for _, root := range []string{
		filepath.Join(base, "crewmates"),
		filepath.Join(base, "work", "tasks"),
	} {
		if isDir(filepath.Join(root, keptIndexDir)) {
			p.TaskRoots = append(p.TaskRoots, root)
		}
	}
	return p
}

const keptIndexDir = ".left-behind"

var taskIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ReadTaskRecords reads the leftovers.json of each task the markers name.
// A record that cannot be read is reported and skipped; it is never read as
// empty without a warning.
func ReadTaskRecords(roots []string) ([]TaskRecord, []string) {
	var recs []TaskRecord
	var warnings []string
	for _, root := range roots {
		entries, err := os.ReadDir(filepath.Join(root, keptIndexDir))
		if err != nil {
			warnings = append(warnings, "the leftover index could not be read: "+err.Error())
			continue
		}
		for _, e := range entries {
			task := e.Name()
			if !taskIDPattern.MatchString(task) {
				continue
			}
			data, err := os.ReadFile(filepath.Join(root, task, "leftovers.json"))
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("task %s leftovers could not be read", task))
				continue
			}
			rec, err := ParseLeftovers(task, data)
			if err != nil {
				warnings = append(warnings, err.Error())
				continue
			}
			recs = append(recs, rec)
		}
	}
	return recs, warnings
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Gather reads everything the list needs and classifies it. A failed reading
// is recorded in the input, so Classify reports it and keeps what it cannot
// tell apart.
func Gather(home string, run Runner, minBytes uint64) Report {
	paths := Locate(home)
	in := Input{MinBytes: minBytes}

	psOut, err := run(psPath, psArgs...)
	if err != nil {
		return Report{
			Warnings:  []string{"the process table could not be read; nothing is listed: " + err.Error()},
			LineState: "unknown",
			Line:      []LineRun{},
			Leftovers: []Leftover{},
			KeptStops: []KeptStops{},
			Programs:  []ProgramLine{},
		}
	}
	if in.Procs, err = ParsePS(psOut); err != nil {
		return Report{Warnings: []string{err.Error()}, LineState: "unknown", Line: []LineRun{}, Leftovers: []Leftover{}, KeptStops: []KeptStops{}, Programs: []ProgramLine{}}
	}

	if out, err := run(lsofPath, "-a", "-d", "cwd", "-Fpfn"); err != nil {
		in.CwdErr = true
	} else if in.Cwds, err = ParseLsofCwd(out); err != nil {
		in.CwdErr = true
	}

	if out, err := run(lsofPath, "-nP", "-iTCP", "-sTCP:LISTEN", "-Fp"); err != nil {
		in.ListenErr = true
	} else if in.Listening, err = ParseLsofPIDs(out); err != nil {
		in.ListenErr = true
	}

	if paths.HoldsErr != "" {
		in.HoldsErr = paths.HoldsErr
	} else if data, err := os.ReadFile(paths.HoldsFile); err != nil {
		in.HoldsErr = "the record could not be read"
	} else if in.Holds, err = ParseHolds(data); err != nil {
		in.HoldsErr = err.Error()
	}

	recs, warnings := ReadTaskRecords(paths.TaskRoots)
	in.Records = recs
	rep := Classify(in)
	rep.Warnings = append(rep.Warnings, warnings...)
	return rep
}
