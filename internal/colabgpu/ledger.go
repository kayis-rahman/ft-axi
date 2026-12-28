package colabgpu

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// TestRate is what a standard runtime without a GPU costs in compute units an
// hour, read from `colab usage` with one such runtime up on 2026-12-28.
const TestRate = 0.08

// Colab ends a runtime by itself within a day, so one this Mac never saw stop
// is not counted for longer.
const ledgerLongest = 24 * time.Hour

// rental is one test runtime's time, the basis of the monthly cap. `colab usage`
// cannot serve: its balance also pays for GPU jobs.
type rental struct {
	Name    string    `json:"name"`
	Account string    `json:"account"`
	Owner   string    `json:"owner"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end,omitzero"`
}

// book changes the ledger under its lock and returns it.
func (t *Tool) book(change func([]rental) []rental) ([]rental, error) {
	path := t.Ledger
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	var all []rental
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		// An unreadable ledger must not read as nothing spent.
		if err := json.Unmarshal(raw, &all); err != nil {
			return nil, fmt.Errorf("the units ledger %s is not readable: %w", path, err)
		}
	}
	if change == nil {
		return all, nil
	}
	all = change(all)
	all = slices.DeleteFunc(all, func(r rental) bool { return time.Since(r.Start) > 62*24*time.Hour })
	raw, err = json.Marshal(all)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path+".new", raw, 0o600); err != nil {
		return nil, err
	}
	return all, os.Rename(path+".new", path)
}

// closeRentals ends the open rentals that ended says are over.
func (t *Tool) closeRentals(ended func(rental) bool) error {
	_, err := t.book(func(all []rental) []rental {
		for i, r := range all {
			if r.End.IsZero() && ended(r) {
				all[i].End = time.Now()
			}
		}
		return all
	})
	return err
}

// monthUnits is what the test runtimes cost in now's calendar month.
func monthUnits(all []rental, now time.Time) float64 {
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	var spent time.Duration
	for _, r := range all {
		end := r.End
		if end.IsZero() {
			end = now
			if last := r.Start.Add(ledgerLongest); end.After(last) {
				end = last
			}
		}
		start := r.Start
		if start.Before(from) {
			start = from
		}
		if d := end.Sub(start); d > 0 {
			spent += d
		}
	}
	return spent.Hours() * TestRate
}
