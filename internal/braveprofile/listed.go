package braveprofile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// ListedTabs counts the listed tabs of each profile. It only reads the list:
// unlike a Keeper call it takes no lock and closes nothing.
func ListedTabs() (map[string]int, error) {
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "tabs.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l tabList
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, t := range l.Tabs {
		count[t.Profile]++
	}
	return count, nil
}
