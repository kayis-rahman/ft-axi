package colabgpu

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Test runtimes have no GPU and their own prefix, so GPU jobs never reuse or
// sweep them. They are shared by every owner: one stays warm and a second is
// rented only while the first is busy.
const (
	TestPrefix = "fmtest-"
	TestIdle   = 15 * time.Minute
	testMark   = "# FT_AXI_JOB\n"
	testLogs   = 20
)

// TestJob is one test command on one working copy.
type TestJob struct {
	Checkout Checkout
	Command  []string // one word is a shell line; several are one program's arguments
	Timeout  time.Duration
	Stop     bool

	// Commit, when set, is asked once a runtime is in hand and before anything
	// is sent to it; false means the run is not wanted on Colab any more.
	Commit   func() bool
	LineWait time.Duration // how long it waited in the heavy-run line first
}

// testLanes is the accounts in the order test runs ask them.
func (t *Tool) testLanes(cfg *settings.ColabTest) ([]*Tool, error) {
	accounts, err := t.accounts()
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(accounts, func(a, b *Tool) int {
		return cmp.Compare(b2i(b.Account == cfg.FirstAccount), b2i(a.Account == cfg.FirstAccount))
	})
	return accounts, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// affordable says why a test may not run on lane's account now, if it may not.
func (t *Tool) affordable(ctx context.Context, cfg *settings.ColabTest, limit time.Duration) error {
	if t.Account != "2" {
		return nil
	}
	balance, _ := t.usage(ctx)
	// An unreadable balance is -1, which refuses too.
	if balance-TestRate*limit.Hours() < cfg.Account2Floor {
		return &declined{"account 2 at its floor or balance unreadable", fmt.Errorf("account 2 has %.2f units and tests leave %.0f there", balance, cfg.Account2Floor)}
	}
	return nil
}

func (t *Tool) underCap(cfg *settings.ColabTest) error {
	all, err := t.book(nil)
	if err != nil {
		return err
	}
	if spent := monthUnits(all, time.Now()); spent >= cfg.MonthlyUnits {
		return &declined{"monthly unit cap reached", &axi.Error{Code: 1, Message: fmt.Sprintf("test runs have used %.2f of this month's %.0f units", spent, cfg.MonthlyUnits)}}
	}
	return nil
}

// reconcile ends the rentals of runtimes Colab no longer lists.
func (t *Tool) reconcile(list []Session) error {
	up := map[string]bool{}
	for _, s := range list {
		up[s.Name] = true
	}
	account := cmp.Or(t.Account, "1")
	// A runtime being rented is in the ledger before Colab lists it.
	return t.closeRentals(func(r rental) bool {
		return r.Account == account && !up[r.Name] && time.Since(r.Start) > stopTimeout
	})
}

func testSessions(list []Session) []Session {
	return slices.DeleteFunc(slices.Clone(list), func(s Session) bool { return !strings.HasPrefix(s.Name, TestPrefix) })
}

// warmTest returns an idle test runtime on this account, locked; unlock is nil
// when there is none.
func (t *Tool) warmTest(ctx context.Context) (Session, func(), error) {
	list, err := t.Sessions(ctx)
	if err != nil {
		return Session{}, nil, err
	}
	if err := t.reconcile(list); err != nil {
		return Session{}, nil, err
	}
	for _, s := range testSessions(list) {
		unlock, err := t.lockRuntime(s.Name)
		if errors.Is(err, errBusy) {
			continue
		}
		if err != nil {
			return Session{}, nil, err
		}
		// Its idle timer may have stopped it between the list and the lock.
		now, err := t.Sessions(ctx)
		if err != nil || !slices.Contains(now, s) {
			unlock()
			if err != nil {
				return Session{}, nil, err
			}
			continue
		}
		if err := t.touch(s.Name); err != nil {
			unlock()
			return Session{}, nil, err
		}
		return s, unlock, nil
	}
	return Session{}, nil, nil
}

// rentTest asks Colab for a new runtime without a GPU and returns it locked,
// with its idle timer running.
func (t *Tool) rentTest(ctx context.Context) (Session, func(), error) {
	owner, err := OwnerSlug(t.Owner)
	if err != nil {
		return Session{}, nil, err
	}
	name, unlock, err := t.reserveName(func(unix int64) string {
		return fmt.Sprintf("%s%s-%d", TestPrefix, cmp.Or(t.Account, "1"), unix)
	})
	if err != nil {
		return Session{}, nil, err
	}
	s := Session{Name: name, GPU: "CPU"}
	fail := func(err error) (Session, func(), error) {
		unlock()
		return Session{}, nil, err
	}
	if err := t.touch(name); err != nil {
		return fail(err)
	}
	// Booked before asking: an interrupted "new" may still create the runtime.
	if _, err := t.book(func(all []rental) []rental {
		return append(all, rental{Name: name, Account: cmp.Or(t.Account, "1"), Owner: owner, Start: time.Now()})
	}); err != nil {
		return fail(err)
	}
	t.logf("starting a test runtime")
	if _, err := t.colab(ctx, false, "new", "-s", name); err != nil {
		if NoGPU(err) {
			// Nothing was granted, so nothing is charged.
			_, berr := t.book(func(all []rental) []rental {
				return slices.DeleteFunc(all, func(r rental) bool { return r.Name == name })
			})
			_ = os.Remove(t.stamp(name))
			_ = os.Remove(t.lockFile(name))
			return fail(errors.Join(err, berr))
		}
		return fail(errors.Join(err, t.stop(name)))
	}
	if err := t.startReaper(name); err != nil {
		return fail(errors.Join(fmt.Errorf("start idle timer: %w", err), t.stop(name)))
	}
	return s, unlock, nil
}

// takeTest returns a locked test runtime and the account it is on: an idle warm
// one, else a new one, asking again every t.Retry while Colab grants none.
func (t *Tool) takeTest(ctx context.Context, cfg *settings.ColabTest, limit time.Duration) (lane *Tool, s Session, reused bool, unlock func(), err error) {
	lanes, err := t.testLanes(cfg)
	if err != nil {
		return nil, Session{}, false, nil, err
	}
	for {
		if err := t.underCap(cfg); err != nil {
			return nil, Session{}, false, nil, err
		}
		var allowed []*Tool
		var why []string
		var refused *declined
		for _, a := range lanes {
			if err := a.affordable(ctx, cfg, limit); err != nil {
				t.logf("not using %v", err)
				why = append(why, err.Error())
				errors.As(err, &refused)
				continue
			}
			allowed = append(allowed, a)
		}
		if len(allowed) == 0 {
			// Only account 2 has a floor, so every refusal here is that one.
			return nil, Session{}, false, nil, &declined{refused.reason, &axi.Error{Code: 1, Message: strings.Join(why, "; "), Help: []string{noFallback}}}
		}
		for _, a := range allowed {
			s, unlock, err := a.warmTest(ctx)
			if err != nil {
				return nil, Session{}, false, nil, err
			}
			if unlock != nil {
				return a, s, true, unlock, nil
			}
		}
		for _, a := range allowed {
			s, unlock, err = a.rentTest(ctx)
			if err == nil {
				return a, s, false, unlock, nil
			}
			if !NoGPU(err) || ctx.Err() != nil {
				return nil, Session{}, false, nil, err
			}
			t.logf("Colab account %s grants no runtime now: %s", cmp.Or(a.Account, "1"), refusal(err))
		}
		every := cmp.Or(t.Retry, retryEvery)
		t.logf("asking again in %s (nothing is being spent; Ctrl-C gives up)", short(every))
		select {
		case <-ctx.Done():
			return nil, Session{}, false, nil, fmt.Errorf("gave up waiting for a runtime: %w", ctx.Err())
		case <-time.After(every):
		}
	}
}

// Warm leaves a test runtime up and idle for the next run.
func (t *Tool) Warm(ctx context.Context, cfg *settings.ColabTest) error {
	lane, s, reused, unlock, err := t.takeTest(ctx, cfg, TestIdle)
	if err != nil {
		return err
	}
	defer unlock()
	if err := t.touch(s.Name); err != nil {
		return errors.Join(err, lane.stop(s.Name))
	}
	var d toon.Doc
	d.Field("runtime", s.Name)
	d.Field("account", cmp.Or(lane.Account, "1"))
	d.Field("state", map[bool]string{true: "already warm", false: "started"}[reused])
	d.Field("stops_after_idle", short(t.Idle))
	_, err = io.WriteString(t.Out(), d.String())
	return err
}

// testOutput turns the runtime's "@fm" records back into the test output.
type testOutput struct {
	w     io.Writer
	line  []byte
	tail  []string
	code  int
	stage string // "" until the runtime reports an exit status
}

const testTail = 30

func (o *testOutput) Write(p []byte) (int, error) {
	for _, b := range p {
		if b != '\n' {
			o.line = append(o.line, b)
			continue
		}
		fields := strings.Fields(string(o.line))
		o.line = o.line[:0]
		switch {
		case len(fields) >= 2 && fields[0] == "@fm" && fields[1] == "line":
			var text []byte
			if len(fields) == 3 {
				var err error
				if text, err = base64.StdEncoding.DecodeString(fields[2]); err != nil {
					continue
				}
			}
			fmt.Fprintf(o.w, "%s\n", text)
			o.tail = append(o.tail, string(text))
			o.tail = o.tail[max(0, len(o.tail)-testTail):]
		case len(fields) == 4 && fields[0] == "@fm" && fields[1] == "exit":
			if code, err := strconv.Atoi(fields[2]); err == nil {
				o.code, o.stage = code, fields[3]
			}
		}
	}
	return len(p), nil
}

// testNotebook writes the run's values and its repository's setup into the cell.
func testNotebook(id, sub, command string, repo settings.ColabRepo) ([]byte, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "id=%s\nsub=%s\ncommand=%s\n", words([]string{id}), words([]string{sub}), words([]string{command}))
	b.WriteString("setup() {\n  :\n")
	if len(repo.Apt) > 0 {
		fmt.Fprintf(&b, "  apt-get -qq update\n  apt-get -qq install -y %s >/dev/null\n", words(repo.Apt))
	}
	for _, tool := range repo.Tools {
		sum, check := tool.SHA256, "sha256sum"
		if sum == "" {
			sum, check = tool.SHA512, "sha512sum"
		}
		// The marker is written last, so a half-unpacked tool is fetched again.
		fmt.Fprintf(&b, "  if [ ! -e \"$TOOLS/.done/\"%s ]; then\n", words([]string{sum}))
		fmt.Fprintf(&b, "    curl -fsSL %s -o /tmp/tool\n", words([]string{tool.URL}))
		fmt.Fprintf(&b, "    echo %s | %s --check -\n", words([]string{sum + "  /tmp/tool"}), check)
		fmt.Fprintf(&b, "    mkdir -p \"$TOOLS/\"%s\n", words([]string{tool.Name}))
		if strings.HasSuffix(tool.URL, ".zip") {
			fmt.Fprintf(&b, "    unzip -oq /tmp/tool -d \"$TOOLS/\"%s\n", words([]string{tool.Name}))
		} else {
			fmt.Fprintf(&b, "    tar -xf /tmp/tool -C \"$TOOLS/\"%s\n", words([]string{tool.Name}))
		}
		fmt.Fprintf(&b, "    rm /tmp/tool\n    touch \"$TOOLS/.done/\"%s\n  fi\n", words([]string{sum}))
	}
	// Double quotes, so a value may name $TOOLS or $PATH; nothing else expands.
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$(", `\$(`)
	for _, key := range slices.Sorted(maps.Keys(repo.Env)) {
		fmt.Fprintf(&b, "  export %s=\"%s\"\n", key, quote.Replace(repo.Env[key]))
	}
	b.WriteString("}\n")

	raw, err := notebooks.ReadFile("notebooks/test.ipynb")
	if err != nil {
		return nil, err
	}
	var notebook map[string]any
	if err := json.Unmarshal(raw, &notebook); err != nil {
		return nil, err
	}
	cells, _ := notebook["cells"].([]any)
	if len(cells) == 0 {
		return nil, errors.New("the test notebook has no cell")
	}
	cell, _ := cells[0].(map[string]any)
	source, _ := cell["source"].([]any)
	var script strings.Builder
	for _, line := range source {
		s, _ := line.(string)
		script.WriteString(s)
	}
	if !strings.Contains(script.String(), testMark) {
		return nil, errors.New("the test notebook has no place for the run")
	}
	cell["source"] = strings.SplitAfter(strings.Replace(script.String(), testMark, b.String(), 1), "\n")
	return json.Marshal(notebook)
}

// openLog starts a run's log and drops all but the newest ones.
func (t *Tool) openLog(id string) (*os.File, error) {
	dir := filepath.Join(filepath.Dir(t.Ledger), "test-logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	old, err := filepath.Glob(filepath.Join(dir, "run-*.log"))
	if err != nil {
		return nil, err
	}
	for _, name := range old[:max(0, len(old)-testLogs+1)] { // the names sort by time
		_ = os.Remove(name)
	}
	return os.OpenFile(filepath.Join(dir, id+".log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

// noFallback is the help under a run that could not be done on Colab.
const noFallback = "Nothing ran on this Mac. To run the tests here, declare the run in the heavy-run line with `infinitary-load-axi run`"

// Test runs job on a shared runtime without a GPU. A failing test command
// leaves the runtime warm; any fault of the runtime or the run stops it.
func (t *Tool) Test(ctx context.Context, cfg *settings.ColabTest, job TestJob) (err error) {
	if _, err := OwnerSlug(t.Owner); err != nil {
		return err
	}
	rec, caller := t.newRecord(job.Checkout.Repo), ctx
	var output testOutput
	var queued, started time.Time
	var unwanted bool // a queued run that Colab is not to run after all
	rec.LineWait = int(job.LineWait.Seconds())
	step := "preparing the run failed"
	// Deferred first, so it runs last and sees how the runtime's release went.
	defer func() {
		if !queued.IsZero() && started.IsZero() {
			rec.Queue = int(time.Since(queued).Seconds())
		}
		if output.stage != "" {
			rec.Exit = &output.code
		}
		var no *declined
		switch {
		case err == nil && !unwanted:
		case unwanted && err == nil, errors.Is(context.Cause(caller), errLineHasIt):
			rec.Refused = "left to the heavy-run line"
		case errors.As(err, &no):
			rec.Refused = no.reason
		case caller.Err() != nil:
			rec.Failed = "interrupted"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			rec.Failed = "passed --timeout"
		default:
			rec.Failed = step
		}
		t.record(rec)
	}()
	i := slices.IndexFunc(cfg.Repos, func(r settings.ColabRepo) bool { return strings.EqualFold(r.Repo, job.Checkout.Repo) })
	if job.Checkout.Repo == "" || i < 0 {
		return &declined{"repository not on the settings list", &axi.Error{Code: 1, Message: fmt.Sprintf("%s is not on the settings list of repositories that may be sent to Colab", cmp.Or(job.Checkout.Repo, "this repository (no GitHub origin)")),
			Help: []string{"Nothing was sent. " + noFallback}}}
	}
	command := job.Command[0]
	if len(job.Command) > 1 {
		command = words(job.Command)
	}
	work, err := os.MkdirTemp("", "fm-colab-test-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	id := fmt.Sprintf("run-%s-%d", time.Now().UTC().Format("20060102-150405.000000000"), os.Getpid())
	raw, err := testNotebook(id, job.Checkout.Sub, command, cfg.Repos[i])
	if err != nil {
		return err
	}
	notebook := filepath.Join(work, "test.ipynb")
	if err := os.WriteFile(notebook, raw, 0o600); err != nil {
		return err
	}
	archive := filepath.Join(work, id+".tar.gz")
	leftOut, err := pack(ctx, job.Checkout.Root, archive)
	if err != nil {
		return err
	}
	if len(leftOut) > 0 {
		t.logf("not sent, as keys, keystores or secret environment files: %s", strings.Join(leftOut, ", "))
	}
	defer func() {
		var e *axi.Error
		if err != nil && !errors.As(err, &e) {
			err = &axi.Error{Code: 1, Message: err.Error(), Help: []string{noFallback}}
		}
	}()

	step, queued = "getting a runtime failed", time.Now()
	lane, s, reused, unlock, err := t.takeTest(ctx, cfg, job.Timeout)
	if err != nil {
		return err
	}
	defer unlock() // after the release below
	rec.Account, rec.Reused = cmp.Or(lane.Account, "1"), reused
	if job.Commit != nil && !job.Commit() {
		unwanted = true
		step = "stopping the runtime failed"
		// An unused new runtime would only be paid for; a warm one stays warm.
		if reused {
			return lane.touch(s.Name)
		}
		return lane.stop(s.Name)
	}
	started = time.Now()
	rec.Queue = int(started.Sub(queued).Seconds())
	step = "preparing the run failed"
	keep := false
	defer func() {
		rec.Run = int(time.Since(started).Seconds())
		if keep && !job.Stop {
			if terr := lane.touch(s.Name); terr == nil {
				t.logf("%s left warm; it stops after %s idle ('colab test stop' stops it now)", s.Name, short(t.Idle))
				return
			}
		}
		serr := lane.stop(s.Name)
		if err == nil {
			step = "stopping the runtime failed"
		}
		err = errors.Join(err, serr)
	}()
	if job.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, job.Timeout)
		defer cancel()
	}
	t.logf("running on %s (account %s)", s.Name, cmp.Or(lane.Account, "1"))
	log, err := t.openLog(id)
	if err != nil {
		return err
	}
	defer log.Close()
	info, err := os.Stat(archive)
	if err != nil {
		return err
	}
	t.logf("sending %.1f MB", float64(info.Size())/1e6)
	step = "sending the code failed"
	if err := lane.uploadInParts(ctx, s.Name, archive, "/content/"+path.Base(archive)); err != nil {
		return err
	}
	output.w = io.MultiWriter(log, t.Log)
	step = "running on the runtime failed"
	said, err := lane.colabTo(ctx, &output, "exec", "-s", s.Name, "-f", notebook, "--timeout", "0")
	if err != nil {
		// Here, since the error loses its chain before the record is written.
		if errors.Is(err, errConnectionLost) {
			step = "connection lost"
		}
		return errors.Join(err, ctx.Err())
	}
	if output.stage == "" {
		step = "no exit status reported"
		return fmt.Errorf("the runtime reported no exit status, so the run did not finish: %s", tail(said))
	}
	keep = true
	switch {
	case output.code == 0:
		step = "printing the result failed"
	case output.stage == "setup":
		step = "setup failed"
	default:
		step = "tests failed"
	}

	var d toon.Doc
	if job.Commit != nil {
		d.Field("ran", "colab")
		d.Field("waited_in_line_seconds", int(job.LineWait.Seconds()))
	}
	d.Field("exit", output.code)
	d.Field("seconds", int(time.Since(started).Seconds()))
	d.Field("account", cmp.Or(lane.Account, "1"))
	d.Field("runtime", s.Name)
	d.Field("reused", reused)
	d.Field("log", log.Name())
	if len(leftOut) > 0 {
		d.List("not_sent", leftOut...)
	}
	if output.code != 0 {
		d.List("tail", output.tail...)
	}
	if _, err := io.WriteString(t.Out(), d.String()); err != nil {
		return err
	}
	switch {
	case output.code == 0:
		return nil
	case output.stage == "setup":
		return &axi.Error{Code: 1, Message: fmt.Sprintf("setting up the runtime failed with exit status %d, before the tests ran", output.code), Help: []string{noFallback}}
	}
	return &axi.Error{Code: 1, Message: fmt.Sprintf("the tests failed on Colab with exit status %d", output.code)}
}

// TestStatus lists the test runtimes and what they have cost. It only reads
// from Colab.
func (t *Tool) TestStatus(ctx context.Context, cfg *settings.ColabTest) error {
	lanes, err := t.testLanes(cfg)
	if err != nil {
		return err
	}
	var rows [][]any
	var balance2 any
	for _, a := range lanes {
		list, err := a.Sessions(ctx)
		if err != nil {
			return err
		}
		if err := a.reconcile(list); err != nil {
			return err
		}
		for _, s := range testSessions(list) {
			state := "busy"
			unlock, err := a.lockRuntime(s.Name)
			switch {
			case err == nil:
				idle, _ := a.idleFor(s.Name)
				unlock()
				state = "idle " + short(idle.Truncate(time.Second))
			case !errors.Is(err, errBusy):
				return err
			}
			rows = append(rows, []any{cmp.Or(a.Account, "1"), s.Name, state})
		}
		if a.Account == "2" {
			balance, _ := a.usage(ctx)
			balance2 = balance
		}
	}
	all, err := t.book(nil)
	if err != nil {
		return err
	}
	var d toon.Doc
	d.Table("runtimes", "0 test runtimes up", []string{"account", "name", "state"}, rows)
	d.Field("month_units", float64(int(monthUnits(all, time.Now())*100+0.5))/100)
	d.Field("month_cap", cfg.MonthlyUnits)
	if balance2 != nil {
		d.Field("account2_units", balance2)
		d.Field("account2_floor", cfg.Account2Floor)
	}
	_, err = io.WriteString(t.Out(), d.String())
	return err
}

// StopTests stops the idle test runtimes, and with force the busy ones too.
func (t *Tool) StopTests(ctx context.Context, force bool) error {
	accounts, err := t.accounts()
	if err != nil {
		return err
	}
	var rows [][]any
	var errs []error
	for _, a := range accounts {
		list, err := a.Sessions(ctx)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, a.reconcile(list))
		for _, s := range testSessions(list) {
			result := "stopped"
			unlock, err := a.lockRuntime(s.Name)
			switch {
			case err == nil:
			case force && errors.Is(err, errBusy):
				unlock = func() {}
			default:
				rows = append(rows, []any{cmp.Or(a.Account, "1"), s.Name, "left: a run is on it (--force stops it)"})
				continue
			}
			if err := a.stop(s.Name); err != nil {
				errs = append(errs, err)
				result = "stop failed"
			}
			unlock()
			rows = append(rows, []any{cmp.Or(a.Account, "1"), s.Name, result})
		}
	}
	var d toon.Doc
	// A listing that failed is not an empty one.
	if len(rows) > 0 || errors.Join(errs...) == nil {
		d.Table("runtimes", "0 test runtimes up", []string{"account", "name", "result"}, rows)
		_, err := io.WriteString(t.Out(), d.String())
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
