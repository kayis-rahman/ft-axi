package colabgpu

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Each runtime has its own lock, held while something runs on it, so jobs run
// side by side and the idle timer and sweep leave a busy runtime alone.

func (t *Tool) lockFile(name string) string { return filepath.Join(t.StateDir, name+".lock") }

// lockRuntime takes one runtime's lock without waiting; errBusy means it is in
// use. A runtime with no lock file was rented by an older build, which holds the
// account's one job lock instead.
func (t *Tool) lockRuntime(name string) (func(), error) {
	f, err := os.OpenFile(t.lockFile(name), os.O_RDWR, 0o600)
	if errors.Is(err, os.ErrNotExist) {
		return t.lock(0)
	}
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = f.Close()
		return nil, errBusy
	}
	return func() { _ = f.Close() }, nil
}

// reserve names a runtime nobody else has and returns it locked. Jobs started in
// the same second would otherwise share a name.
func (t *Tool) reserve(owner, gpu string) (string, func(), error) {
	return t.reserveName(func(unix int64) string { return runtimeName(owner, gpu, unix) })
}

// reserveName is reserve for any naming that differs with the second.
func (t *Tool) reserveName(named func(unix int64) string) (string, func(), error) {
	if err := os.MkdirAll(t.StateDir, 0o700); err != nil {
		return "", nil, err
	}
	for unix := time.Now().Unix(); ; unix++ {
		name := named(unix)
		f, err := os.OpenFile(t.lockFile(name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			_ = f.Close()
			return "", nil, err
		}
		return name, func() { _ = f.Close() }, nil
	}
}

// warm returns one of the owner's idle runtimes that suits job, locked; unlock
// is nil when there is none. An idle one of another GPU is stopped to make room.
func (t *Tool) warm(ctx context.Context, owner string, job Job) (Session, func(), error) {
	list, err := t.Sessions(ctx)
	if err != nil {
		return Session{}, nil, err
	}
	for _, s := range list {
		if !strings.HasPrefix(s.Name, Prefix) {
			continue
		}
		if ownerOf(s.Name) != owner {
			t.logf("leaving %s (%s) alone: it belongs to another owner", s.Name, s.GPU)
			continue
		}
		unlock, err := t.lockRuntime(s.Name)
		if errors.Is(err, errBusy) {
			continue
		}
		if err != nil {
			return Session{}, nil, err
		}
		// Its idle timer may have stopped it between the list and the lock.
		if now, err := t.Sessions(ctx); err != nil || !slices.Contains(now, s) {
			unlock()
			if err != nil {
				return Session{}, nil, err
			}
			continue
		}
		// A job with no GPU of its own takes any warm one big enough for the chat model.
		if s.GPU == job.GPU || job.GPU == "" && s.GPU != "T4" {
			t.logf("reusing warm runtime %s (%s)", s.Name, s.GPU)
			if err := t.touch(s.Name); err != nil {
				unlock()
				return Session{}, nil, err
			}
			return s, unlock, nil
		}
		t.logf("warm runtime %s is a %s, this job needs %s", s.Name, s.GPU, cmp.Or(job.GPU, "L4"))
		err = t.stop(s.Name)
		unlock()
		if err != nil {
			return Session{}, nil, err
		}
	}
	return Session{}, nil, nil
}

// rent asks Colab for a new runtime and returns it locked.
func (t *Tool) rent(ctx context.Context, owner string, job Job) (Session, func(), error) {
	gpu := cmp.Or(job.GPU, "L4")
	name, unlock, err := t.reserve(owner, gpu)
	if err != nil {
		return Session{}, nil, err
	}
	s := Session{Name: name, GPU: gpu}
	if err := t.touch(s.Name); err != nil {
		unlock()
		return Session{}, nil, err
	}
	t.logf("starting a %s runtime", s.GPU)
	args := []string{"new", "-s", s.Name, "--gpu", s.GPU}
	if job.HighMem {
		args = append(args, "--high-mem")
	}
	if _, err := t.colab(ctx, false, args...); err != nil {
		// A failed or interrupted "new" may still have created it.
		t.logf("could not start a %s runtime", s.GPU)
		err = errors.Join(err, t.stop(s.Name))
		unlock()
		return Session{}, nil, err
	}
	return s, unlock, nil
}

// take returns a locked runtime for job and the account it is on: with Reuse an
// idle warm one of the owner's, else a new one on the first account that grants
// it. Another owner's runtime is never used or stopped.
func (t *Tool) take(ctx context.Context, owner string, job Job) (lane *Tool, s Session, reused bool, unlock func(), err error) {
	accounts, err := t.accounts()
	if err != nil {
		return nil, Session{}, false, nil, err
	}
	using := func(a *Tool) {
		if len(accounts) > 1 || a.Account == "2" {
			t.logf("using Colab account %s", a.Account)
		}
	}
	if job.Reuse {
		for _, a := range accounts {
			s, unlock, err := a.warm(ctx, owner, job)
			if err != nil {
				return nil, Session{}, false, nil, err
			}
			if unlock != nil {
				using(a)
				return a, s, true, unlock, nil
			}
		}
	}
	for _, a := range accounts {
		using(a)
		s, unlock, err = a.rent(ctx, owner, job)
		if err == nil {
			return a, s, false, unlock, nil
		}
		if !NoGPU(err) || ctx.Err() != nil {
			break
		}
		t.logf("Colab account %s grants no %s now: %s", a.Account, cmp.Or(job.GPU, "L4"), refusal(err))
	}
	return nil, Session{}, false, nil, err
}

// refusal says which of the two NoGPU answers err is. Colab's own words for a
// 412 also allow a temporary usage limit; observed, it meant a held GPU.
func refusal(err error) string {
	if strings.Contains(err.Error(), "Allocation refused (precondition failed)") {
		return "this account already holds a GPU"
	}
	return "no free machine"
}

// waitForRuntime is take that asks again every t.Retry for as long as Colab
// refuses and ctx lasts. startup bounds each round of asking, not the wait.
func (t *Tool) waitForRuntime(ctx context.Context, owner string, job Job, startup time.Duration) (lane *Tool, s Session, reused bool, unlock func(), asked time.Time, err error) {
	for {
		asked = time.Now()
		round, cancel := context.WithCancel(ctx)
		if startup > 0 {
			round, cancel = context.WithTimeout(ctx, startup)
		}
		lane, s, reused, unlock, err = t.take(round, owner, job)
		cancel()
		if err == nil || !NoGPU(err) || ctx.Err() != nil {
			return
		}
		every := cmp.Or(t.Retry, retryEvery)
		t.logf("Colab grants no %s now; asking again in %s (nothing is being spent; Ctrl-C gives up)", cmp.Or(job.GPU, "L4"), short(every))
		select {
		case <-ctx.Done():
			err = fmt.Errorf("gave up waiting for a GPU: %w", ctx.Err())
			return
		case <-time.After(every):
		}
	}
}

// hourly is the compute units an hour a runtime costs. The account's burn rate
// counts everything running on it, so it serves only where no rate is known.
func (t *Tool) hourly(ctx context.Context, gpu string, highMem bool) float64 {
	if rate, ok := rates[gpu]; ok && (gpu != "T4" || highMem) {
		return rate
	}
	_, rate := t.usage(ctx)
	return rate
}
