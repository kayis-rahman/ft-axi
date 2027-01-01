package simlease

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/kayis-rahman/ft-axi/internal/axi"
)

// A computer's heavy-run line starts one run when it has room for it. The lease
// is taken inside the line: a run that waits in the line holds no lease, and
// a run asked for inside an admitted one rides it without waiting. A lease held
// outside any admitted run must therefore never wait in the line, since the run
// the line has room for may be waiting for that lease.
const (
	LineProgram = "infinitary-load-axi"
	// HoldEnv is set by the line in the environment of a run it has admitted.
	HoldEnv = "INFINITARY_LOAD_HOLD"
)

// waitsInLine reports whether these words, the line program's own, ask for a turn.
func waitsInLine(args []string) bool { return len(args) > 0 && args[0] == "run" }

func refused() error {
	return axi.Usagef("%s run would wait in line while fm-sim run holds the simulator", LineProgram).
		With("Give the ask to fm-sim, which joins the line once the simulator is free: `fm-sim run --processors <n> --memory-mib <n> -- <command>`")
}

// standIn returns a folder to put first on the command's PATH, holding a link
// named after the line program that leads back to Self, so that a script which
// asks the line is refused too.
func (l Lease) standIn() (string, error) {
	dir := filepath.Join(l.Dir, "refuse")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Renamed into place, so a run never finds the link missing while another
	// replaces it. Only the lease's holder writes it.
	next := filepath.Join(dir, "next")
	if err := removeIfExists(next); err != nil {
		return "", err
	}
	if err := os.Symlink(l.Self, next); err != nil {
		return "", err
	}
	return dir, os.Rename(next, filepath.Join(dir, LineProgram))
}

// StandIn is what the stand-in link does, self being the file it leads to. It
// refuses to wait in line and hands every other call to the real program, the
// first one on PATH that is not this one.
func StandIn(self string, args []string) error {
	if waitsInLine(args) {
		return refused()
	}
	me, err := os.Stat(self)
	if err != nil {
		return err
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		path := filepath.Join(dir, LineProgram)
		found, err := os.Stat(path)
		if err != nil || os.SameFile(me, found) || found.Mode()&0o111 == 0 {
			continue
		}
		return syscall.Exec(path, append([]string{LineProgram}, args...), os.Environ())
	}
	return axi.Usagef("no %s on PATH besides fm-sim's stand-in", LineProgram)
}
