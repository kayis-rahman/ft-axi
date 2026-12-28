package fmbraveprofile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// The task-close stop may run with a PATH that lacks /usr/sbin.
const lsof = "/usr/sbin/lsof"

func keeper(warn io.Writer) *braveprofile.Keeper {
	return &braveprofile.Keeper{
		Register:     registerStop,
		RegisterHide: registerHide,
		Clients:      clients,
		EndDriver:    closeDriver,
		Warn:         func(s string) { fmt.Fprintln(warn, "warning:", s) },
	}
}

func hideAtEndCommand(profile, owner string) (string, error) {
	return ownCommand("hide " + shellQuote(profile) + " --task-end --owner " + shellQuote(owner))
}

func registerHide(ctx context.Context, profile, owner string) error {
	cmd, err := hideAtEndCommand(profile, owner)
	if err != nil {
		return fmt.Errorf("task-close stop not registered: %w", err)
	}
	return addStop(ctx, "hide the "+profile+" browser shown for "+owner, cmd,
		"hide it yourself when you are done with: "+cmd)
}

// driverSessions maps the pid of each agent-browser helper to its session,
// which is named after the task that runs it.
func driverSessions() map[int]string {
	dir := os.Getenv("AGENT_BROWSER_SOCKET_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		dir = filepath.Join(home, ".agent-browser")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.pid"))
	m := map[int]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			m[pid] = strings.TrimSuffix(filepath.Base(f), ".pid")
		}
	}
	return m
}

// clients names the programs attached to the debugging port, apart from this
// one and the owner's own driver helper.
func clients(ctx context.Context, port int, owner string) ([]string, error) {
	cmd := exec.CommandContext(ctx, lsof, "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:ESTABLISHED", "-Fpcn")
	out, err := cmd.Output()
	var exit *exec.ExitError
	// lsof exits 1 when nothing matches.
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(out) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", lsof, err)
	}
	sessions := driverSessions()
	remote := ":" + strconv.Itoa(port)
	var pid int
	var command string
	var found []string
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
		case 'c':
			command = line[1:]
		case 'n':
			// Only the connecting end; Brave's own end names the port first.
			_, to, ok := strings.Cut(line[1:], "->")
			if !ok || !strings.HasSuffix(to, remote) || pid == os.Getpid() {
				continue
			}
			who := fmt.Sprintf("%s (pid %d) is connected", command, pid)
			if s, ok := sessions[pid]; ok {
				if s == owner {
					continue
				}
				who = fmt.Sprintf("%s's agent-browser helper is connected, idle or not", s)
			}
			if !slices.Contains(found, who) {
				found = append(found, who)
			}
		}
	}
	return found, nil
}

// switchWindow runs show or hide.
func switchWindow(ctx context.Context, call *axi.Call, out, warn io.Writer) error {
	verb, name, owner := call.Command.Name, call.Args[0], call.String("owner")
	if err := known(name); err != nil {
		return err
	}
	if owner == "" {
		return axi.Usagef("--owner is required for `%s %s`", Spec.Name(), verb).With("pass your task key: --owner <key>")
	}
	k := keeper(warn)
	var res *braveprofile.Switched
	var err error
	// Only hide has the flag.
	atEnd := verb == "hide" && call.Bool("task-end")
	switch {
	case verb == "show":
		res, err = k.Show(ctx, name, owner, call.Bool("interrupt"))
	case atEnd:
		res, err = k.HideAtEnd(ctx, name, owner)
	default:
		res, err = k.Hide(ctx, name, owner, call.Bool("interrupt"))
	}
	var busy *braveprofile.BusyError
	if errors.As(err, &busy) {
		if atEnd {
			return &axi.Error{Code: 1, Message: busy.Error(), Help: []string{
				"it stays a window and is hidden when a later `tab close-all` finds it free"}}
		}
		return &axi.Error{Code: 1, Message: busy.Error(), Help: []string{
			"tell the person who asked who is using it; run again with --interrupt only after they say to"}}
	}
	if err != nil {
		return err
	}
	var d toon.Doc
	d.Field("profile", name)
	if res == nil {
		d.Field("window", "unchanged: this owner has no window to hide")
		fmt.Fprint(out, d.String())
		return nil
	}
	if res.Warning != "" {
		fmt.Fprintln(warn, "warning:", res.Warning)
	}
	mode := "hidden"
	if res.Window {
		mode = "window"
	}
	d.Field("window", mode)
	d.Field("url", res.URL)
	if res.Restarted {
		d.Field("pages", fmt.Sprintf("%d came back, %d opened again", res.Returned, res.Opened))
		if len(res.Reopened) > 0 {
			var rows [][]any
			for _, u := range res.Reopened {
				rows = append(rows, []any{u})
			}
			d.Table("opened_again", "none", []string{"url"}, rows)
		}
		d.List("help", "Tab ids changed and drivers were cut off: run `"+Spec.Name()+" tab list --owner "+owner+"` and attach again")
	}
	fmt.Fprint(out, d.String())
	return nil
}
