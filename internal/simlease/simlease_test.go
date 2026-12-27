// Intent: at most one iOS simulator is booted at a time, whatever the device,
// and no run's shutdown stops another run that is testing on one.
package simlease

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	phone = "E1141E3F-68CB-4F52-8165-9C13BEB9FFF8"
	pad   = "FF9486B5-CAB7-4C64-AAA8-21F0D1B98856"
)

// fakeMac stands in for simctl and ps. The device list is a real one; a command
// under a lease "boots" a device by creating the file boot names.
type fakeMac struct {
	devices []Device
	dir     string
	mu      sync.Mutex
	ps      []string
	shut    []string
}

func newMac(t *testing.T) *fakeMac {
	t.Helper()
	b, err := os.ReadFile("testdata/devices.json")
	if err != nil {
		t.Fatal(err)
	}
	all, err := ParseDevices(b)
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		all[i].State = "Shutdown"
	}
	return &fakeMac{devices: all, dir: t.TempDir()}
}

func (m *fakeMac) boot(udid string) string { return filepath.Join(m.dir, udid) }

func (m *fakeMac) Devices(context.Context) ([]Device, error) {
	all := slices.Clone(m.devices)
	for i := range all {
		if exists(m.boot(all[i].UDID)) {
			all[i].State = "Booted"
		}
	}
	return all, nil
}

func (m *fakeMac) Shutdown(_ context.Context, udid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shut = append(m.shut, udid)
	return os.Remove(m.boot(udid))
}

func (m *fakeMac) Commands(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ps, nil
}

func (m *fakeMac) setCommands(ps []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ps = ps
}

// waitLog reports each "waiting" line a lease logs, so a test sees that a run is
// waiting instead of guessing from elapsed time.
type waitLog chan string

func (w waitLog) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "waiting") {
		w <- string(p)
	}
	return len(p), nil
}

// waits fails unless the run logs that it is waiting before it finishes.
func waits(t *testing.T, log waitLog, done chan error) string {
	t.Helper()
	select {
	case line := <-log:
		return line
	case err := <-done:
		t.Fatalf("the run finished without waiting: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the run never said it was waiting")
	}
	return ""
}

func psLines(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/ps.txt")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// until waits for a file that a command under a lease creates.
func until(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !exists(path); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
	}
}

