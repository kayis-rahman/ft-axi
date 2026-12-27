package cachetrim

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

func (c Cache) docker(args ...string) (string, error) {
	if c.Docker != nil {
		return c.Docker(args...)
	}
	out, err := exec.Command("docker", args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", fmt.Errorf("docker %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}

// measureDocker reads the build cache's size from the daemon. A computer
// without Docker has no such cache.
func measureDocker(c Cache) (int64, bool, error) {
	out, err := c.docker("system", "df", "--format", "{{.Type}}\t{{.Size}}")
	if errors.Is(err, exec.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, true, err
	}
	for _, line := range strings.Split(out, "\n") {
		if kind, size, ok := strings.Cut(line, "\t"); ok && kind == "Build Cache" {
			n, err := dockerSize(size)
			return n, true, err
		}
	}
	return 0, true, errors.New("docker system df listed no build cache")
}

// dockerSize reads a size as docker prints it, in powers of 1000.
func dockerSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	for _, u := range []struct {
		suffix string
		factor float64
	}{{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"kB", 1e3}, {"B", 1}} {
		if number, ok := strings.CutSuffix(s, u.suffix); ok {
			f, err := strconv.ParseFloat(number, 64)
			if err != nil {
				break
			}
			return int64(f * u.factor), nil
		}
	}
	return 0, fmt.Errorf("unreadable docker size %q", s)
}

// trimDocker prunes the build cache down to the trim level. --all lets the
// internal build images count too, so the cap holds.
func trimDocker(c Cache, opt Options, r Result) Result {
	if opt.DryRun {
		r.Freed = r.Before - c.Trim
		r.After = c.Trim
		r.Deleted = 1
		r.WouldTrimNow = true
		return r
	}
	if _, err := c.docker("builder", "prune", "--all", "--force", "--max-used-space", strconv.FormatInt(c.Trim, 10)); err != nil {
		r.Error = fmt.Sprintf("%s: %v", c.Name, err)
		return r
	}
	after, _, err := measureDocker(c)
	if err != nil {
		r.Error = fmt.Sprintf("%s: %v", c.Name, err)
		return r
	}
	r.After = after
	r.Freed = r.Before - after
	if r.Freed > 0 {
		r.Deleted = 1
	}
	return r
}
