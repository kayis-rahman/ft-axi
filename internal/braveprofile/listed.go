package braveprofile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// readList reads the tab list without the lock. A Keeper call replaces the file
// whole, so a reader never sees half of one.
func readList() (*tabList, error) {
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "tabs.json")
	l := &tabList{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

// ListedTabs counts the listed tabs of each profile. It only reads the list:
// unlike a Keeper call it takes no lock and closes nothing.
func ListedTabs() (map[string]int, error) {
	l, err := readList()
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, t := range l.Tabs {
		count[t.Profile]++
	}
	return count, nil
}