// hold starts a run that boots the device and stays until release is called.
func hold(t *testing.T, l Lease, m *fakeMac, udid string) (release func()) {
	t.Helper()
	stop := filepath.Join(t.TempDir(), "stop")
	done := make(chan error, 1)
	go func() {
		done <- l.Run(context.Background(), udid, []string{"sh", "-c", `touch "$0"; while [ -d "$2" ] && [ ! -e "$1" ]; do sleep 0.01; done`, m.boot(udid), stop, filepath.Dir(stop)})
	}()
	until(t, m.boot(udid))
	return func() {
		t.Helper()
		if err := os.WriteFile(stop, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestShutdownLeavesAHeldDeviceBooted(t *testing.T) {
	m, dir := newMac(t), t.TempDir()
	var walkLog bytes.Buffer
	release := hold(t, Lease{Sys: m, Dir: dir, Log: &bytes.Buffer{}}, m, phone)

	if err := (Lease{Sys: m, Dir: dir, Log: &walkLog}).Shutdown(context.Background(), "iPhone 18 Pro"); err != nil {
		t.Fatal(err)
	}
	if len(m.shut) != 0 {
		t.Fatalf("shut down a device another run holds: %v", m.shut)
	}
	if !strings.Contains(walkLog.String(), "left iPhone 18 Pro booted, held by pid ") {
		t.Fatalf("log: %q", walkLog.String())
	}

	release()
	if !slices.Equal(m.shut, []string{phone}) {
		t.Fatalf("the run that booted the device should shut it down, got %v", m.shut)
	}
}

func TestASecondRunWaitsForTheFirstWhateverTheDevice(t *testing.T) {
	for name, c := range map[string]struct{ first, second string }{
		"same device":            {phone, phone},
		"iPad behind iPhone":     {phone, pad},
		"iPhone behind the iPad": {pad, phone},
	} {
		t.Run(name, func(t *testing.T) {
			m, dir := newMac(t), t.TempDir()
			release := hold(t, Lease{Sys: m, Dir: dir, Log: &bytes.Buffer{}}, m, c.first)

			booted := filepath.Join(t.TempDir(), "booted")
			log, done := make(waitLog, 1), make(chan error, 1)
			go func() {
				done <- (Lease{Sys: m, Dir: dir, Log: log}).Run(context.Background(), c.second,
					[]string{"sh", "-c", `touch "$0"; ls "$1" > "$2"`, m.boot(c.second), m.dir, booted})
			}()
			waits(t, log, done)
			if len(m.shut) != 0 || exists(booted) {
				t.Fatalf("second run went ahead while the first held the lease, shut %v", m.shut)
			}

			release()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(booted)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.second+"\n" {
				t.Fatalf("booted during the second run: %q, want only %s", got, c.second)
			}
		})
	}
}

func TestRunShutsDownAnUnheldBootBeforeStarting(t *testing.T) {
	m := newMac(t)
	if err := os.WriteFile(m.boot(pad), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The command fails if the iPad is still booted when it starts.
	if err := (Lease{Sys: m, Dir: t.TempDir(), Log: &bytes.Buffer{}}).Run(context.Background(), phone, []string{"test", "!", "-e", m.boot(pad)}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.shut, []string{pad}) {
		t.Fatalf("shut = %v, want the iPad only", m.shut)
	}
}

func TestRunWaitsForAnUnleasedTestRunOnAnotherDevice(t *testing.T) {
	m := newMac(t)
	if err := os.WriteFile(m.boot(pad), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.setCommands([]string{strings.Replace(psLines(t)[1], phone, pad, 1)})

	started := filepath.Join(t.TempDir(), "started")
	log, done := make(waitLog, 1), make(chan error, 1)
	go func() {
		l := Lease{Sys: m, Dir: t.TempDir(), Log: log, Poll: time.Millisecond}
		done <- l.Run(context.Background(), phone, []string{"touch", started})
	}()
	waits(t, log, done)
	if len(m.shut) != 0 || exists(started) {
		t.Fatalf("did not leave the iPad's test run alone, shut %v", m.shut)
	}

	m.setCommands(nil)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !exists(started) || !slices.Equal(m.shut, []string{pad}) {
		t.Fatalf("after the test run ended: started %v, shut %v", exists(started), m.shut)
	}
}

func TestANestedRunCannotTakeASecondDevice(t *testing.T) {
	m := newMac(t)
	started := filepath.Join(t.TempDir(), "started")
	l := Lease{Sys: m, Dir: t.TempDir(), Held: phone, Log: &bytes.Buffer{}}
	err := l.Run(context.Background(), pad, []string{"touch", started})
	if err == nil || !strings.Contains(err.Error(), "one simulator at a time") || exists(started) {
		t.Fatalf("err = %v, started %v", err, exists(started))
	}
}

func TestShutdownLeavesAnUnleasedTestRunAlone(t *testing.T) {
	for name, run := range map[string]func(Lease, *fakeMac) error{
		"after a run": func(l Lease, m *fakeMac) error {
			return l.Run(context.Background(), phone, []string{"touch", m.boot(phone)})
		},
		"by hand": func(l Lease, m *fakeMac) error {
			if err := os.WriteFile(m.boot(phone), nil, 0o600); err != nil {
				return err
			}
			return l.Shutdown(context.Background(), phone)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMac(t)
			m.setCommands(psLines(t))
			if err := run(Lease{Sys: m, Dir: t.TempDir(), Log: &bytes.Buffer{}}, m); err != nil {
				t.Fatal(err)
			}
			if len(m.shut) != 0 {
				t.Fatalf("shut down a device an xcodebuild is testing on: %v", m.shut)
			}
		})
	}
}

func TestRunKeepsABootItDidNotMake(t *testing.T) {
	m := newMac(t)
	if err := os.WriteFile(m.boot(phone), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (Lease{Sys: m, Dir: t.TempDir(), Log: &bytes.Buffer{}}).Run(context.Background(), phone, []string{"true"}); err != nil {
		t.Fatal(err)
	}
	if len(m.shut) != 0 {
		t.Fatalf("shut down a device that was booted before the run: %v", m.shut)
	}
}

func TestUsing(t *testing.T) {
	lines := psLines(t)
	wrapper, byID, ci := lines[0], lines[1], lines[2]
	pro := Device{UDID: phone, Name: "iPhone 18 Pro"}
	named := func(destination string) string {
		return "/Applications/Xcode.app/Contents/Developer/usr/bin/xcodebuild test -scheme Demo iOS -destination " + destination
	}
	for _, c := range []struct {
		line string
		uses bool
	}{
		{byID, true},
		{ci, false},      // another device
		{wrapper, false}, // still waiting in line
		{named("platform=iOS Simulator,name=iPhone 18 Pro"), true},
		{named("platform=iOS Simulator,name=iPhone 18 Pro,OS=27.0"), true},
		{named("platform=iOS Simulator,name=iPhone 18 Pro -derivedDataPath dd"), true},
		{named("platform=iOS Simulator,name=iPhone 18 Pro Max"), false},
		{"/bin/zsh -c source snapshot.sh && /usr/bin/xcodebuild test -destination platform=iOS Simulator,id=" + phone, false},
		{strings.Replace(byID, "/Xcode.app/", "/Xcode beta.app/", 1), true},
	} {
		if got := Using([]string{c.line}, pro) != ""; got != c.uses {
			t.Errorf("uses = %v, want %v: %s", got, c.uses, c.line)
		}
	}
}

// queueRun starts a run on the phone that appends its name to order once it holds
// the lease. It returns once the run has said it is waiting in line.
func queueRun(t *testing.T, l Lease, m *fakeMac, name, order string) chan error {
	t.Helper()
	log, done := make(waitLog, 1), make(chan error, 1)
	l.Log = log
	go func() {
		done <- l.Run(context.Background(), phone, []string{"sh", "-c", `echo "$0" >> "$1"`, name, order})
	}()
	waits(t, log, done)
	return done
}

// Intent: the shared simulator goes to the run that has waited longest, or to an
// urgent run before any run that is not urgent, so no run keeps losing its turn.
func TestTheRunThatHasWaitedLongestGoesNext(t *testing.T) {
	m := newMac(t)
	l := Lease{Sys: m, Dir: t.TempDir(), Log: &bytes.Buffer{}, Poll: time.Millisecond}
	release := hold(t, l, m, phone)
	order := filepath.Join(t.TempDir(), "order")

	b := queueRun(t, l, m, "B", order)
	c := queueRun(t, l, m, "C", order)
	release()
	for _, done := range []chan error{b, c} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(order)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "B\nC\n" {
		t.Fatalf("order the runs held the lease: %q, want B then C", got)
	}
}

func TestAnUrgentRunGoesBeforeALongerWaitingRun(t *testing.T) {
	m := newMac(t)
	l := Lease{Sys: m, Dir: t.TempDir(), Log: &bytes.Buffer{}, Poll: time.Millisecond}
	release := hold(t, l, m, phone)
	order := filepath.Join(t.TempDir(), "order")

	b := queueRun(t, l, m, "B", order)
	urgent := l
	urgent.Urgent = true
	c := queueRun(t, urgent, m, "C", order)
	release()
	for _, done := range []chan error{b, c} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(order)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "C\nB\n" {
		t.Fatalf("order the runs held the lease: %q, want the urgent C then B", got)
	}
}

// Intent: a run that died while waiting must not hold the line for the runs after it.
func TestATicketWhoseRunDiedDoesNotHoldTheLine(t *testing.T) {
	m, dir := newMac(t), t.TempDir()
	queue := filepath.Join(dir, "queue")
	if err := os.MkdirAll(queue, 0o700); err != nil {
		t.Fatal(err)
	}
	dead := filepath.Join(queue, "00000000000000000001-1.json")
	if err := os.WriteFile(dead, []byte(`{"urgent":false,"since":1,"device":"iPhone 18 Pro","command":"gone"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(t.TempDir(), "started")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	l := Lease{Sys: m, Dir: dir, Log: &bytes.Buffer{}, Poll: time.Millisecond}
	if err := l.Run(ctx, phone, []string{"touch", started}); err != nil {
		t.Fatalf("the run waited behind a dead ticket: %v", err)
	}
	if !exists(started) {
		t.Fatal("the run did not start")
	}
	left, err := os.ReadDir(queue)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("tickets left in the line after the runs ended: %d", len(left))
	}
}

// Intent: the home view reads who holds the simulator without taking a turn or
// leaving a file.
func TestPeekSaysWhoHoldsTheLeaseAndCreatesNothing(t *testing.T) {
	m, dir := newMac(t), filepath.Join(t.TempDir(), "lease")
	l := Lease{Sys: m, Dir: dir, Log: &bytes.Buffer{}}
	held, waiting, err := l.Peek()
	if err != nil || held != "" || waiting != 0 {
		t.Fatalf("with no run: held %q, %d waiting, %v", held, waiting, err)
	}
	if exists(dir) {
		t.Fatalf("looking created %s", dir)
	}

	release := hold(t, l, m, phone)
	log, done := make(waitLog, 1), make(chan error, 1)
	go func() {
		done <- (Lease{Sys: m, Dir: dir, Log: log}).Run(context.Background(), pad, []string{"true"})
	}()
	waits(t, log, done)
	held, waiting, err = l.Peek()
	if err != nil || !strings.HasPrefix(held, "pid ") || waiting != 1 {
		t.Errorf("with a holder and a waiter: held %q, %d waiting, %v", held, waiting, err)
	}

	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if held, waiting, err = l.Peek(); err != nil || held != "" || waiting != 0 {
		t.Errorf("afterwards: held %q, %d waiting, %v", held, waiting, err)
	}
}
