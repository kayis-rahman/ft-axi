// Package ftupdate is `ft-axi timer update`, the launch job that installs newly
// merged ft-axi from a kept checkout while the Mac is idle. It installs only a
// commit whose test check passed, and only through the signed `ft-axi install`:
// it never makes a certificate, installs ad hoc or replaces a build that main
// does not hold. A build that does not start is switched back.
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
	"github.com/kayis-rahman/ft-axi/internal/settings"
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
	Description: "Install newly merged ft-axi by itself: every ten minutes, when this computer is idle and main's test check passed, bring a kept checkout up to it and run the signed `ft-axi install` there. A build that does not start is switched back.",
	Commands: []*axi.Command{
		{Name: "plan", Summary: "show the checkout the timer installs from and what it last did"},
		{Name: "tick", Summary: "install main if it is newer than the installed build, its test check passed and the Mac is idle (used by the launch job)",
			Flags: []axi.Flag{
				{Name: "checkout", Value: "<folder>", Def: "", Help: "the kept checkout (default: the one `install` was run in)"},
				{Name: "dry-run", Def: false, Help: "say what would happen and change nothing; only spelled exactly --dry-run"},
			}},
		{Name: "install", Summary: "run inside the kept checkout: load the launch job that runs tick every ten minutes.\nThe installed ft-axi must already be signed"},
		{Name: "uninstall", Summary: "remove the launch job"},
		{Name: "reload", Args: "<label> <plist>", Min: 2, Max: 2, Hidden: true, Summary: "load the update job again once it has exited"},
		{Name: "smoke", Hidden: true, Summary: "read the settings, as a newly installed build must"},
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
	// Passed is a commit whose check need not be read again. GitHub is not
	// asked before AskAfter, about AskCommit or, when that is "", at all.
	Passed    string    `json:"passed,omitempty"`
	AskCommit string    `json:"ask_commit,omitempty"`
	AskAfter  time.Time `json:"ask_after,omitzero"`
	ToldHeld  string    `json:"told_held,omitempty"`
	// Unchecked is installed or being installed and has not yet been seen to
	// start; Installed has; Rejected did not and is never installed again.
	Unchecked string `json:"unchecked,omitempty"`
	Installed string `json:"installed,omitempty"`
	Rejected  string `json:"rejected,omitempty"`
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
	// How long launchd is watched for a timer it has just loaded.
	startLimit  = 10 * time.Second
	apiURL      = publicAPI
	startHelper = (*exec.Cmd).Start
	now         = time.Now
	read        = readProcesses
	notify      = func(text string) error {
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
		err = reloadSelf(ctx, reload.Job{Label: call.Args[0], Plist: call.Args[1]}, names, out)
	case "smoke":
		err = checkSettings(out)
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
var chatServer = regexp.MustCompile(`(^|/)(ft-axi colab|fm-colab-gpu) chat (.* )?--?(api)([ =]|$)`)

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
	// switchBack keeps a build that did not start from being tried again.
	switchBack := func(commit string, why error) error {
		text := short(commit) + " did not start and was switched back: " + why.Error()
		if err := ftinstall.SwitchBack(ctx, dir, names, out); err != nil {
			// An error after the program is back, as from an agent that still
			// will not load, leaves the earlier build in place.
			if built, _ := build(program); built == commit {
				text = short(commit) + " did not start, and switching back failed: " + err.Error() + "; it failed with: " + why.Error()
			} else {
				text += "; after switching back: " + err.Error()
			}
		}
		s.Rejected, s.Unchecked = commit, ""
		return errors.Join(why, settled(text), tell(text))
	}
	verify := func(commit string, installErr error) error {
		why := installErr
		if why == nil {
			why = smoke(ctx, program)
		}
		// A stopped run says nothing about the build; the next one checks it.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if why != nil {
			return switchBack(commit, why)
		}
		s.Unchecked, s.Installed, s.Checkout = "", commit, dir
		s.Failed, s.FailedAt = "", time.Time{}
		return settled("installed " + short(commit))
	}
	// An install that was cut short left its build unchecked.
	if s.Unchecked != "" && !dryRun {
		if revision == s.Unchecked {
			return verify(revision, nil)
		}
		s.Unchecked = ""
		if err := save(); err != nil {
			return err
		}
	}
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
	// Read by this build first, so that only the new one is blamed later.
	if _, err := settings.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return stop(hold("the settings cannot be read: " + err.Error()))
	}
	if s.Rejected == merged {
		return settled("holding: " + short(merged) + " did not start here; waiting for a newer main")
	}
	if s.Failed == merged && now().Sub(s.FailedAt) < retryAfter {
		// The job keeps the reason it already logged; only a dry run has to say why.
		if !dryRun {
			return nil
		}
		return say("not trying " + short(merged) + " again until a day after it failed")
	}
	// waiting says why merged is not installed yet, and tells the owner once it
	// has been so for a day.
	waiting := func(why string) error {
		if s.WaitingSince.IsZero() {
			s.WaitingSince = now()
		}
		prefix := "waiting to install "
		if dryRun {
			prefix = "would wait to install "
		}
		if err := errors.Join(say(prefix+short(merged)+": "+why), save()); err != nil {
			return err
		}
		if s.ToldWaiting || now().Sub(s.WaitingSince) < tellWaitingAfter {
			return nil
		}
		s.ToldWaiting = true
		return errors.Join(tell("a newer ft-axi has waited a day to install: "+why), save())
	}
	if s.Passed != merged {
		if !dryRun && now().Before(s.AskAfter) && (s.AskCommit == "" || s.AskCommit == merged) {
			return nil
		}
		s.AskCommit, s.AskAfter = "", time.Time{}
		v, err := checked(ctx, dir, url, merged)
		if err != nil {
			var limit rateLimited
			if errors.As(err, &limit) {
				s.AskAfter = limit.reset
			}
			return waiting("its check cannot be read: " + err.Error())
		}
		if v.held {
			s.AskCommit, s.AskAfter = merged, now().Add(askHeldAfter)
			told := s.ToldHeld == merged
			s.ToldHeld = merged
			line := hold(v.why).Error()
			if err := errors.Join(settled(line), save()); err != nil || told {
				return err
			}
			return tell(line)
		}
		if v.why != "" {
			return waiting(v.why)
		}
		s.Passed = merged
		if err := save(); err != nil {
			return err
		}
	}
	p, err := read(ctx)
	if err != nil {
		return err
	}
	if why := busy(p, names, os.Getpid()); why != "" {
		return waiting(why)
	}
	if dryRun {
		return say("would install " + short(merged))
	}
	if _, err := git(ctx, dir, "merge", "--ff-only", "--quiet", merged); err != nil {
		return err
	}
	// Written first: a run killed during the install still checks the build.
	s.Unchecked = merged
	if err := save(); err != nil {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, installLimit)
	defer cancel()
	err = ftinstall.Install(limited, dir, names, out)
	// An install can fail after the program is in place, as when an agent does
	// not load again.
	if built, _ := build(program); err != nil && built != merged {
		s.Unchecked = ""
		s.Failed, s.FailedAt = merged, now()
		text := "installing " + short(merged) + " failed: " + err.Error()
		return errors.Join(err, settled(text), tell(text))
	}
	return verify(merged, err)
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

