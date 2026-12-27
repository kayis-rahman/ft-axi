// Package flowcredits keeps the last Google Flow credit balance seen for each
// account, in one file on this Mac, as a person or a crew passed it in.
//
// The file is read outside this program, so its shape is a contract:
//
//	{"accounts":{"<account>":{"daily":50,"monthly":980,"billingDay":14,"seen":"<RFC 3339>"}}}
package flowcredits

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Reading is one account's balance as it was seen.
type Reading struct {
	Daily   int `json:"daily"`
	Monthly int `json:"monthly"`
	// BillingDay is the day of the month the monthly credits return.
	BillingDay int       `json:"billingDay"`
	Seen       time.Time `json:"seen"`
}

type state struct {
	Accounts map[string]Reading `json:"accounts"`
}

// ErrNoBillingDay is a first reading of an account that names no billing day.
var ErrNoBillingDay = errors.New("no billing day is recorded for this account yet")

// Path is the state file.
func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "ft-axi", "flow-credits.json"), nil
}

// Read is every account's reading; none when nothing was recorded.
func Read() (map[string]Reading, error) {
	path, err := Path()
	if err != nil {
		return nil, err
	}
	s, err := load(path)
	return s.Accounts, err
}

func load(path string) (state, error) {
	s := state{Accounts: map[string]Reading{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if s.Accounts == nil {
		s.Accounts = map[string]Reading{}
	}
	return s, nil
}

// Record keeps r as the account's reading and returns what is kept now. A zero
// BillingDay keeps the one already recorded. A reading seen before the kept one
// changes nothing and returns the kept one with recorded false.
func Record(account string, r Reading) (kept Reading, recorded bool, err error) {
	path, err := Path()
	if err != nil {
		return r, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return r, false, err
	}
	// Several crews may record at once, and each rewrites the whole file.
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return r, false, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return r, false, err
	}
	s, err := load(path)
	if err != nil {
		return r, false, err
	}
	old, known := s.Accounts[account]
	if known && r.Seen.Before(old.Seen) {
		return old, false, nil
	}
	if r.BillingDay == 0 {
		if !known {
			return r, false, ErrNoBillingDay
		}
		r.BillingDay = old.BillingDay
	}
	s.Accounts[account] = r
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return r, false, err
	}
	// Renamed into place, so a reader never sees half a file.
	if err := os.WriteFile(path+".new", append(data, '\n'), 0o600); err != nil {
		return r, false, err
	}
	return r, true, os.Rename(path+".new", path)
}
