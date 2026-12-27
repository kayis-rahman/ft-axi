// Package invocation says how this program was started and how to start it
// again as the tool it is running as, for the launch agents, task-close stops
// and detached processes that outlive the command that made them.
package invocation

import (
	"os"
	"path/filepath"
	"strings"
)

// Program is the file every old tool name links to.
const Program = "ft-axi"

var (
	byOldName bool
	area      []string
)

// Set records how this run was started: by an old tool name, or as
// ft-axi followed by the area words. The words are needed for an old name too,
// where the system reports the file a link points to instead of the link.
func Set(oldName bool, words []string) { byOldName, area = oldName, words }

// ByOldName reports whether this run was started by a tool's old name.
func ByOldName() bool { return byOldName }

// Name is what the person typed to reach this tool, for help and hints. old is
// the tool's old name.
func Name(old string) string {
	if byOldName || len(area) == 0 {
		return old
	}
	return Program + " " + strings.Join(area, " ")
}

// Command returns the running executable and the words that go before a tool's
// own arguments.
func Command() (exe string, words []string, err error) {
	exe, err = os.Executable()
	if err != nil {
		return "", nil, err
	}
	if byOldName && filepath.Base(exe) != Program {
		return exe, nil, nil
	}
	return exe, area, nil
}
