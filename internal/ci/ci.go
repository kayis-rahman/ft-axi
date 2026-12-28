// Package ci reads where pull request checks wait and ran, why, what they
// printed when they failed, and how much free CI quota is left. It reads
// through the gh and circleci sign-ins and never handles a token. The one thing
// it asks a provider to make is a CircleCI usage export, which holds the
// account's own usage.
package ci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	commandTimeout = time.Minute
	// parallel bounds the reads in flight, so a long repository list does not
	// trip GitHub's limit on requests at once.
	parallel = 8
)

// Client is how the package reaches the outside. New gives the real one.
type Client struct {
	// Run runs a command and returns what it printed on stdout.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
	// Download gets a presigned address, which needs no credential.
	Download func(ctx context.Context, url string) ([]byte, error)
	Now      func() time.Time
	// Pause waits between two looks at an export that is being built.
	Pause func(ctx context.Context) error
	// State is the folder the CircleCI reading is kept in.
	State string
}

// New reads with the installed gh and circleci.
func New(state string) *Client {
	return &Client{
		Run:      run,
		Download: download,
		Now:      time.Now,
		Pause: func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
				return nil
			}
		},
		State: state,
	}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%s is not installed or not on PATH", name)
		}
		// circleci puts a blank line before what went wrong.
		if first, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); first != "" {
			return nil, fmt.Errorf("%s: %s", name, strings.TrimPrefix(first, name+": "))
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("the download address is not https")
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("the download address is not usable")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// The error quotes the address, whose signature lets anyone read the file.
		return nil, errors.New("the download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the download answered %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

// github decodes one GitHub REST read.
func (c *Client) github(ctx context.Context, path string, into any) error {
	raw, err := c.Run(ctx, "gh", "api", path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("gh output for %s: %w", path, err)
	}
	return nil
}

// circle decodes one CircleCI REST read.
func (c *Client) circle(ctx context.Context, path string, into any, extra ...string) error {
	raw, err := c.Run(ctx, "circleci", append([]string{"api", path}, extra...)...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("circleci output for %s: %w", path, err)
	}
	return nil
}

// notFound is GitHub's answer for a thing that is not there.
func notFound(err error) bool { return err != nil && strings.Contains(err.Error(), "HTTP 404") }

// Unread is something that could not be read, so that a short answer is never
// taken for an empty one.
type Unread struct{ What, Why string }

// each runs do for every index, a few at a time.
func each(n int, do func(i int)) {
	room := make(chan struct{}, parallel)
	for i := range n {
		room <- struct{}{}
		go func() {
			defer func() { <-room }()
			do(i)
		}()
	}
	for range parallel {
		room <- struct{}{}
	}
}
