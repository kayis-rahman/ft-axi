package cachetrim

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

type execExitError struct {
	code int
	msg  string
}

func (e *execExitError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return fmt.Sprintf("exit status %d", e.code)
}

// runPGrep succeeds when a process named name is running. A non-match is exit
// status 1, which the caller reads from *execExitError.
func runPGrep(name string) error {
	out, err := exec.Command("pgrep", "-x", name).CombinedOutput()
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &execExitError{code: exit.ExitCode(), msg: string(out)}
	}
	return err
}

// processCommands lists every account's command lines, unwrapped.
func processCommands() ([]string, error) {
	out, err := exec.Command("ps", "-axww", "-o", "command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return strings.Split(string(out), "\n"), nil
}
