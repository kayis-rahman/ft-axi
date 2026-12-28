// Intent: a task gets a temporary iPad simulator that is always deleted, also
// when its command fails or the run is stopped, and no other simulator is ever
// deleted or erased, and no runtime is added.
package simlease

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The newest iPad of testdata/runtimes.json's only iOS runtime.
const newestIPad = "com.apple.CoreSimulator.SimDeviceType.iPad-Pro-13-inch-M5-16GB"

func tempLease(t *testing.T, m *fakeMac) Lease {
	t.Helper()
	l := testLease(t, m)
	l.Admitted = true
	return l
}

func testLease(t *testing.T, m *fakeMac) Lease {
	t.Helper()
	return Lease{Sys: m, Dir: t.TempDir(), Log: io.Discard, Poll: 1}
}

func udids(devices []Device) []string {
	var all []string
	for _, d := range devices {
		all = append(all, d.UDID)
	}
	slices.Sort(all)
	return all
}

// onlyTheNewOneWentAway fails unless the simulators are those there before, the
// one temporary simulator was made and deleted, and its record is gone.
func onlyTheNewOneWentAway(t *testing.T, l Lease, m *fakeMac, before []string) {
	t.Helper()
	all, _ := m.AllDevices(context.Background())
	if got := udids(all); !slices.Equal(got, before) {
		t.Errorf("simulators afterwards %v, want those there before %v", got, before)
	}
	if len(m.made) != 1 || !slices.Equal(m.deleted, []string{m.made[0].UDID}) {
		t.Errorf("made %v, deleted %v; want one made and only it deleted", m.made, m.deleted)
	}
	if left, _ := os.ReadDir(l.tempDir()); len(left) != 0 {
		t.Errorf("records left: %v", left)
	}
}

func TestATemporaryIPadIsDeletedAfterItsCommandSucceedsOrFails(t *testing.T) {
	for name, exit := range map[string]int{"succeeds": 0, "fails": 7} {
		t.Run(name, func(t *testing.T) {
			m := newMac(t)
			l := tempLease(t, m)
			all, _ := m.AllDevices(context.Background())
			before := udids(all)
			seen := filepath.Join(t.TempDir(), "seen")
			err := l.Temp(context.Background(), "", []string{"sh", "-c",
				`echo "$FM_SIM_UDID $FM_SIM_HELD $1" >"$0"; exit ` + map[int]string{0: "0", 7: "7"}[exit], seen, "id={udid}"}, nil)
			var failed *exec.ExitError
			if exit == 0 && err != nil || exit != 0 && (!errors.As(err, &failed) || failed.ExitCode() != exit) {
				t.Fatalf("err %v, want the command's exit %d", err, exit)
			}
			onlyTheNewOneWentAway(t, l, m, before)
			u := m.made[0].UDID
			if got, _ := os.ReadFile(seen); string(got) != u+" "+u+" id="+u+"\n" {
				t.Errorf("the command saw %q, want the new simulator %s", got, u)
			}
			if m.madeType != newestIPad || m.madeRuntime != "com.apple.CoreSimulator.SimRuntime.iOS-27-0" {
				t.Errorf("made %s on %s", m.madeType, m.madeRuntime)
			}
		})
	}
}

func TestAStopWhileTheCommandRunsStillDeletesTheIPad(t *testing.T) {
	for _, sig := range []string{"INT", "TERM", "HUP"} {
		t.Run(sig, func(t *testing.T) {
			m := newMac(t)
			l := tempLease(t, m)
			all, _ := m.AllDevices(context.Background())
			before := udids(all)
			// The command stops this process, which is running it.
			err := l.Temp(context.Background(), "", []string{"sh", "-c", "kill -" + sig + " $PPID; exec sleep 60"}, nil)
			var ended *exec.ExitError
			if !errors.As(err, &ended) {
				t.Fatalf("err %v, want the command ended by the signal", err)
			}
			onlyTheNewOneWentAway(t, l, m, before)
		})
	}
}

