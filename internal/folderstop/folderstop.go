// Package folderstop ends the programs still running from a task's build folder.
// The app's task close only looks under the working copy and temporary folder,
// and a detached server or browser helper is not reached by its shell's kill.
package folderstop

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/linefree"
)

const grace = 5 * time.Second

// appFolders hold installed apps, which tasks and the person at the Mac share.
var appFolders = []string{"/Applications/", "/System/"}

// Check refuses a folder outside one task's own build folder. BuildCache/home
// holds the shared caches, which live programs of every task run from.
func Check(folder string) (string, error) {
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("%s is not an absolute path", folder)
	}
	folder = filepath.Clean(folder)
	// lsof names real paths. A folder that is already gone keeps the given one.
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		folder = real
	}
	parts := strings.Split(folder, string(filepath.Separator))
	i := slices.Index(parts, "BuildCache")
	if i < 0 || i+1 >= len(parts) || strings.EqualFold(parts[i+1], "home") {
		return "", fmt.Errorf("%s is not a task's folder under BuildCache", folder)
	}
	return folder, nil
}

// Report is what Stop found in a folder and did about it.
type Report struct {
	Folder string
	Found  []linefree.Proc // to end, or ended
	Left   []linefree.Proc // installed apps that only hold a file open there
	Ended  int
}

// Stop ends every program that works in folder, runs from it or holds a file
// open in it, and their children. An installed app that only holds a file open
// there is named and left: it may be a shared browser or a player someone is
// using. With dryRun it only lists. It reports names and never arguments, which
// can hold a key.
func Stop(folder string, dryRun bool) (Report, error) {
	folder, err := Check(folder)
	if err != nil {
		return Report{}, err
	}
	r := Report{Folder: folder}
	r.Found, r.Left, err = holders(folder)
	if err != nil || dryRun || len(r.Found) == 0 {
		return r, err
	}
	signal(r.Found, syscall.SIGTERM)
	alive := wait(r.Found, grace)
	signal(alive, syscall.SIGKILL)
	alive = wait(alive, grace)
	r.Ended = len(r.Found) - len(alive)
	if len(alive) > 0 {
		return r, fmt.Errorf("%d program(s) still run from %s", len(alive), folder)
	}
	return r, nil
}

type use struct {
	exe          string
	works, holds bool
}

func inside(folder, name string) bool {
	return name == folder || strings.HasPrefix(name, folder+string(filepath.Separator))
}

// openFiles reads `lsof -Fpfn` output: a p line starts a program, then each
// file is an f line naming how it is used and an n line naming it.
func openFiles(listing []byte, folder string) (map[int]use, error) {
	uses := map[int]use{}
	pid, fd := 0, ""
	lines := bufio.NewScanner(bytes.NewReader(listing))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		line := lines.Text()
		if line == "" {
			continue
		}
		switch val := line[1:]; line[0] {
		case 'p':
			n, err := strconv.Atoi(val)
			if err != nil {
				return nil, fmt.Errorf("process line %q is not a number", line)
			}
			pid, fd = n, ""
		case 'f':
			fd = val
		case 'n':
			u := uses[pid]
			// lsof lists a program's executable before the other files it maps.
			if fd == "txt" && u.exe == "" {
				u.exe = val
			}
			if inside(folder, val) {
				u.holds = true
				u.works = u.works || fd == "cwd" || val == u.exe
			}
			uses[pid] = u
		}
	}
	return uses, lines.Err()
}

// holders splits the programs using folder into those to end, with their
// children, and the installed apps to leave.
func holders(folder string) (found, left []linefree.Proc, err error) {
	table, err := processes()
	if err != nil {
		return nil, nil, err
	}
	listing, err := linefree.ReadOpenFiles(linefree.RunOS, os.Getuid())
	if err != nil {
		return nil, nil, err
	}
	// The listing always holds this command itself, so an empty one is a failed reading.
	if len(listing) == 0 {
		return nil, nil, fmt.Errorf("lsof listed nothing")
	}
	uses, err := openFiles(listing, folder)
	if err != nil {
		return nil, nil, fmt.Errorf("lsof: %w", err)
	}
	held := map[int]bool{}
	for pid, u := range uses {
		app := slices.ContainsFunc(appFolders, func(dir string) bool { return strings.HasPrefix(u.exe, dir) })
		held[pid] = u.works || u.holds && !app
	}

	// This command and the shell that runs it may sit in the folder themselves.
	spared := map[int]bool{}
	for p := os.Getpid(); p > 1 && !spared[p]; p = table[p].PPID {
		spared[p] = true
	}
next:
	for _, p := range table {
		for up, depth := p.PID, 0; up > 1 && !spared[up] && depth < 64; up, depth = table[up].PPID, depth+1 {
			if held[up] {
				found = append(found, p)
				continue next
			}
		}
		if uses[p.PID].holds && !spared[p.PID] {
			left = append(left, p)
		}
	}
	byPID := func(a, b linefree.Proc) int { return a.PID - b.PID }
	slices.SortFunc(found, byPID)
	slices.SortFunc(left, byPID)
	return found, left, nil
}

func processes() (map[int]linefree.Proc, error) {
	list, err := linefree.ReadProcs(linefree.RunOS)
	if err != nil {
		return nil, err
	}
	table := make(map[int]linefree.Proc, len(list))
	for _, p := range list {
		table[p.PID] = p
	}
	return table, nil
}

// running keeps the programs whose number still names the same start, so a
// number the system gave a new program is never signalled.
func running(list []linefree.Proc) []linefree.Proc {
	table, err := processes()
	if err != nil {
		return list
	}
	var alive []linefree.Proc
	for _, p := range list {
		// A zombie has already exited and only waits for its parent to read it.
		if now, ok := table[p.PID]; ok && now.Started == p.Started && now.Name != "<defunct>" && !zombie(p.PID) {
			alive = append(alive, p)
		}
	}
	return alive
}

func zombie(pid int) bool {
	out, err := linefree.RunOS("/bin/ps", "-o", "state=", "-p", strconv.Itoa(pid))
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

func signal(list []linefree.Proc, sig syscall.Signal) {
	for _, p := range running(list) {
		// A program that exited since the listing answers ESRCH; wait reports the rest.
		_ = syscall.Kill(p.PID, sig)
	}
}

func wait(list []linefree.Proc, limit time.Duration) []linefree.Proc {
	for end := time.Now().Add(limit); ; time.Sleep(100 * time.Millisecond) {
		if list = running(list); len(list) == 0 || time.Now().After(end) {
			return list
		}
	}
}
