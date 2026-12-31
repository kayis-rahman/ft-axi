// Package reload loads again the launch agents that start ft-axi after its
// program is replaced: macOS can refuse to start an agent loaded before the
// replacement (Launch Constraint Violation), and a refused timer says nothing.
package reload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Job is a launch agent that starts ft-axi.
type Job struct {
	Label string `json:"label"`
	Plist string `json:"plist"`
}

// StateDir holds what installs and the update timer remember.
func StateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "ft-axi"), nil
}

// ErrLocked is an install already under way.
var ErrLocked = errors.New("another ft-axi install is running")

// Lock keeps two installs from replacing the program and its agents at once.
func Lock() (unlock func(), err error) {
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "install.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, ErrLocked
	}
	return func() { f.Close() }, nil
}

func domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

// state returns what launchctl prints for a loaded agent.
func state(ctx context.Context, label string) (listing string, loaded bool) {
	out, err := exec.CommandContext(ctx, "launchctl", "print", domain()+"/"+label).Output()
	return string(out), err == nil
}

// The agent's own state has one tab; nested endpoints have their own, deeper.
var runningLine = regexp.MustCompile(`(?m)^\tstate = running$`)

// Running reports whether the agent has a process now.
func Running(ctx context.Context, label string) bool {
	listing, loaded := state(ctx, label)
	return loaded && runningLine.MatchString(listing)
}

func plistValue(ctx context.Context, file, key string) string {
	out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", key, "raw", "-o", "-", file).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Words is the command line the agent in file starts.
func Words(ctx context.Context, file string) ([]string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "ProgramArguments", "json", "-o", "-", file).Output()
	if err != nil {
		return nil, fmt.Errorf("plutil %s: %w", file, err)
	}
	var words []string
	if err := json.Unmarshal(out, &words); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if len(words) == 0 {
		return nil, fmt.Errorf("%s names no program", file)
	}
	return words, nil
}

// What `launchctl print` shows for an agent that launchd could not start (78 is
// EX_CONFIG), that was killed, or whose command line was refused (2). Another
// exit status is the run's own answer.
var (
	refusedLine = regexp.MustCompile(`(?m)^\t(job state = spawn failed|last exit code = (2|78)\b.*|last terminating signal = .*)$`)
	exitedLine  = regexp.MustCompile(`(?m)^\tlast exit code = \d`)
)

// Started watches a newly loaded agent until it has a run under way or one
// that ended, and returns an error when launchd shows it could not start. An
// agent that has not run within limit passes: nothing shows it cannot.
func Started(ctx context.Context, label string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		listing, loaded := state(ctx, label)
		switch {
		case !loaded:
			return fmt.Errorf("%s is not loaded", label)
		case refusedLine.MatchString(listing):
			return fmt.Errorf("%s did not start: %s", label, strings.TrimSpace(refusedLine.FindString(listing)))
		case runningLine.MatchString(listing) || exitedLine.MatchString(listing) || !time.Now().Before(deadline):
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Loaded returns this user's loaded agents that start program, whether by its
// own path or by a link to it, such as an old tool name.
func Loaded(ctx context.Context, program string) ([]Job, error) {
	installed, err := os.Stat(program)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(home, "Library", "LaunchAgents", "*.plist"))
	if err != nil {
		return nil, err
	}
	var jobs []Job
	for _, file := range files {
		starts, err := os.Stat(plistValue(ctx, file, "ProgramArguments.0"))
		if err != nil || !os.SameFile(starts, installed) {
			continue
		}
		label := plistValue(ctx, file, "Label")
		if _, loaded := state(ctx, label); label != "" && loaded {
			jobs = append(jobs, Job{Label: label, Plist: file})
		}
	}
	return jobs, nil
}

func pendingFile() (string, error) {
	dir, err := StateDir()
	return filepath.Join(dir, "timers-to-reload.json"), err
}

// Pending is the agents still to be loaded again.
func Pending() ([]Job, error) {
	file, err := pendingFile()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var jobs []Job
	if err := json.Unmarshal(data, &jobs); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return jobs, nil
}

func save(jobs []Job) error {
	file, err := pendingFile()
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(file+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// Mark records agents to load again. It is written before the program is
// replaced, so that an install cut short still has them loaded again.
func Mark(jobs []Job) error {
	pending, err := Pending()
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if !slices.ContainsFunc(pending, func(p Job) bool { return p.Label == job.Label }) {
			pending = append(pending, job)
		}
	}
	return save(pending)
}

// Forget removes an agent from those to be loaded again.
func Forget(label string) error {
	pending, err := Pending()
	if err != nil {
		return err
	}
	return save(slices.DeleteFunc(pending, func(p Job) bool { return p.Label == label }))
}

// Self is the label of the agent this process runs as, or "".
func Self() string { return os.Getenv("XPC_SERVICE_NAME") }

// Again unloads the agent and loads it from its file.
func Again(ctx context.Context, job Job) error {
	_ = exec.CommandContext(ctx, "launchctl", "bootout", domain()+"/"+job.Label).Run()
	// bootout returns before launchd has let the label go, and a bootstrap
	// made in that moment is refused.
	for attempt := 1; ; attempt++ {
		out, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain(), job.Plist).CombinedOutput()
		if err == nil {
			return nil
		}
		if attempt == 5 {
			return fmt.Errorf("launchctl bootstrap %s: %w: %s", job.Label, err, strings.TrimSpace(string(out)))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
		}
	}
}

// All loads every pending agent again, except one with a run under way, which
// unloading would kill, and the caller's own. Both stay pending. An agent
// whose file is gone was uninstalled, and is dropped.
func All(ctx context.Context) (done, waiting []string, err error) {
	pending, err := Pending()
	if err != nil {
		return nil, nil, err
	}
	var failed []error
	for _, job := range pending {
		if _, statErr := os.Stat(job.Plist); errors.Is(statErr, fs.ErrNotExist) {
			err = Forget(job.Label)
		} else if job.Label == Self() || Running(ctx, job.Label) {
			waiting = append(waiting, job.Label)
			continue
		} else if againErr := Again(ctx, job); againErr != nil {
			failed = append(failed, againErr)
			continue
		} else {
			done = append(done, job.Label)
			err = Forget(job.Label)
		}
		if err != nil {
			return done, waiting, err
		}
	}
	return done, waiting, errors.Join(failed...)
}
