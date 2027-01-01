package simlease

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// A run that waits for the lease after the heavy-run line admitted it holds its
// memory all that time. So a simulator run waits here first, outside the line,
// and joins only once the simulator is free. It holds no lease meanwhile. What
// it does hold is the turn, a second lock and queue that only runs on their way
// into the line use, so that one such run is in the line at a time. A run the
// line has admitted never waits for the turn, so no two runs wait on each other.
func (l Lease) turn() Lease {
	l.Dir = filepath.Join(l.Dir, "turn")
	return l
}

// EnterLine waits for the turn and then for the device to be free, and runs
// line, which asks the heavy-run line for a run that takes the lease. The turn
// is kept until line ends. An empty id stands for a temporary iPad. argv is the
// command the run is for. The error is line's own when line fails.
func (l Lease) EnterLine(ctx context.Context, id string, argv, line []string) error {
	// Inside a lease, waiting for the line could wait on the run that holds it.
	if l.Held != "" {
		return refused()
	}
	d := Device{Name: "a temporary iPad"}
	if id != "" {
		var err error
		if d, err = l.device(ctx, id); err != nil {
			return err
		}
	}
	release, err := l.turn().acquire(ctx, d, argv)
	if err != nil {
		return err
	}
	defer release()
	if err := l.awaitFree(ctx, d); err != nil {
		return err
	}
	cmd := l.plain(ctx, line)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	return forward(cmd, signals)
}

// awaitFree returns once no run holds or waits for the lease and no xcodebuild
// tests on d or on another booted iOS simulator, which an admitted run would
// have to wait for.
func (l Lease) awaitFree(ctx context.Context, d Device) error {
	said := false
	for {
		by, err := l.busy(ctx, d)
		if err != nil || by == "" {
			return err
		}
		if !said {
			said = true
			fmt.Fprintf(l.Log, "fm-sim: waiting for the simulator to be free before joining the heavy-run line: %.200s\n", by)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(l.Poll):
		}
	}
}

// busy says what uses the simulator, or "" when it is free.
func (l Lease) busy(ctx context.Context, d Device) (string, error) {
	held, waiting, err := l.peek()
	if err != nil || held != "" {
		return held, err
	}
	if waiting > 0 {
		return fmt.Sprintf("%d run(s) wait for the lease", waiting), nil
	}
	all, err := l.Sys.Devices(ctx)
	if err != nil {
		return "", err
	}
	commands, err := l.Sys.Commands(ctx)
	if err != nil {
		return "", err
	}
	for _, other := range all {
		if other.UDID != d.UDID && (!other.IOS || !other.booted()) {
			continue
		}
		if c := Using(commands, other); c != "" {
			return c, nil
		}
	}
	return "", nil
}
