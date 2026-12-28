package cleanup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// largeTemps reports each task whose temporary folder holds more than TempWarn.
func (r *run) largeTemps() error {
	tasks, err := os.ReadDir(r.TaskTemps)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var keys map[string]string
	for _, task := range tasks {
		path := filepath.Join(r.TaskTemps, task.Name(), "temp")
		size := diskUse(path)
		if size <= r.TempWarn {
			continue
		}
		if keys == nil && r.TaskKeys != nil {
			if keys, err = r.TaskKeys(); err != nil {
				r.Warnings = append(r.Warnings, "large task folders are named by their id: "+err.Error())
				keys = map[string]string{}
			}
		}
		name := keys[task.Name()]
		if name == "" {
			name = task.Name()
		}
		r.Large = append(r.Large, LargeTemp{Task: name, Path: path, Size: size})
	}
	return nil
}

// diskUse is the space the files under folder take, without following links or
// entering another volume. A sparse file counts only what it holds. A task may
// be writing as this reads, so what cannot be read is left out.
func diskUse(folder string) (n int64) {
	var device uint64
	_ = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if path == folder {
			device = uint64(st.Dev)
		} else if uint64(st.Dev) != device {
			return fs.SkipDir
		}
		if info.Mode().IsRegular() {
			n += st.Blocks * 512
		}
		return nil
	})
	return n
}
