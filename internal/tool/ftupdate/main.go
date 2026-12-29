// Package ftupdate is `ft-axi timer update`, the launch job that installs newly
// merged ft-axi from a kept checkout while the Mac is idle. It installs only
// through the signed `ft-axi install`: it never makes a certificate, installs
// ad hoc or replaces a build that main does not hold.
package ftupdate

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/cijob"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/launchd"
	"github.com/kayis-rahman/ft-axi/internal/reload"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftinstall"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	label    = "com.fleet-tools.update-timer"
	logName  = "ft-axi-update"
	interval = 600
	// A build that failed is tried again only this much later, so that a cause
	// that needs a person, such as a keychain window, is not raised all day.
	retryAfter = 24 * time.Hour
	// A Mac busy this long may never be idle, so its owner is told.
	tellWaitingAfter = 24 * time.Hour
	// A launch job's PATH holds neither Go nor Homebrew.
	toolFolders = "/opt/homebrew/bin:/usr/local/bin:/usr/local/go/bin"
)

// Spec is the command's help and the flags it takes. It has no old name.
var Spec = axi.Tool{
	Description: "Install newly merged ft-axi by itself: every ten minutes, when this computer is idle, bring a kept checkout up to the project's main and run the signed `ft-axi install` there.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "show the checkout the timer installs from and what it last did"},
		{Name: "tick", Summary: "install main if it is newer than the installed build and the Mac is idle (used by the launch job)",
			Flags: []axi.Flag{
				{Name: "checkout", Value: "<folder>", Def: "", Help: "the kept checkout (default: the one `install` was run in)"},
				{Name: "dry-run", Def: false, Help: "say what would happen and change nothing; only spelled exactly --dry-run"},
			}},
		{Name: "install", Summary: "run inside the kept checkout: load the launch job that runs tick every ten minutes.\nThe installed ft-axi must already be signed"},
		{Name: "uninstall", Summary: "remove the launch job"},
		{Name: "reload", Args: "<label> <plist>", Min: 2, Max: 2, Hidden: true, Summary: "load the update job again once it has exited"},
	},
	Live: Live,
}

// state is what one tick leaves for the next.
type state struct {
	Checkout string    `json:"checkout,omitempty"`
	Said     string    `json:"said,omitempty"`
	Failed   string    `json:"failed,omitempty"`
	FailedAt time.Time `json:"failed_at,omitzero"`
	// Since when a newer build has waited for the Mac to be idle, and whether
	// the owner was told.
	WaitingSince time.Time `json:"waiting_since,omitzero"`
	ToldWaiting  bool      `json:"told_waiting,omitempty"`
}

func stateFile() (string, error) {
	dir, err := reload.StateDir()
	return filepath.Join(dir, "self-update.json"), err
}

func loadState() (state, error) {
	var s state
	file, err := stateFile()
	if err != nil {
		return s, err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s: %w", file, err)
	}
	return s, nil
}

func (s state) save() error {
	file, err := stateFile()
	if err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o600)
}

// Live is what this Mac holds about the timer. It reads nothing elsewhere.
func Live(d *toon.Doc) {
	d.Object("update_timer", func() {
		d.Field("installed", launchd.Installed(label))
		s, err := loadState()
		if err != nil {
			d.Field("state", err.Error())
			return
		}
		if s.Said != "" {
			d.Field("last", s.Said)
		}
	})
}

// What the tests replace: the clock, the process table, the notification, where
// merged main is read from, how long an install may take and how the reload
// helper is started.
var (
	// A keychain window nobody answers would otherwise hold codesign for good.
	installLimit = 10 * time.Minute
	startHelper  = (*exec.Cmd).Start
	now          = time.Now
	read         = readProcesses
	notify       = func(text string) error {
		out, err := exec.Command("/usr/bin/osascript", "-e",
			"on run argv\ndisplay notification (item 1 of argv) with title \"ft-axi update\"\nend run", text).CombinedOutput()
		if err != nil {
			return fmt.Errorf("notification failed: %w: %s", err, out)
		}
		return nil
	}
	// sourceURL is the project's public home, named by its module. Not the
	// checkout's origin: that may need a sign-in a launch job does not have.
	sourceURL = func(dir string) (string, error) {
		mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			return "", err
		}
		line, _, _ := strings.Cut(string(mod), "\n")
		module, ok := strings.CutPrefix(line, "module ")
		if !ok {
			return "", errors.New("go.mod names no module")
		}
		return "https://" + strings.TrimSpace(module), nil
	}
)