func reloadSelf(ctx context.Context, job reload.Job, names []string, out io.Writer) error {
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
	err := reload.Again(ctx, job)
	if err == nil {
		err = reload.Started(ctx, job.Label, startLimit)
	}
	if err == nil {
		return nil
	}
	back, backErr := switchSelfBack(ctx, job, names, out)
	if back != "" && backErr == nil {
		return errors.Join(err, notify(back+" did not start the update timer and was switched back"))
	}
	return errors.Join(err, backErr, reload.Mark([]reload.Job{job}),
		notify("the update timer did not load again; run ft-axi timer update install in the kept checkout"))
}

// switchSelfBack puts the earlier build back when the one the timer just
// installed cannot run the timer itself, which no later tick could notice. It
// returns that commit, or "" when the job's failure is not a new build's.
func switchSelfBack(ctx context.Context, job reload.Job, names []string, out io.Writer) (string, error) {
	s, err := loadState()
	if err != nil {
		return "", err
	}
	program, err := ftinstall.Path()
	if err != nil {
		return "", err
	}
	commit, _ := build(program)
	if commit == "" || commit != s.Installed {
		return "", nil
	}
	// The tick the reload started may hold the lock for a moment.
	unlock, err := reload.Lock()
	for deadline := time.Now().Add(startLimit); errors.Is(err, reload.ErrLocked) && time.Now().Before(deadline); unlock, err = reload.Lock() {
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		return commit, err
	}
	defer unlock()
	backErr := ftinstall.SwitchBack(ctx, s.Checkout, names, out)
	if built, _ := build(program); built == commit {
		return commit, backErr
	}
	// Recorded even when an agent then failed to load, so it is not tried again.
	s.Rejected, s.Installed = commit, ""
	return commit, errors.Join(backErr, s.save(), reload.Again(ctx, job), reload.Forget(job.Label))
}
