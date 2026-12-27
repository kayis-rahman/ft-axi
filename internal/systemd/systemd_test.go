package systemd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Intent: the Linux timer trims hourly, an account kept apart trims its own
// folders as itself, and installing restarts no running service.
func TestInstallStartsAnHourlyTrimAndRestartsNothing(t *testing.T) {
	var calls []string
	timer := Timer{Dir: t.TempDir(), Systemctl: func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}}
	if _, err := timer.Install("/usr/local/bin/ft-axi", []Apart{{User: "agent", Home: "/var/lib/agent/home"}}); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(timer.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, want := range []string{
		"Type=oneshot\n",
		"ExecStart=/usr/local/bin/ft-axi cache trim\n",
		"ExecStart=/usr/sbin/runuser -u agent -- /usr/local/bin/ft-axi cache trim --home /var/lib/agent/home\n",
	} {
		if !strings.Contains(read("fm-cache.service"), want) {
			t.Errorf("service has no %q:\n%s", want, read("fm-cache.service"))
		}
	}
	if !strings.Contains(read("fm-cache.timer"), "OnCalendar=hourly\n") {
		t.Errorf("timer is not hourly:\n%s", read("fm-cache.timer"))
	}
	if got := strings.Join(calls, "; "); got != "daemon-reload; enable --now fm-cache.timer" {
		t.Errorf("systemctl ran %q", got)
	}
	if !timer.Installed() {
		t.Error("not reported installed")
	}

	calls = nil
	if removed, err := timer.Uninstall(); !removed || err != nil {
		t.Fatalf("uninstall = %v, %v", removed, err)
	}
	if got := strings.Join(calls, "; "); got != "disable --now fm-cache.timer; daemon-reload" || timer.Installed() {
		t.Errorf("after uninstall systemctl ran %q, installed %v", got, timer.Installed())
	}
}

// Intent: as on a Mac, the timer never points into a task worktree, which is
// deleted when its task closes.
func TestInstallRefusesAWorktree(t *testing.T) {
	timer := Timer{Dir: t.TempDir(), Systemctl: func(...string) error { return nil }}
	if _, err := timer.Install("/work/worktrees/abc/bin/ft-axi", nil); err == nil || timer.Installed() {
		t.Errorf("installed from a worktree: %v", err)
	}
}
