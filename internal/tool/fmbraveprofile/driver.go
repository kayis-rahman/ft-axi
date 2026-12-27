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
	exe, err := exec.LookPath(driverTool)
	if errors.Is(err, exec.ErrNotFound) {
		// The task-close stop may run without the user's own bin on PATH.
		home, herr := os.UserHomeDir()
		if herr != nil {
			return herr
		}
		exe = filepath.Join(home, ".local", "bin", driverTool)
		if _, err = os.Stat(exe); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "--session", owner, "close").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s session %s not closed: %v %s", driverTool, owner, err, strings.TrimSpace(string(out)))
	}
	return nil
}
