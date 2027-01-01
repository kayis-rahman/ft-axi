package simlease

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// State is one device and who uses it. Lease and Xcodebuild are empty when
// nobody does, and are not cut short.
type State struct {
	Device     Device
	Lease      string
	Xcodebuild string
}

// Status says who holds the lease and who uses the device. It changes nothing.
func (l Lease) Status(ctx context.Context, id string) (State, error) {
	d, err := l.device(ctx, id)
	if err != nil {
		return State{}, err
	}
	lease, _, err := l.Peek()
	if err != nil {
		return State{}, err
	}
	commands, err := l.Sys.Commands(ctx)
	if err != nil {
		return State{}, err
	}
	return State{Device: d, Lease: lease, Xcodebuild: Using(commands, d)}, nil
}

// Peek says who holds the lease, empty for nobody, and how many runs wait for
// it or for their turn to join the heavy-run line. It reads the lease's files
// and writes, creates and removes nothing.
func (l Lease) Peek() (held string, waiting int, err error) {
	held, waiting, err = l.peek()
	if err != nil {
		return "", 0, err
	}
	_, turns, err := l.turn().peek()
	return held, waiting + turns, err
}

// peek is Peek for one lock and its queue.
func (l Lease) peek() (held string, waiting int, err error) {
	f, err := os.Open(filepath.Join(l.Dir, "simulator.lock"))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return "", 0, err
	default:
		defer f.Close()
		// A shared lock is refused only while a run holds the lease, and keeps
		// no reader of this kind from another.
		locked, err := isLocked(f, syscall.LOCK_SH)
		if err != nil {
			return "", 0, err
		}
		if locked {
			held = holder(f)
		}
	}
	entries, err := os.ReadDir(l.queueDir())
	if errors.Is(err, os.ErrNotExist) {
		return held, 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	for _, e := range entries {
		ticket, err := os.Open(filepath.Join(l.queueDir(), e.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", 0, err
		}
		// A waiting run keeps its ticket locked; a dead run's ticket is free.
		live, err := isLocked(ticket, syscall.LOCK_EX)
		ticket.Close()
		if err != nil {
			return "", 0, err
		}
		if live {
			waiting++
		}
	}
	return held, waiting, nil
}

// isLocked tries the lock without waiting. One it gets is released by closing f.
func isLocked(f *os.File, how int) (bool, error) {
	err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}
