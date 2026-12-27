// Package systemd loads the cache timer on a Linux computer, as package launchd
// does on a Mac.
package systemd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const name = "fm-cache"

// Apart is an account whose caches are trimmed in its own folders, as that
// account.
type Apart struct{ User, Home string }

// Timer is where the units live and how systemd is told about them.
type Timer struct {
	Dir       string
	Systemctl func(args ...string) error
}

// System is this computer's systemd.
func System() Timer {
	return Timer{Dir: "/etc/systemd/system", Systemctl: func(args ...string) error {
		out, err := exec.Command("systemctl", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}}
}

// Units returns the hourly trim's service and timer for the program at binary.
func Units(binary string, apart []Apart) (service, timer string) {
	var b strings.Builder
	b.WriteString(`[Unit]
Description=Trim the shared build caches to their size caps

[Service]
Type=oneshot
Nice=10
IOSchedulingClass=idle
`)
	fmt.Fprintf(&b, "ExecStart=%s cache trim\n", binary)
	// An account kept apart trims its own folders: it can rearrange them, and
	// root must not delete through what it puts there.
	for _, a := range apart {
		fmt.Fprintf(&b, "ExecStart=/usr/sbin/runuser -u %s -- %s cache trim --home %s\n", a.User, binary, a.Home)
	}
	return b.String(), `[Unit]
Description=Hourly trim of the shared build caches

[Timer]
OnCalendar=hourly
RandomizedDelaySec=5min
Persistent=true

[Install]
WantedBy=timers.target
`
}

// Install writes the units and starts the timer. It restarts no service.
func (t Timer) Install(binary string, apart []Apart) (string, error) {
	if strings.Contains(binary, "/worktrees/") {
		return "", fmt.Errorf("refusing to install from a worktree (%s): copy the program to /usr/local/bin and run install from there", binary)
	}
	service, timer := Units(binary, apart)
	for file, text := range map[string]string{name + ".service": service, name + ".timer": timer} {
		if err := os.WriteFile(filepath.Join(t.Dir, file), []byte(text), 0o644); err != nil {
			return "", err
		}
	}
	if err := t.Systemctl("daemon-reload"); err != nil {
		return "", err
	}
	if err := t.Systemctl("enable", "--now", name+".timer"); err != nil {
		return "", err
	}
	return filepath.Join(t.Dir, name+".timer"), nil
}

// Installed reports whether the timer's file is on this computer.
func (t Timer) Installed() bool {
	_, err := os.Stat(filepath.Join(t.Dir, name+".timer"))
	return err == nil
}

// Uninstall stops the timer and removes the units, and says whether there was
// one.
func (t Timer) Uninstall() (bool, error) {
	if !t.Installed() {
		return false, nil
	}
	if err := t.Systemctl("disable", "--now", name+".timer"); err != nil {
		return false, err
	}
	for _, file := range []string{name + ".timer", name + ".service"} {
		if err := os.Remove(filepath.Join(t.Dir, file)); err != nil && !os.IsNotExist(err) {
			return false, err
		}
	}
	return true, t.Systemctl("daemon-reload")
}
