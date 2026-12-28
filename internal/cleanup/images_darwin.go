package cleanup

import (
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/linefree"
)

// attachedImages lists the files that mounted disk images are read from. The
// helper that holds one can run as another user, which lsof does not show.
func attachedImages() ([]string, error) {
	out, err := linefree.RunSlow("/usr/bin/hdiutil", "info")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if key, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == "image-path" {
			paths = append(paths, strings.TrimSpace(value))
		}
	}
	return paths, nil
}
