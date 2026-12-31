package ftupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/reload"
	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// startRun runs program, which must answer within a minute.
func startRun(ctx context.Context, program string, args ...string) (string, error) {
	limited, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(limited, program, args...)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("`%s` failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// smoke says why the installed program does not start here, or nil: it names
// its version, reads the settings and takes every loaded timer's command line,
// and launchd starts each timer it has just loaded again.
func smoke(ctx context.Context, program string) error {
	version, err := startRun(ctx, program, "--version")
	if err != nil {
		return err
	}
	if version == "" {
		return errors.New("`--version` printed nothing")
	}
	if _, err := startRun(ctx, program, "timer", "update", "smoke"); err != nil {
		return err
	}
	jobs, err := reload.Loaded(ctx, program)
	if err != nil {
		return err
	}
	pending, err := reload.Pending()
	if err != nil {
		return err
	}
	for _, job := range jobs {
		words, err := reload.Words(ctx, job.Plist)
		if err != nil {
			return err
		}
		// Past "--" the words are another program's, and --help would run them.
		if !slices.Contains(words, "--") {
			if _, err := startRun(ctx, words[0], append(words[1:], "--help")...); err != nil {
				return fmt.Errorf("%s: %w", job.Label, err)
			}
		}
		// One still to be loaded runs, or last ran, the earlier build.
		if slices.ContainsFunc(pending, func(p reload.Job) bool { return p.Label == job.Label }) {
			continue
		}
		if err := reload.Started(ctx, job.Label, startLimit); err != nil {
			return err
		}
	}
	return nil
}

// checkSettings is the smoke check's run of the newly installed build.
func checkSettings(out io.Writer) error {
	if _, err := settings.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_, err := io.WriteString(out, "settings: read\n")
	return err
}
