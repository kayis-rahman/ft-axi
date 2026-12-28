package simlease

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const (
	// UDIDEnv and UDIDWord give a temp run's command the simulator it was made.
	UDIDEnv  = "FM_SIM_UDID"
	UDIDWord = "{udid}"
	// tempPrefix starts every temporary simulator's name; random digits follow.
	tempPrefix = "ft-temp-ipad-"
)

// DeviceType is a kind of simulator a runtime can make.
type DeviceType struct {
	ID     string `json:"identifier"`
	Name   string `json:"name"`
	Family string `json:"productFamily"`
}

// Runtime is one installed simulator runtime.
type Runtime struct {
	ID        string       `json:"identifier"`
	Version   string       `json:"version"`
	Platform  string       `json:"platform"`
	Available bool         `json:"isAvailable"`
	Types     []DeviceType `json:"supportedDeviceTypes"` // newest model first
}

// ParseRuntimes reads `simctl list runtimes -j`.
func ParseRuntimes(b []byte) ([]Runtime, error) {
	var list struct {
		Runtimes []Runtime `json:"runtimes"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("simctl runtime list: %w", err)
	}
	return list.Runtimes, nil
}

// pickIPad returns the newest installed iOS runtime that can make the iPad
// named or identified by want, or any iPad when want is empty. It only reads
// what is installed, so a temporary iPad never needs a download.
func pickIPad(runtimes []Runtime, want string) (Runtime, DeviceType, error) {
	ios := slices.DeleteFunc(slices.Clone(runtimes), func(r Runtime) bool { return !r.Available || r.Platform != "iOS" })
	slices.SortStableFunc(ios, func(a, b Runtime) int { return compareVersions(b.Version, a.Version) })
	for _, r := range ios {
		for _, t := range r.Types {
			if t.Family == "iPad" && (want == "" || t.Name == want || t.ID == want) {
				return r, t, nil
			}
		}
	}
	if want != "" {
		return Runtime{}, DeviceType{}, fmt.Errorf("no installed iOS runtime can make an iPad of type %q; `xcrun simctl list runtimes` shows what is installed", want)
	}
	return Runtime{}, DeviceType{}, errors.New("no installed iOS runtime can make an iPad; this tool never downloads one")
}

func compareVersions(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(x), len(y)) {
		var n, m int
		if i < len(x) {
			n, _ = strconv.Atoi(x[i])
		}
		if i < len(y) {
			m, _ = strconv.Atoi(y[i])
		}
		if c := cmp.Compare(n, m); c != 0 {
			return c
		}
	}
	return 0
}

// A record says this tool made, or is about to make, the simulator of its
// file's name. Only a recorded simulator is ever deleted. The run that made it
// keeps the file locked, so an unlocked record is a run that died before it
// could delete.
func (l Lease) tempDir() string { return filepath.Join(l.Dir, "temp") }

func (l Lease) record() (*os.File, string, error) {
	for _, dir := range []string{l.pendingDir(), l.tempDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, "", err
		}
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, "", err
	}
	name := tempPrefix + hex.EncodeToString(b[:])
	pending := filepath.Join(l.pendingDir(), name)
	f, err := os.OpenFile(pending, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", err
	}
	// Locked before it appears among the records, so no sweep takes it for dead.
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	if err == nil {
		err = os.Rename(pending, filepath.Join(l.tempDir(), name))
	}
	if err != nil {
		f.Close()
		os.Remove(pending)
		return nil, "", err
	}
	return f, name, nil
}

// remove deletes the temporary simulator of this name and then its record. The
// record stays when the delete fails, for a later sweep.
func (l Lease) remove(ctx context.Context, name string) error {
	all, err := l.Sys.AllDevices(ctx)
	if err != nil {
		return err
	}
	for _, d := range all {
		if d.Name != name {
			continue
		}
		if d.booted() {
			// delete shuts down too; a failure here shows there.
			if err := l.Sys.Shutdown(ctx, d.UDID); err != nil {
				fmt.Fprintf(l.Log, "fm-sim: %v\n", err)
			}
		}
		if err := l.Sys.Delete(ctx, d.UDID); err != nil {
			return err
		}
		fmt.Fprintf(l.Log, "fm-sim: deleted the temporary simulator %s\n", name)
	}
	return removeIfExists(filepath.Join(l.tempDir(), name))
}

// Sweep deletes the temporary simulators whose run died before deleting them,
// and returns their names. One whose run still lives, or that an xcodebuild is
// still testing on, is left.
func (l Lease) Sweep(ctx context.Context) ([]string, error) {
	entries, err := os.ReadDir(l.tempDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var swept []string
	var failed []error
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, tempPrefix) {
			continue
		}
		done, err := l.sweepOne(ctx, name)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", name, err))
		}
		if done {
			swept = append(swept, name)
		}
	}
	return swept, errors.Join(failed...)
}

func (l Lease) sweepOne(ctx context.Context, name string) (bool, error) {
	f, err := os.Open(filepath.Join(l.tempDir(), name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	free, err := tryLock(f)
	if err != nil || !free {
		return false, err
	}
	all, err := l.Sys.AllDevices(ctx)
	if err != nil {
		return false, err
	}
	commands, err := l.Sys.Commands(ctx)
	if err != nil {
		return false, err
	}
	for _, d := range all {
		if d.Name == name && Using(commands, d) != "" {
			return false, nil
		}
	}
	if err := l.remove(ctx, name); err != nil {
		return false, err
	}
	return true, nil
}

// Stopped is a temp run ended by a signal before its command started.
type Stopped struct{ Signal os.Signal }

func (s Stopped) Error() string {
	return fmt.Sprintf("stopped by %v before the command started", s.Signal)
}

// Temp takes the lease, makes an iPad of the wanted type on an installed
// runtime, runs argv with its udid and deletes it, whether argv succeeds, fails
// or the run is told to stop. made is told once a run has something to delete.
// The error is argv's own when argv fails.
func (l Lease) Temp(ctx context.Context, want string, argv []string, made func() error) (err error) {
	if !l.Admitted && filepath.Base(argv[0]) == LineProgram && waitsInLine(argv[1:]) {
		return refused()
	}
	if l.Held != "" {
		return fmt.Errorf("already inside a run on %s; finish it before making a temporary simulator, one simulator at a time", l.Held)
	}
	runtimes, err := l.Sys.Runtimes(ctx)
	if err != nil {
		return err
	}
	runtime, kind, err := pickIPad(runtimes, want)
	if err != nil {
		return err
	}
	pad := Device{Name: "a temporary " + kind.Name, IOS: true}
	release, err := l.acquire(ctx, pad, argv)
	if err != nil {
		return err
	}
	defer release()
	// A leftover that cannot be deleted now keeps its record, and fails no run.
	if _, err := l.Sweep(ctx); err != nil {
		fmt.Fprintf(l.Log, "fm-sim: a leftover temporary simulator stays: %v\n", err)
	}
	if err := l.clear(ctx, pad); err != nil {
		return err
	}

	// Caught from before anything is made until it is deleted.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	f, name, err := l.record()
	if err != nil {
		return err
	}
	defer f.Close()
	defer func() {
		if rmErr := l.remove(context.WithoutCancel(ctx), name); rmErr != nil {
			// Logged as well: a failed command's exit status hides this error.
			fmt.Fprintf(l.Log, "fm-sim: could not delete %s, `fm-sim sweep` tries again: %v\n", name, rmErr)
			err = errors.Join(err, rmErr)
		}
	}()
	if made != nil {
		if err := made(); err != nil {
			fmt.Fprintf(l.Log, "fm-sim: %v\n", err)
		}
	}
	udid, err := l.Sys.Create(ctx, name, kind.ID, runtime.ID)
	if err != nil {
		return err
	}
	select {
	case s := <-signals:
		return Stopped{s}
	default:
	}
	fmt.Fprintf(l.Log, "fm-sim: made %s, a %s on iOS %s: %s\n", name, kind.Name, runtime.Version, udid)
	args := slices.Clone(argv)
	for i := range args {
		args[i] = strings.ReplaceAll(args[i], UDIDWord, udid)
	}
	cmd, err := l.command(ctx, udid, args)
	if err != nil {
		return err
	}
	cmd.Env = append(cmd.Env, UDIDEnv+"="+udid)
	return forward(cmd, signals)
}
