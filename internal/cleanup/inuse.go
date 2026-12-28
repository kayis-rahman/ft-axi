package cleanup

import (
	"fmt"
	"os"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/linefree"
)

// Use is one reading of what programs are doing: the files and folders they
// have open, work in or run from, the disk images attached from a file, and
// their command lines.
type Use struct {
	paths    []string
	commands []string
}

// ReadUse reads this computer. Any part that cannot be read is an error:
// deleting on half a reading could take a folder from a running program.
func ReadUse() (Use, error) {
	var u Use
	open, err := linefree.ReadOpenFiles(linefree.RunSlow, os.Getuid())
	if err != nil {
		return u, err
	}
	// The listing always holds this command itself, so an empty one is a failed reading.
	if len(open) == 0 {
		return u, fmt.Errorf("lsof listed nothing")
	}
	for _, line := range strings.Split(string(open), "\n") {
		if strings.HasPrefix(line, "n/") {
			u.paths = append(u.paths, line[1:])
		}
	}
	// A program can be about to use a folder it names and holds nothing in yet,
	// such as a script between two build steps.
	ps, err := linefree.RunSlow("/bin/ps", "-axww", "-o", "command=")
	if err != nil {
		return u, err
	}
	u.commands = strings.Split(string(ps), "\n")
	images, err := attachedImages()
	if err != nil {
		return u, err
	}
	u.paths = append(u.paths, images...)
	return u, nil
}

// Holds reports whether any program uses folder or something inside it.
func (u Use) Holds(folder string) bool {
	below := folder + "/"
	for _, p := range u.paths {
		if p == folder || strings.HasPrefix(p, below) {
			return true
		}
	}
	for _, c := range u.commands {
		for rest := c; ; {
			i := strings.Index(rest, folder)
			if i < 0 {
				break
			}
			rest = rest[i+len(folder):]
			// Only the whole name: a folder "ab" is not named by ".../abc".
			if rest == "" || strings.ContainsRune("/ \"':;,=", rune(rest[0])) {
				return true
			}
		}
	}
	return false
}