func TestAStopOrFailureWhileTheIPadIsMadeDeletesItAndRunsNothing(t *testing.T) {
	stop := func() error {
		mine := make(chan os.Signal, 1)
		signal.Notify(mine, syscall.SIGTERM)
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			return err
		}
		<-mine
		// Returns only once the signal reached every channel, the run's too.
		signal.Stop(mine)
		return nil
	}
	// simctl interrupted after the simulator exists but before it answered.
	broken := func() error { return errors.New("simctl create: signal: interrupt") }
	for name, during := range map[string]func() error{"stopped": stop, "simctl fails": broken} {
		t.Run(name, func(t *testing.T) {
			m := newMac(t)
			m.creating = during
			l := tempLease(t, m)
			all, _ := m.AllDevices(context.Background())
			before := udids(all)
			ran := filepath.Join(t.TempDir(), "ran")
			err := l.Temp(context.Background(), "", []string{"touch", ran}, nil)
			var stopped Stopped
			if name == "stopped" && (!errors.As(err, &stopped) || stopped.Signal != syscall.SIGTERM) || err == nil {
				t.Fatalf("err %v", err)
			}
			if exists(ran) {
				t.Error("the command ran")
			}
			onlyTheNewOneWentAway(t, l, m, before)
		})
	}
}

// killed leaves what a temp run killed outright leaves: its simulator, and a
// record the kernel has unlocked.
func killed(t *testing.T, l Lease, m *fakeMac) (udid, name string) {
	t.Helper()
	f, name, err := l.record()
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	udid, err = m.Create(context.Background(), name, newestIPad, "com.apple.CoreSimulator.SimRuntime.iOS-27-0")
	if err != nil {
		t.Fatal(err)
	}
	return udid, name
}

func TestSweepDeletesOnlyWhatAKilledRunLeft(t *testing.T) {
	ctx := context.Background()
	m := newMac(t)
	l := tempLease(t, m)
	// Named like ours, but this tool has no record of making it.
	if _, err := m.Create(ctx, tempPrefix+"0123456789abcdef", newestIPad, ""); err != nil {
		t.Fatal(err)
	}
	live, liveName, err := l.record()
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if _, err := m.Create(ctx, liveName, newestIPad, ""); err != nil {
		t.Fatal(err)
	}
	all, _ := m.AllDevices(ctx)
	before := udids(all)
	dead, deadName := killed(t, l, m)

	// An xcodebuild the dead run started may still be testing on it.
	m.setCommands([]string{"/usr/bin/xcodebuild test -destination id=" + dead})
	if swept, err := l.Sweep(ctx); err != nil || len(swept) != 0 {
		t.Fatalf("swept %v, %v while in use", swept, err)
	}
	m.setCommands(nil)
	swept, err := l.Sweep(ctx)
	if err != nil || !slices.Equal(swept, []string{deadName}) {
		t.Fatalf("swept %v, %v; want %s", swept, err, deadName)
	}
	all, _ = m.AllDevices(ctx)
	if got := udids(all); !slices.Equal(got, before) || !slices.Equal(m.deleted, []string{dead}) {
		t.Errorf("deleted %v, left %v", m.deleted, got)
	}
}

func TestTheNextRunDeletesWhatAKilledRunLeft(t *testing.T) {
	for _, kind := range []string{"run", "temp"} {
		t.Run(kind, func(t *testing.T) {
			m := newMac(t)
			l := tempLease(t, m)
			dead, _ := killed(t, l, m)
			var err error
			if kind == "run" {
				err = l.Run(context.Background(), phone, []string{"true"})
			} else {
				err = l.Temp(context.Background(), "", []string{"true"}, nil)
			}
			if err != nil || !slices.Contains(m.deleted, dead) {
				t.Errorf("deleted %v, %v; want the leftover %s", m.deleted, err, dead)
			}
		})
	}
}

func TestAFailedDeleteIsReportedAndTriedAgain(t *testing.T) {
	m := newMac(t)
	m.deleteErr = errors.New("simctl delete: exit status 164")
	l := tempLease(t, m)
	if err := l.Temp(context.Background(), "", []string{"true"}, nil); !errors.Is(err, m.deleteErr) {
		t.Fatalf("err %v, want the delete's", err)
	}
	m.deleteErr = nil
	if swept, err := l.Sweep(context.Background()); err != nil || len(swept) != 1 || !slices.Equal(m.deleted, []string{m.made[0].UDID}) {
		t.Errorf("swept %v, %v, deleted %v", swept, err, m.deleted)
	}
}

