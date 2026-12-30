package fmbraveprofile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
)

const driverTool = "agent-browser"

// sessionName is what agent-browser accepts; it refuses any other owner, which
// therefore never had a session.
var sessionName = regexp.MustCompile(`^[\p{L}\p{N}_-]+$`)

// closeDriver ends the owner's agent-browser helper, the session named after
// the owner. A helper attached to a running browser has no idle limit unless
// one was asked for, and its close leaves that browser and its tabs open.
// A computer without agent-browser has no helper to end.
func closeDriver(ctx context.Context, owner string) error {
	if !sessionName.MatchString(owner) {
		return nil
	}
	exe, err := driverPath()
	if err != nil || exe == "" {
		return err
	}
	if err := drive(ctx, exe, owner, "close"); err != nil {
		return fmt.Errorf("%s session %s not closed: %w", driverTool, owner, err)
	}
	return nil
}

// driverPath is where agent-browser is, "" on a computer without it.
func driverPath() (string, error) {
	exe, err := exec.LookPath(driverTool)
	if !errors.Is(err, exec.ErrNotFound) {
		return exe, err
	}
	// The task-close stop may run without the user's own bin on PATH.
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	exe = filepath.Join(home, ".local", "bin", driverTool)
	_, err = os.Stat(exe)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return exe, err
}

func drive(ctx context.Context, exe, session string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, append([]string{"--session", session}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// canAttach refuses a session tab open could not attach, or close-all and show
// would not know as the owner's own: they go by the owner's name.
func canAttach(session, owner string) error {
	if session != owner || !sessionName.MatchString(session) {
		return axi.Usagef("--session must be the --owner key, in letters, digits, - and _").
			With("close-all ends, and show leaves in, only the session named after the owner")
	}
	exe, err := driverPath()
	if err == nil && exe == "" {
		err = fmt.Errorf("%s is not installed, so --session cannot attach it", driverTool)
	}
	return err
}

// attach puts the session on the tab. The order matters: --pin-tab on the first
// call opens a stray blank tab, and without the second a closed tab moves the
// session to another one.
func attach(ctx context.Context, session, profile, id string) error {
	exe, err := driverPath()
	if err != nil {
		return err
	}
	url, err := braveprofile.URL(ctx, profile)
	if err != nil {
		return err
	}
	for _, args := range [][]string{
		{"--cdp", url, "--idle-timeout", "30m", "tab", id},
		{"--pin-tab", "get", "title"},
	} {
		if err := drive(ctx, exe, session, args...); err != nil {
			return fmt.Errorf("%s not attached to the new tab, so it was closed: %w", driverTool, err)
		}
	}
	return nil
}
