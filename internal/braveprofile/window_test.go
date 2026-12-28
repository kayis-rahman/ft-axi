package braveprofile

import (
	"context"
	"testing"
	"time"
)

// Intent (the approved plan): while a restart holds the tab-list lock, start
// waits, so no task launches a hidden copy of a browser that is down for it.
func TestStartWaitsForTheTabListLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, unlock, err := lockList()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Start(context.Background(), "nobody", false)
	}()
	select {
	case <-done:
		t.Error("start did not wait for the lock")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("start still waiting after the unlock")
	}
}
