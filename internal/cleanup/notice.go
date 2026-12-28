package cleanup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/cachetrim"
)

// repeatAfter spaces the notices about a drive that stays under the floor with
// nothing left to delete.
const repeatAfter = 24 * time.Hour

// keptNotices bounds the file; an unread notice older than these is dropped.
const keptNotices = 20

// Notice is one low-space run for the owner to be told of.
type Notice struct {
	Time time.Time `json:"time"`
	Text string    `json:"text"`
	Told bool      `json:"told,omitempty"`
}

// NoticeFile is where a Mac keeps the low-space notices.
func NoticeFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "ft-axi", "low-space.json"), nil
}

func readNotices(file string) ([]Notice, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Notice
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return list, nil
}

func saveNotices(file string, list []Notice) error {
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	// Renamed into place, so a run killed part way leaves the earlier list.
	if err := os.WriteFile(file+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// Record saves a notice for a run that deleted early, or could not get back
// above the floor, and returns its words. It returns "" when there is nothing
// new to say.
func Record(file string, r Report, floor int64, now time.Time) (string, error) {
	if !r.Low {
		return "", nil
	}
	var early int
	var freed int64
	for _, it := range r.Removed {
		if it.Why == LowSpace {
			early++
			freed += it.Size
		}
	}
	list, err := readNotices(file)
	if err != nil {
		return "", err
	}
	if early == 0 && (!r.Short || len(list) > 0 && now.Sub(list[len(list)-1].Time) < repeatAfter) {
		return "", nil
	}
	text := "Low disk space."
	if early > 0 {
		text = fmt.Sprintf("Low disk space: deleted %d build folders or caches early (%s).", early, cachetrim.Human(freed))
	}
	text += " " + cachetrim.Human(r.Free) + " free now."
	if r.Short {
		text += fmt.Sprintf(" Still under the %s floor, and nothing more is safe to delete.", cachetrim.Human(floor))
	}
	list = append(list, Notice{Time: now, Text: text})
	return text, saveNotices(file, list[max(0, len(list)-keptNotices):])
}

// Untold returns the notices not yet returned by an earlier call, and marks
// them returned.
func Untold(file string) ([]Notice, error) {
	list, err := readNotices(file)
	if err != nil {
		return nil, err
	}
	var untold []Notice
	for i := range list {
		if !list[i].Told {
			untold = append(untold, list[i])
			list[i].Told = true
		}
	}
	if len(untold) == 0 {
		return nil, nil
	}
	return untold, saveNotices(file, list)
}