// Main runs the command on the words after `timer update`; names are the old
// tool names to link to the installed program.
func Main(args, names []string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, args, names, os.Stdout)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args, names []string, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	var err error
	switch call.Command.Name {
	case "plan":
		err = plan(out)
	case "tick":
		dryRun := call.Bool("dry-run")
		// The flag parser also takes -dry-run and --dry-run=true. A near miss
		// must not install.
		if dryRun != slices.Contains(args, "--dry-run") || call.Given("dry-run") != dryRun {
			return axi.Fail(out, axi.Usagef("--dry-run is spelled exactly").With("Run `"+Spec.Name()+" tick --dry-run`"))
		}
		// The launch job logs a failure in this form.
		if err = tick(ctx, call.String("checkout"), names, dryRun, out); err != nil {
			fmt.Fprintln(out, now().Format(time.RFC3339), "error:", err)
			return 1
		}
	case "install":
		err = install(ctx, out)
	case "uninstall":
		err = launchd.UninstallCommand(out, label)
	case "reload":
		err = reloadSelf(ctx, reload.Job{Label: call.Args[0], Plist: call.Args[1]})
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

func plan(out io.Writer) error {
	s, err := loadState()
	if err != nil {
		return err
	}
	program, err := ftinstall.Path()
	if err != nil {
		return err
	}
	pending, err := reload.Pending()
	if err != nil {
		return err
	}
	var d toon.Doc
	d.Field("timer_installed", launchd.Installed(label))
	d.Field("every", "10 minutes")
	d.Field("checkout", axi.Tilde(s.Checkout))
	revision, _ := build(program)
	d.Field("installed_build", short(revision))
	d.Field("last", s.Said)
	var labels []string
	for _, job := range pending {
		labels = append(labels, job.Label)
	}
	if len(labels) > 0 {
		d.List("reload_later", labels...)
	}
	_, err = io.WriteString(out, d.String())
	return err
}

func install(ctx context.Context, out io.Writer) error {
	dir, err := ftinstall.Checkout()
	if err != nil {
		return err
	}
	// A task's worktree is deleted when the task closes; its .git is a file.
	if info, err := os.Stat(filepath.Join(dir, ".git")); err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a kept checkout with its own .git folder; run this in one", dir)
	}
	program, err := ftinstall.Path()
	if err != nil {
		return err
	}
	if signed, err := ftinstall.Signed(ctx, program); err != nil || !signed {
		return (&axi.Error{Code: 1, Message: axi.Tilde(program) + " is not a signed install; nothing loaded"}).
			With("run `ft-axi install` here first (docs/install.md)")
	}
	if err := (state{Checkout: dir}).save(); err != nil {
		return err
	}
	_, logp := launchd.Paths(logName)
	file, err := launchd.InstallWords(label, logp, interval,
		[]string{program, "timer", "update", "tick", "--checkout", dir})
	if err != nil {
		return err
	}
	var d toon.Doc
	d.Field("timer", "installed "+file)
	d.Field("checkout", axi.Tilde(dir))
	_, err = io.WriteString(out, d.String())
	return err
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	// No credential helper and no terminal prompt: the job reads a public
	// repository and must never reach for the keychain.
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "credential.helper="}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// build is the commit program was built from and whether it held changes of
// its own, or "" when it does not say.
func build(program string) (revision string, modified bool) {
	info, err := buildinfo.ReadFile(program)
	if err != nil {
		return "", false
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	return revision, modified
}

func short(revision string) string { return revision[:min(7, len(revision))] }

// hold is why nothing may be installed until a person changes something.
type hold string

func (h hold) Error() string { return "holding: " + string(h) }

// ready says whether the checkout may be installed from, without the network.
func ready(ctx context.Context, dir string) error {
	branch, err := git(ctx, dir, "branch", "--show-current")
	if err != nil {
		return err
	}
	if branch != "main" {
		return hold("the checkout is not on main")
	}
	changed, err := git(ctx, dir, "status", "--porcelain")
	if err != nil {
		return err
	}
	if changed != "" {
		return hold("the checkout has uncommitted or untracked files")
	}
	return nil
}

type process struct {
	pid  int
	path string // the program as it was started
}

type processes struct {
	all      []cijob.Proc
	programs []process
}

func readProcesses(ctx context.Context) (processes, error) {
	all, err := cijob.Read()
	if err != nil {
		return processes{}, err
	}
	// comm is the program alone, so a path with spaces stays whole and a file
	// name among another program's arguments is not taken for a run.
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,comm=").Output()
	if err != nil {
		return processes{}, fmt.Errorf("ps: %w", err)
	}
	return processes{all: all, programs: parsePrograms(string(out))}, nil
}

// parsePrograms reads rows of `ps -o pid=,comm=`: a number, then a path that
// may hold spaces.
func parsePrograms(listing string) []process {
	var programs []process
	for line := range strings.Lines(listing) {
		id, path, _ := strings.Cut(strings.TrimSpace(line), " ")
		if pid, err := strconv.Atoi(id); err == nil {
			programs = append(programs, process{pid, strings.TrimSpace(path)})
		}
	}
	return programs
}

// A chat server stays up until someone stops it, and replacing the program
// leaves a running one as it is, so it must not hold updates back for good.
var chatServer = regexp.MustCompile(`(^|/)(ft-axi colab|fm-colab-gpu) chat (.* )?--?(api|web)([ =]|$)`)

// busy says why this Mac is not idle, or "". Idle means no CI job and no ft-axi
// tool at work: unloading a timer would kill its run. fm-guard is the hook that
// answers in milliseconds before each shell command, and a chat server only
// serves, so neither counts.
func busy(p processes, names []string, self int) string {
	if len(cijob.Jobs(p.all, self)) > 0 {
		return "a CI job is running"
	}
	serving := map[int]bool{}
	for _, proc := range p.all {
		if chatServer.MatchString(proc.Command) {
			serving[proc.PID] = true
		}
	}
	for _, process := range p.programs {
		name := filepath.Base(process.path)
		if process.pid != self && !serving[process.pid] && name != "fm-guard" && (name == invocation.Program || slices.Contains(names, name)) {
			return name + " is running"
		}
	}
	return ""
}

// tick is one run of the job. A dry run takes every step that only reads and
// says what the rest would do.
func tick(ctx context.Context, dir string, names []string, dryRun bool, out io.Writer) error {
	s, err := loadState()
	if err != nil {
		return err
	}
	if dir == "" {
		dir = s.Checkout
	}
	if dir == "" {
		return errors.New("no checkout: run `ft-axi timer update install` inside the kept one")
	}
	if err := os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+toolFolders); err != nil {
		return err
	}
	program, err := ftinstall.Path()
	if err != nil {
		return err
	}
	save := func() error {
		if dryRun {
			return nil
		}
		return s.save()
	}
	tell := func(text string) error {
		if dryRun {
			return nil
		}
		return notify(text)
	}
	// say logs what changed since the last tick, not the same line all day.
	say := func(line string) error {
		if line == s.Said && !dryRun {
			return nil
		}
		s.Said = line
		fmt.Fprintln(out, now().Format(time.RFC3339), line)
		return save()
	}
	// settled ends a wait: nothing newer is waiting for an idle Mac any more.
	settled := func(line string) error {
		s.WaitingSince, s.ToldWaiting = time.Time{}, false
		return errors.Join(say(line), save())
	}
	stop := func(h hold) error {
		if h.Error() == s.Said && !dryRun {
			return nil
		}
		return errors.Join(settled(h.Error()), tell(h.Error()))
	}
	if !dryRun {
		unlock, err := reload.Lock()
		if errors.Is(err, reload.ErrLocked) {
			return say(err.Error())
		}
		if err != nil {
			return err
		}
		defer unlock()
		// Runs on every way out, so that this job's own reload is never left over.
		defer func() {
			if err := spawnReload(out); err != nil {
				fmt.Fprintln(out, now().Format(time.RFC3339), "error:", err)
			}
		}()
		// Agents an earlier install had to leave. One that will not load must not
		// keep newer builds, which may be its fix, from being installed.
		if _, _, err := reload.All(ctx); err != nil {
			fmt.Fprintln(out, now().Format(time.RFC3339), "error:", err)
		}
	}

	if err := ready(ctx, dir); err != nil {
		var h hold
		if errors.As(err, &h) {
			return stop(h)
		}
		return err
	}
	url, err := sourceURL(dir)
	if err != nil {
		return err
	}
	// No ref or FETCH_HEAD is written: a fetch only adds the commits to compare.
	listed, err := git(ctx, dir, "ls-remote", url, "refs/heads/main")
	if err == nil && listed == "" {
		err = errors.New("it has no main branch")
	}
	if err == nil {
		_, err = git(ctx, dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", url, "refs/heads/main")
	}
	if err != nil {
		return say("cannot read main: " + err.Error())
	}
	merged := strings.Fields(listed)[0]
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", "HEAD", merged); err != nil {
		return stop("the checkout holds commits that main does not")
	}
	revision, modified := build(program)
	if revision == merged && !modified {
		return settled("up to date at " + short(merged))
	}
	// A hand-installed branch build may hold work a person still wants.
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", revision, merged); err != nil || modified {
		return stop("the installed build holds work that main does not; install main by hand once")
	}
	signed, err := ftinstall.Signed(ctx, program)
	if err != nil {
		return err
	}
	if !signed {
		return stop("the installed ft-axi is not signed")
	}
	if s.Failed == merged && now().Sub(s.FailedAt) < retryAfter {
		// The job keeps the reason it already logged; only a dry run has to say why.
		if !dryRun {
			return nil
		}
		return say("not trying " + short(merged) + " again until a day after it failed")
	}
	p, err := read(ctx)
	if err != nil {
		return err
	}
	if why := busy(p, names, os.Getpid()); why != "" {
		if s.WaitingSince.IsZero() {
			s.WaitingSince = now()
		}
		prefix := "waiting to install "
		if dryRun {
			prefix = "would wait to install "
		}
		if err := say(prefix + short(merged) + ": " + why); err != nil {
			return err
		}
		if s.ToldWaiting || now().Sub(s.WaitingSince) < tellWaitingAfter {
			return nil
		}
		s.ToldWaiting = true
		return errors.Join(tell("a newer ft-axi has waited a day to install: "+why), save())
	}
	if dryRun {
		return say("would install " + short(merged))
	}
	if _, err := git(ctx, dir, "merge", "--ff-only", "--quiet", merged); err != nil {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, installLimit)
	defer cancel()
	if err := ftinstall.Install(limited, dir, names, out); err != nil {
		s.Failed, s.FailedAt = merged, now()
		text := "installing " + short(merged) + " failed: " + err.Error()
		return errors.Join(err, settled(text), tell(text))
	}
	s.Failed, s.FailedAt = "", time.Time{}
	return settled("installed " + short(merged))
}

