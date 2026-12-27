package colabgpu

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Each account has its own lane: the runtime locks and stamps and, for account 2,
// its own session list and sign-in. Account 1 keeps the state directory's top
// level and the colab CLI's own sign-in.

var errBusy = errors.New("another fm-colab-gpu job is running on it")

// accounts returns a Tool for each account this one may use, account 1 first.
func (t *Tool) accounts() ([]*Tool, error) {
	if t.credentials != "" { // already one account's lane
		return []*Tool{t}, nil
	}
	first := *t
	first.Account = "1"
	if t.Account == "1" {
		return []*Tool{&first}, nil
	}
	if t.Account != "" && t.Account != "2" {
		return nil, fmt.Errorf("--account %s: use 1 or 2", t.Account)
	}
	signedIn, err := keepPrivate(t.SignIn2)
	if err != nil {
		return nil, err
	}
	if !signedIn {
		if t.Account == "2" {
			return nil, fmt.Errorf("account 2 is not signed in: no %s (docs/colab-gpu.md)", t.SignIn2)
		}
		return []*Tool{&first}, nil
	}
	second := *t
	second.Account = "2"
	second.credentials = t.SignIn2
	second.StateDir = filepath.Join(t.StateDir, "account2")
	if t.Account == "2" {
		return []*Tool{&second}, nil
	}
	return []*Tool{&first, &second}, nil
}

// keepPrivate reports whether the sign-in file is there, and takes away any
// access others have to it.
func keepPrivate(path string) (bool, error) {
	if path == "" {
		return false, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return false, fmt.Errorf("make the account 2 sign-in private: %w", err)
		}
	}
	return true, nil
}

// cli is the colab CLI's arguments and environment for this account.
func (t *Tool) cli(args []string) ([]string, []string) {
	if t.credentials == "" {
		return args, nil
	}
	// The CLI prunes sessions its account does not list, so each needs its own list.
	own := []string{"--auth", "adc", "--config", filepath.Join(t.StateDir, "sessions.json")}
	return append(own, args...), append(os.Environ(), "GOOGLE_APPLICATION_CREDENTIALS="+t.credentials)
}
