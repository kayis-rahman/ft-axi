package braveprofile

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// lockPID is the live process named by Chromium's SingletonLock (a symlink
// named host-pid), or 0. A stale lock names a dead pid.
func lockPID(dir string) int {
	target, err := os.Readlink(filepath.Join(dir, "SingletonLock"))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(target[strings.LastIndex(target, "-")+1:])
	if err != nil || pid <= 0 || syscall.Kill(pid, 0) != nil {
		return 0
	}
	return pid
}

// ProfileLocked reports whether a running Brave holds the profile.
func ProfileLocked(dir string) bool { return lockPID(dir) != 0 }

var debugPort = regexp.MustCompile(`--remote-debugging-port=(\d+)`)

// holderPort is the debugging port of the Brave that holds the profile, or 0.
// It is read from that process, not from the port list, because a Brave started
// earlier may answer on another port.
func holderPort(ctx context.Context, dir string) int {
	pid := lockPID(dir)
	if pid == 0 {
		return 0
	}
	out, err := exec.CommandContext(ctx, "ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	// A crash leaves the lock behind, and its pid may now be another Brave.
	profile := regexp.QuoteMeta("fm-browser-profiles/" + filepath.Base(dir))
	cmd := strings.TrimSpace(string(out))
	if !regexp.MustCompile(profile + `/?(\s|$)`).MatchString(cmd) {
		return 0
	}
	m := debugPort.FindStringSubmatch(cmd)
	if m == nil {
		return 0
	}
	port, _ := strconv.Atoi(m[1])
	if port == 0 {
		// Brave picked the port itself and wrote it in the profile.
		b, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
		if err != nil {
			return 0
		}
		first, _, _ := strings.Cut(string(b), "\n")
		port, _ = strconv.Atoi(strings.TrimSpace(first))
	}
	return port
}

func profileDir(name string) (string, error) {
	if _, ok := Profiles[name]; !ok {
		return "", fmt.Errorf("unknown profile %q (known: %v)", name, Names())
	}
	root, err := ProfileRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, name), nil
}

// running is the port of the answering Brave that holds the profile.
func running(ctx context.Context, dir string) (int, bool) {
	port := holderPort(ctx, dir)
	if port == 0 {
		return 0, false
	}
	_, up := Probe(ctx, port)
	return port, up
}

func baseURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

// URL is where to attach for the profile: the running Brave that holds it,
// else the profile's listed port, where start will put it.
func URL(ctx context.Context, name string) (string, error) {
	dir, err := profileDir(name)
	if err != nil {
		return "", err
	}
	if port, up := running(ctx, dir); up {
		return baseURL(port), nil
	}
	return baseURL(Profiles[name].Port), nil
}