func TestAWaitingTempRunHasMadeNothing(t *testing.T) {
	m := newMac(t)
	l := testLease(t, m)
	release := hold(t, l, m, phone)
	log := make(waitLog, 4)
	waiter := l
	waiter.Admitted, waiter.Log = true, log
	done := make(chan error, 1)
	go func() { done <- waiter.Temp(context.Background(), "", []string{"true"}, nil) }()
	waits(t, log, done)
	m.mu.Lock()
	made := len(m.made)
	m.mu.Unlock()
	if made != 0 {
		t.Error("a simulator was made before the run had the lease")
	}
	release()
	if err := <-done; err != nil || len(m.made) != 1 {
		t.Errorf("made %v, %v", m.made, err)
	}
}

func TestOnlyAnInstalledIPadIsMade(t *testing.T) {
	m := newMac(t)
	l := tempLease(t, m)
	if err := l.Temp(context.Background(), "iPad (A16)", []string{"true"}, nil); err != nil || m.madeType != "com.apple.CoreSimulator.SimDeviceType.iPad-A16" {
		t.Errorf("by name made %q, %v", m.madeType, err)
	}
	for _, want := range []string{"iPhone 18 Pro", "iPad Pro 99-inch"} {
		if err := l.Temp(context.Background(), want, []string{"true"}, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--type %q: %v", want, err)
		}
	}
	if len(m.made) != 1 {
		t.Errorf("made %v", m.made)
	}
}

func TestTheNewestAvailableIOSRuntimeIsUsed(t *testing.T) {
	pad := []DeviceType{{ID: "pad", Name: "iPad", Family: "iPad"}}
	runtimes := newMac(t).runtimes
	// An older and an unavailable newer one beside the real reading.
	runtimes = append(slices.Clone(runtimes),
		Runtime{ID: "old", Version: "9.3", Platform: "iOS", Available: true, Types: pad},
		Runtime{ID: "broken", Version: "28.0", Platform: "iOS", Types: pad})
	r, kind, err := pickIPad(runtimes, "")
	if err != nil || r.ID != "com.apple.CoreSimulator.SimRuntime.iOS-27-0" || kind.ID != newestIPad {
		t.Errorf("picked %s %s, %v", r.ID, kind.ID, err)
	}
}

func TestATempRunCannotStartInsideAnotherRun(t *testing.T) {
	m := newMac(t)
	l := tempLease(t, m)
	l.Held = phone
	if err := l.Temp(context.Background(), "", []string{"true"}, nil); err == nil || len(m.made) != 0 {
		t.Errorf("err %v, made %v", err, m.made)
	}
}

// Against the real simctl, without booting anything: set FM_SIM_REAL=1 when the
// simctl calls change. ownOnly hides booted simulators, so the run shuts down
// none of another task's.
type ownOnly struct{ Mac }

func (o ownOnly) Devices(ctx context.Context) ([]Device, error) {
	all, err := o.Mac.Devices(ctx)
	return slices.DeleteFunc(all, Device.booted), err
}

func TestRealSimctlMakesAndDeletesATemporaryIPad(t *testing.T) {
	if os.Getenv("FM_SIM_REAL") == "" {
		t.Skip("set FM_SIM_REAL=1 to make a real simulator")
	}
	ctx := context.Background()
	l := Lease{Sys: ownOnly{}, Dir: t.TempDir(), Log: testWriter{t}, Poll: 1, Admitted: true}
	all, err := Mac{}.AllDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before := udids(all)
	listed := filepath.Join(t.TempDir(), "listed")
	err = l.Temp(ctx, "", []string{"sh", "-c", `xcrun simctl list devices | grep "$FM_SIM_UDID" >"$0"; exit 3`, listed}, nil)
	var failed *exec.ExitError
	if !errors.As(err, &failed) || failed.ExitCode() != 3 {
		t.Fatalf("err %v", err)
	}
	line, _ := os.ReadFile(listed)
	if !strings.Contains(string(line), tempPrefix) {
		t.Errorf("the command found %q, want the temporary simulator", line)
	}
	t.Logf("while running: %s", line)
	all, err = Mac{}.AllDevices(ctx)
	if got := udids(all); err != nil || !slices.Equal(got, before) {
		t.Errorf("afterwards %v, before %v, %v", got, before, err)
	}
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) { w.t.Logf("%s", p); return len(p), nil }
