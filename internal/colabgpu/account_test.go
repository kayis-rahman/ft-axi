package colabgpu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The intent behind these, from a request of 2026-12-25: run Colab jobs in
// parallel on two accounts, "any waiting job, on whichever account is free", and
// on 2026-12-26 to keep the second account as now.

// twoAccounts returns a tool for owner with account 2 signed in, account 1's
// runtime list, and the call log.
func twoAccounts(t *testing.T, owner string) (*Tool, string, string) {
	t.Helper()
	sessions := filepath.Join(t.TempDir(), "sessions")
	t.Setenv("FAKE_COLAB_SESSIONS", sessions)
	tool, _, log := fakeTool(t, owner)
	tool.SignIn2 = filepath.Join(t.TempDir(), "application_default_credentials.json")
	if err := os.WriteFile(tool.SignIn2, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return tool, sessions, log
}

// full gives the account listed in sessions its one runtime, a notebook the
// a person started, so with FAKE_COLAB_LIMIT=1 Colab refuses it another.
func full(t *testing.T, sessions string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(sessions), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessions, []byte("my-notebook|T4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func free(t *testing.T, sessions string) {
	t.Helper()
	if err := os.WriteFile(sessions, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func list2(tool *Tool) string { return filepath.Join(tool.StateDir, "account2", "sessions.json") }

// rented returns the account of each runtime the logged calls asked for.
func rented(t *testing.T, tool *Tool, log string) []string {
	t.Helper()
	raw, _ := os.ReadFile(log)
	second := "--auth adc --config " + filepath.Join(tool.StateDir, "account2", "sessions.json") + " new "
	var accounts []string
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "new "):
			accounts = append(accounts, "1")
		case strings.HasPrefix(line, second):
			accounts = append(accounts, "2")
		}
	}
	return accounts
}

func TestJobTakesAccount2OnlyWhenColabRefusesAccount1(t *testing.T) {
	for _, c := range []struct {
		name    string
		refused bool
		want    string
	}{{"both free", false, "1"}, {"account 1 full", true, "1,2"}} {
		t.Run(c.name, func(t *testing.T) {
			tool, sessions, log := twoAccounts(t, "demo-44")
			t.Setenv("FAKE_COLAB_LIMIT", "1")
			if c.refused {
				full(t, sessions)
			}
			if err := tool.Run(context.Background(), trellisJob(t, "L4", false)); err != nil {
				t.Fatal(err)
			}
			if got := rented(t, tool, log); strings.Join(got, ",") != c.want {
				t.Errorf("runtimes asked for on accounts %q, want %q", got, c.want)
			}
		})
	}
}

// A job both accounts refuse asks them again and takes whichever frees up.
func TestRefusedJobTakesWhicheverAccountFreesUp(t *testing.T) {
	tool, sessions, log := twoAccounts(t, "demo-44")
	t.Setenv("FAKE_COLAB_LIMIT", "1")
	full(t, sessions)
	full(t, list2(tool))
	tool.Log = &lockedBuffer{}
	tool.Retry = 50 * time.Millisecond
	done := running(tool, trellisJob(t, "L4", false))
	eventually(t, "a second round of asks", func() bool { return len(rented(t, tool, log)) >= 4 })
	free(t, list2(tool))
	finish(t, done)
	got := rented(t, tool, log)
	if strings.Join(got[:4], ",") != "1,2,1,2" || got[len(got)-1] != "2" {
		t.Errorf("asked accounts %q, want both in turn and then 2", got)
	}
}

// Intent, a request of 2026-12-27: report a 412 refusal as this account already
// holding a GPU, distinct from a 503 no free machine, and keep retrying on both
// accounts.
func TestRefusedJobSaysWhyEachAccountWasRefused(t *testing.T) {
	const held, noMachine = "this account already holds a GPU", "no free machine"
	for _, c := range []struct {
		name, want, not string
		refuse          func(t *testing.T, sessions1, sessions2 string)
	}{
		{"412", held, noMachine, func(t *testing.T, sessions1, sessions2 string) {
			t.Setenv("FAKE_COLAB_LIMIT", "1")
			full(t, sessions1)
			full(t, sessions2)
		}},
		{"503", noMachine, held, func(t *testing.T, _, _ string) { t.Setenv("FAKE_COLAB_FULL", "L4") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			tool, sessions, log := twoAccounts(t, "demo-44")
			c.refuse(t, sessions, list2(tool))
			said := &lockedBuffer{}
			tool.Log = said
			tool.Retry = 50 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			job := trellisJob(t, "L4", false)
			go func() { done <- tool.Run(ctx, job) }()
			eventually(t, "a second round of asks", func() bool { return len(rented(t, tool, log)) >= 4 })
			cancel()
			<-done
			if got := rented(t, tool, log); strings.Join(got[:4], ",") != "1,2,1,2" {
				t.Errorf("asked accounts %q, want both in turn", got)
			}
			for _, line := range []string{"Colab account 1 grants no L4 now: " + c.want, "Colab account 2 grants no L4 now: " + c.want} {
				if !strings.Contains(said.String(), line) {
					t.Errorf("no %q in %s", line, said.String())
				}
			}
			if strings.Contains(said.String(), c.not) {
				t.Errorf("also said %q in %s", c.not, said.String())
			}
		})
	}
}

// Standing ruling: work waiting for a Colab GPU retries every minute by default.
func TestRefusedJobWaitsAMinuteByDefault(t *testing.T) {
	tool, _, _ := twoAccounts(t, "demo-44")
	t.Setenv("FAKE_COLAB_FULL", "L4")
	said := &lockedBuffer{}
	tool.Log = said
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	job := trellisJob(t, "L4", false)
	go func() { done <- tool.Run(ctx, job) }()
	eventually(t, "the wait", func() bool { return strings.Contains(said.String(), "asking again in 1 minutes") })
	cancel()
	<-done
}

func TestReuseReturnsToTheAccountHoldingTheWarmRuntime(t *testing.T) {
	tool, sessions, log := twoAccounts(t, "demo-44")
	t.Setenv("FAKE_COLAB_LIMIT", "1")
	full(t, sessions)
	if err := tool.Run(context.Background(), trellisJob(t, "L4", false)); err != nil {
		t.Fatal(err)
	}
	free(t, sessions)
	if err := tool.Run(context.Background(), trellisJob(t, "L4", true)); err != nil {
		t.Fatal(err)
	}
	if got := rented(t, tool, log); strings.Join(got, ",") != "1,2" {
		t.Errorf("runtimes asked for on accounts %q, want only the first run's", got)
	}
}

// Sweep reaches the owner's runtimes on both accounts, and another task's job
// does not fail it.
func TestSweepCoversBothAccounts(t *testing.T) {
	tool, sessions, log := twoAccounts(t, "demo-44")
	other := filepath.Join(tool.StateDir, "account2", "sessions.json")
	if err := os.MkdirAll(filepath.Dir(other), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, name := range map[string]string{sessions: "fmgpu-demo-44-l4-1798200000", other: "fmgpu-demo-44-l4-1798200001"} {
		if err := os.WriteFile(path, []byte(name+"|L4\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := tool.Sweep(context.Background(), false, false); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{sessions, other} {
		if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "fmgpu-") {
			t.Errorf("%s still lists %q", path, raw)
		}
	}

	name, unlock, err := tool.reserve("app-89", "L4")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := os.WriteFile(sessions, []byte(name+"|L4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(log)
	if err := tool.Sweep(context.Background(), false, false); err != nil {
		t.Errorf("another task's job failed the sweep: %v", err)
	}
	if got := stops(t, log); len(got) != 0 {
		t.Errorf("stopped %q", got)
	}
}

// Account 2's idle timer must stop the runtime on account 2.
func TestIdleTimerStaysOnItsAccount(t *testing.T) {
	tool, sessions, log := twoAccounts(t, "demo-44")
	t.Setenv("FAKE_COLAB_LIMIT", "1")
	full(t, sessions)
	if err := tool.Run(context.Background(), trellisJob(t, "L4", false)); err != nil {
		t.Fatal(err)
	}
	var timer []string
	for range 100 { // the timer is a detached process that logs when it starts
		if timer = callsTo(t, log, "reap"); len(timer) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(timer) != 1 || !strings.HasSuffix(timer[0], " --account 2") {
		t.Fatalf("idle timer started as %q, want --account 2", timer)
	}

	name := strings.Fields(timer[0])[2]
	tool.Account = "2"
	if err := tool.Reap(name); err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(tool.StateDir, "account2", "sessions.json")
	if raw, _ := os.ReadFile(list); strings.Contains(string(raw), name) {
		t.Errorf("%s is still up on account 2", name)
	}
}

// The sign-in gives wide access to the account, so only its owner may read it.
func TestSignInFileIsMadePrivate(t *testing.T) {
	tool, _, _ := twoAccounts(t, "demo-44")
	if err := os.Chmod(tool.SignIn2, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.accounts(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(tool.SignIn2)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("sign-in file mode is %o, want 600", info.Mode().Perm())
	}
}

// Intent, from the approved plan: detached runs keep working in the one
// program, where the idle timer is reached through `ft-axi colab`.
func TestIdleTimerStartsWithTheWordsBeforeItsArguments(t *testing.T) {
	tool, _, log := fakeTool(t, "demo-96")
	tool.SelfArgs = []string{"colab"}
	if err := tool.Run(context.Background(), trellisJob(t, "L4", false)); err != nil {
		t.Fatal(err)
	}
	var timer []string
	for range 100 { // the timer is a detached process that logs when it starts
		if timer = callsTo(t, log, "colab"); len(timer) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(timer) != 1 || !strings.HasPrefix(timer[0], "colab reap --session ") {
		t.Fatalf("idle timer started as %q, want it to begin with colab reap", timer)
	}
}