// spawnReload starts a helper that loads this job again after it exits, when
// an install has replaced the program it was loaded with. The job cannot do it
// itself: unloading ends its process. The helper has its own session, which
// launchd leaves alone.
func spawnReload(out io.Writer) error {
	pending, err := reload.Pending()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(pending, func(j reload.Job) bool { return j.Label == reload.Self() })
	if i < 0 || pending[i].Label != label {
		return nil
	}
	program, err := ftinstall.Path()
	if err != nil {
		return err
	}
	cmd := exec.Command(program, "timer", "update", "reload", pending[i].Label, pending[i].Plist)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if f, ok := out.(*os.File); ok {
		cmd.Stdout, cmd.Stderr = f, f
	}
	return startHelper(cmd)
}

func reloadSelf(ctx context.Context, job reload.Job) error {
	wait, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for reload.Running(wait, job.Label) && wait.Err() == nil {
		select {
		case <-wait.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	// Forgotten first: the job runs as soon as it is loaded, and would start
	// another of these if it still found itself pending.
	if err := reload.Forget(job.Label); err != nil {
		return err
	}
	if err := reload.Again(ctx, job); err != nil {
		return errors.Join(err, reload.Mark([]reload.Job{job}),
			notify("the update timer did not load again; run ft-axi timer update install in the kept checkout"))
	}
	return nil
}
