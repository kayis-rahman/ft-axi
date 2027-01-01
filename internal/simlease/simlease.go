// Package simlease keeps at most one iOS simulator booted on the Mac, and lets
// runs share it without one run's shutdown stopping another run's tests. Two
// booted simulators cost more memory than the Mac has to spare.
package simlease

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// HeldEnv carries the leased udid to the command, so a nested fm-sim does not
// wait for its own lease.
const HeldEnv = "FM_SIM_HELD"

type Device struct {
	UDID  string `json:"udid"`
	Name  string `json:"name"`
	State string `json:"state"`
	IOS   bool   `json:"-"` // iPhone or iPad, from its runtime
}

func (d Device) booted() bool { return d.State != "Shutdown" }

// ParseDevices reads `simctl list devices -j`.
func ParseDevices(b []byte) ([]Device, error) {
	var list struct {
		Devices map[string][]Device `json:"devices"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("simctl device list: %w", err)
	}
	var all []Device
	for runtime, devices := range list.Devices {
		for _, d := range devices {
			d.IOS = strings.Contains(runtime, ".SimRuntime.iOS-")
			all = append(all, d)
		}
	}
	return all, nil
}

func find(all []Device, id string) (Device, error) {
	var found []Device
	for _, d := range all {
		if strings.EqualFold(d.UDID, id) {
			return d, nil
		}
		if d.Name == id {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return Device{}, fmt.Errorf("no simulator named or numbered %q", id)
	}
	return Device{}, fmt.Errorf("%d simulators are named %q; give the udid", len(found), id)
}

// Only a running xcodebuild counts: one still waiting behind a wrapper has not
// started testing, and boots the device itself when it does. Nor does a shell
// whose script merely mentions one, so the path before the name may hold a space
// (an app name) but not one followed by an option or another path.
var xcodebuild = regexp.MustCompile(`^(/(\S| [^-/ ])*/)?xcodebuild `)

// Using returns the first process command line that is an xcodebuild aimed at d,
// or "". It catches runs that never took a lease.
func Using(commands []string, d Device) string {
	byID := regexp.MustCompile(`(?i)\bid=` + regexp.QuoteMeta(d.UDID) + `\b`)
	// ps drops the quoting, so the name ends at a comma, the next option,
	// build setting or action; "iPhone 18 Pro" must not match "iPhone 18 Pro Max".
	byName := regexp.MustCompile(`\bname=` + regexp.QuoteMeta(d.Name) +
		`(,|$| -| [A-Z0-9_]+=| (build|build-for-testing|test|test-without-building|clean)\b)`)
	for _, c := range commands {
		if xcodebuild.MatchString(c) && (byID.MatchString(c) || byName.MatchString(c)) {
			return c
		}
	}
	return ""
}

// System is what a lease reads from and does to the Mac.
type System interface {
	Devices(context.Context) ([]Device, error)
	// AllDevices includes those whose runtime is no longer available.
	AllDevices(context.Context) ([]Device, error)
	Runtimes(context.Context) ([]Runtime, error)
	Create(ctx context.Context, name, typeID, runtimeID string) (udid string, err error)
	Delete(ctx context.Context, udid string) error
	Shutdown(ctx context.Context, udid string) error
	Commands(context.Context) ([]string, error)
}

type Mac struct{}

func (Mac) Devices(ctx context.Context) ([]Device, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "devices", "available", "-j").Output()
	if err != nil {
		return nil, fmt.Errorf("simctl list: %w", err)
	}
	return ParseDevices(out)
}

func (Mac) AllDevices(ctx context.Context) ([]Device, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "devices", "-j").Output()
	if err != nil {
		return nil, fmt.Errorf("simctl list: %w", err)
	}
	return ParseDevices(out)
}

func (Mac) Runtimes(ctx context.Context) ([]Runtime, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "runtimes", "-j").Output()
	if err != nil {
		return nil, fmt.Errorf("simctl list runtimes: %w", err)
	}
	return ParseRuntimes(out)
}

func (Mac) Create(ctx context.Context, name, typeID, runtimeID string) (string, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "create", name, typeID, runtimeID).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			// Not wrapped: simctl's status is not the command's.
			return "", fmt.Errorf("simctl create: %v: %s", err, exit.Stderr)
		}
		return "", fmt.Errorf("simctl create: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (Mac) Delete(ctx context.Context, udid string) error {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "delete", udid).CombinedOutput()
	if err != nil {
		return fmt.Errorf("simctl delete: %v: %s", err, out)
	}
	return nil
}

func (Mac) Shutdown(ctx context.Context, udid string) error {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "shutdown", udid).CombinedOutput()
	if err != nil {
		return fmt.Errorf("simctl shutdown: %w: %s", err, out)
	}
	return nil
}

func (Mac) Commands(ctx context.Context) ([]string, error) {
	out, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return strings.Split(string(out), "\n"), nil
}

type Lease struct {
	Sys    System
	Dir    string // lock files; every run on the Mac must use the same one
	Held   string // udid an outer fm-sim already leases for this process
	Urgent bool   // goes ahead of every run in line that is not urgent
	// Admitted says the heavy-run line has already started this run.
	Admitted bool
	Self     string        // this program, which stands in for the line program; "" for no stand-in
	Log      io.Writer     // what was waited for, shut down or left booted
	Poll     time.Duration // how often to look again at the line and the device
}

// ticket is one run waiting for the lease. A file in the queue directory holds
// it while the run waits; the run keeps the file locked, so a run that died
// leaves a file nobody locks, and the queue drops it.
type ticket struct {
	Urgent  bool   `json:"urgent"`
	Since   int64  `json:"since"` // unix nanoseconds the run started waiting
	Device  string `json:"device"`
	Command string `json:"command"`
}

type queued struct {
	ticket
	path string
}

// queueDir and pendingDir sit beside the lock file. A ticket is written under
// pendingDir and renamed into queueDir only once complete, so the queue never
// reads a half-written ticket.
func (l Lease) queueDir() string   { return filepath.Join(l.Dir, "queue") }
func (l Lease) pendingDir() string { return filepath.Join(l.Dir, "pending") }

// join puts this run at the back of the line and returns its ticket file, which
// stays locked for as long as the run waits, and the ticket's path.
func (l Lease) join(d Device, argv []string) (*os.File, string, error) {
	for _, dir := range []string{l.pendingDir(), l.queueDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, "", err
		}
	}
	t := ticket{Urgent: l.Urgent, Since: time.Now().UnixNano(), Device: d.Name,
		// An fm-sim built before tickets were read whole reads only 4096 bytes,
		// and runs from such a build can share the line. 500 characters fit even
		// when JSON escapes each as 6 bytes.
		Command: fmt.Sprintf("%.500s", strings.Join(argv, " "))}
	name := fmt.Sprintf("%020d-%d.json", t.Since, os.Getpid())
	pending := filepath.Join(l.pendingDir(), name)
	f, err := os.OpenFile(pending, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		f.Close()
		return nil, "", err
	}
	b, err := json.Marshal(t)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		path := filepath.Join(l.queueDir(), name)
		err = os.Rename(pending, path)
		if err == nil {
			return f, path, nil
		}
	}
	f.Close()
	os.Remove(pending)
	return nil, "", err
}

// queue lists the runs still waiting, in the order they get the lease: urgent
// runs first, then the run that has waited longest. A ticket whose run has died
// is removed. A ticket that cannot be read is left out of the line and returned
// in unread by its path, so that it fails no run but its own.
func (l Lease) queue() (line []queued, unread map[string]error, err error) {
	entries, err := os.ReadDir(l.queueDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	unread = map[string]error{}
	for _, e := range entries {
		path := filepath.Join(l.queueDir(), e.Name())
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			unread[path] = err
			continue
		}
		t, live, err := readTicket(f, path)
		f.Close()
		if err != nil {
			unread[path] = err
			continue
		}
		if live {
			line = append(line, queued{ticket: t, path: path})
		}
	}
	slices.SortFunc(line, func(a, b queued) int {
		if a.Urgent != b.Urgent {
			if a.Urgent {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Since, b.Since), strings.Compare(a.path, b.path))
	})
	return line, unread, nil
}

// readTicket reads a ticket, and removes it and reports it not live when no
// run holds its lock any more.
func readTicket(f *os.File, path string) (ticket, bool, error) {
	free, err := tryLock(f)
	if err != nil {
		return ticket{}, false, err
	}
	if free {
		return ticket{}, false, removeIfExists(path)
	}
	var t ticket
	b, err := io.ReadAll(f)
	if err != nil {
		return ticket{}, false, err
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return ticket{}, false, fmt.Errorf("ticket %s: %w", path, err)
	}
	return t, true, nil
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// await returns once this run is first in line and holds the lock. Only the
// first in line tries the lock, so a run that arrives later never takes it ahead.
func (l Lease) await(ctx context.Context, f *os.File, me string, d Device) error {
	said := false
	saidUnread := map[string]bool{}
	for {
		line, unread, err := l.queue()
		if err != nil {
			return err
		}
		if err := unread[me]; err != nil {
			return err
		}
		for path, err := range unread {
			if !saidUnread[path] {
				saidUnread[path] = true
				fmt.Fprintf(l.Log, "fm-sim: skipped a place in line that cannot be read: %v\n", err)
			}
		}
		at := slices.IndexFunc(line, func(q queued) bool { return q.path == me })
		if at < 0 {
			return fmt.Errorf("lost the place in line for %s", d.Name)
		}
		if at == 0 {
			got, err := tryLock(f)
			if err != nil {
				return err
			}
			if got {
				// The lease is ours; this ticket must not hold the line for the rest.
				return removeIfExists(me)
			}
		}
		if !said {
			said = true
			fmt.Fprintf(l.Log, "fm-sim: waiting to use %s, %d run(s) ahead in line\n", d.Name, at)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(l.Poll):
		}
	}
}

func (l Lease) device(ctx context.Context, id string) (Device, error) {
	all, err := l.Sys.Devices(ctx)
	if err != nil {
		return Device{}, err
	}
	return find(all, id)
}

// open returns the lock file, one for the whole Mac whatever the device. It is
// never removed: unlinking it would let two runs each lock a different file of
// the same name.
func (l Lease) open() (*os.File, error) {
	if err := os.MkdirAll(l.Dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(l.Dir, "simulator.lock"), os.O_RDWR|os.O_CREATE, 0o600)
}

// tryLock takes the lock without waiting and reports whether it got it.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

func holder(f *os.File) string {
	b, _ := io.ReadAll(io.NewSectionReader(f, 0, 4096))
	if len(b) == 0 {
		return "another run"
	}
	return string(b)
}

func (l Lease) shutdownIfIdle(ctx context.Context, d Device) error {
	commands, err := l.Sys.Commands(ctx)
	if err != nil {
		return err
	}
	if c := Using(commands, d); c != "" {
		fmt.Fprintf(l.Log, "fm-sim: left %s booted, another xcodebuild is using it: %.200s\n", d.Name, c)
		return nil
	}
	now, err := l.device(ctx, d.UDID)
	if err != nil || !now.booted() {
		return err
	}
	if err := l.Sys.Shutdown(ctx, d.UDID); err != nil {
		return err
	}
	fmt.Fprintf(l.Log, "fm-sim: shut down %s\n", d.Name)
	return nil
}

// clear shuts down every booted iOS simulator but keep, so that keep is the only
// one once it boots. The caller holds the lease, so no other run holds any of
// them; one an xcodebuild is testing on without a lease is waited for.
func (l Lease) clear(ctx context.Context, keep Device) error {
	said := map[string]bool{}
	for {
		all, err := l.Sys.Devices(ctx)
		if err != nil {
			return err
		}
		commands, err := l.Sys.Commands(ctx)
		if err != nil {
			return err
		}
		busy := false
		for _, d := range all {
			if !d.IOS || d.UDID == keep.UDID || !d.booted() {
				continue
			}
			if c := Using(commands, d); c != "" || d.State == "Shutting Down" {
				busy = true
				if !said[d.UDID] {
					said[d.UDID] = true
					fmt.Fprintf(l.Log, "fm-sim: waiting for %s to be free before using %s: %.200s\n", d.Name, keep.Name, cmp.Or(c, d.State))
				}
				continue
			}
			if err := l.Sys.Shutdown(ctx, d.UDID); err != nil {
				return err
			}
			fmt.Fprintf(l.Log, "fm-sim: shut down %s, no run holds it\n", d.Name)
		}
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(l.Poll):
		}
	}
}

// acquire waits in line for the lease and records who holds it. release gives
// it up.
func (l Lease) acquire(ctx context.Context, d Device, argv []string) (release func(), err error) {
	f, err := l.open()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	ticket, path, err := l.join(d, argv)
	if err != nil {
		return nil, err
	}
	defer ticket.Close()
	defer removeIfExists(path)
	if err := l.await(ctx, f, path, d); err != nil {
		return nil, err
	}
	dir, _ := os.Getwd()
	if err := f.Truncate(0); err != nil {
		return nil, err
	}
	if _, err := f.WriteAt(fmt.Appendf(nil, "pid %d on %s in %s: %.2000s", os.Getpid(), d.Name, dir, strings.Join(argv, " ")), 0); err != nil {
		return nil, err
	}
	return func() { f.Close() }, nil
}

// plain is argv on this process's own input and output.
func (l Lease) plain(ctx context.Context, argv []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}

// command is argv as the lease's holder runs it.
func (l Lease) command(ctx context.Context, udid string, argv []string) (*exec.Cmd, error) {
	cmd := l.plain(ctx, argv)
	cmd.Env = append(os.Environ(), HeldEnv+"="+udid)
	if !l.Admitted && l.Self != "" {
		dir, err := l.standIn()
		if err != nil {
			return nil, err
		}
		// The later PATH wins over the one in os.Environ.
		cmd.Env = append(cmd.Env, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return cmd, nil
}

// forward runs cmd to its end, passing on the signals this process gets.
func forward(cmd *exec.Cmd, signals <-chan os.Signal) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case s := <-signals:
			_ = cmd.Process.Signal(s) // fails only when the command has already exited
		case err := <-done:
			return err
		}
	}
}

// Run holds the Mac's one simulator lease while argv runs on the device, waiting
// for any other holder first, and shuts down other booted iOS simulators before
// starting. Afterwards it shuts the device down only if it was not booted when
// the lease began, so it never takes away a boot that someone else made. The
// error is argv's own when argv fails.
func (l Lease) Run(ctx context.Context, id string, argv []string) error {
	if !l.Admitted && filepath.Base(argv[0]) == LineProgram && waitsInLine(argv[1:]) {
		return refused()
	}
	d, err := l.device(ctx, id)
	if err != nil {
		return err
	}
	if l.Held == d.UDID {
		cmd := l.plain(ctx, argv)
		cmd.Env = append(os.Environ(), HeldEnv+"="+d.UDID)
		return cmd.Run()
	}
	// Waiting here would wait for this process's own lease for ever.
	if l.Held != "" {
		return fmt.Errorf("already inside a run on %s; finish it before using %s, one simulator at a time", l.Held, d.Name)
	}
	release, err := l.acquire(ctx, d, argv)
	if err != nil {
		return err
	}
	defer release()
	// A leftover that cannot be deleted now keeps its record, and fails no run.
	if _, err := l.Sweep(ctx); err != nil {
		fmt.Fprintf(l.Log, "fm-sim: a leftover temporary simulator stays: %v\n", err)
	}
	// Before the signals are caught, so that an interrupted wait just ends.
	if d.IOS {
		if err := l.clear(ctx, d); err != nil {
			return err
		}
	}
	// Read again: the previous holder may have shut the device down.
	before, err := l.device(ctx, d.UDID)
	if err != nil {
		return err
	}

	cmd, err := l.command(ctx, d.UDID, argv)
	if err != nil {
		return err
	}
	// Catch the signals that would end this process before it shuts down.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	runErr := forward(cmd, signals)
	if before.booted() {
		fmt.Fprintf(l.Log, "fm-sim: left %s booted, it was booted before this run\n", d.Name)
		return runErr
	}
	if err := l.shutdownIfIdle(ctx, d); err != nil {
		return errors.Join(runErr, err)
	}
	return runErr
}

// Shutdown shuts the device down unless another run holds the lease or an
// xcodebuild is using the device. Leaving it booted is not an error.
func (l Lease) Shutdown(ctx context.Context, id string) error {
	d, err := l.device(ctx, id)
	if err != nil {
		return err
	}
	if l.Held == "" {
		f, err := l.open()
		if err != nil {
			return err
		}
		defer f.Close()
		got, err := tryLock(f)
		if err != nil {
			return err
		}
		if !got {
			fmt.Fprintf(l.Log, "fm-sim: left %s booted, held by %.300s\n", d.Name, holder(f))
			return nil
		}
	}
	return l.shutdownIfIdle(ctx, d)
}
