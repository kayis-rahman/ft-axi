package fmcolabgpu

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/colabgpu"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// The test binary stands in for tailscale: "status" names a machine. "serve" is
// a launcher that runs the real program without forwarding signals, as
// /usr/local/bin/tailscale does on a Mac, and the program takes a moment to
// remove its address once told to end.
func TestMain(m *testing.M) {
	// A test that lets `up` through would have this binary start itself as the
	// server, run every test again there and so start servers without end.
	if len(os.Args) > 1 && os.Args[1] == "chat" {
		os.Exit(1)
	}
	if filepath.Base(os.Args[0]) != "tailscale" {
		os.Exit(m.Run())
	}
	if os.Args[1] == "status" {
		fmt.Print(`{"BackendState":"Running","Self":{"DNSName":"mac.example-tailnet.ts.net.","UserID":1},"User":{"1":{"LoginName":"owner@example.com"}}}`)
		return
	}
	if os.Getenv("FAKE_SERVE_PROGRAM") == "" {
		program := exec.Command(os.Args[0], os.Args[1:]...)
		program.Env = append(os.Environ(), "FAKE_SERVE_PROGRAM=1")
		program.Stdout, program.Stderr = os.Stdout, os.Stderr
		_ = program.Run()
		return
	}
	end := make(chan os.Signal, 1)
	signal.Notify(end, syscall.SIGTERM)
	_ = os.WriteFile(os.Getenv("FAKE_SERVE_UP"), nil, 0o600)
	<-end
	time.Sleep(500 * time.Millisecond)
	_ = os.Remove(os.Getenv("FAKE_SERVE_UP"))
}

// A live run on 2026-12-24 found tailscale serve left behind by an ended page,
// so the next page could not take its port.
func TestEndingThePageWaitsForItsAddressToBeRemoved(t *testing.T) {
	dir := t.TempDir()
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(dir, "tailscale")); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(dir, "up")
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_SERVE_UP", up)
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()

	ctx, cancel := context.WithCancel(context.Background())
	// End it before the page starts a runtime, as soon as the address is up.
	go func() {
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(up); err == nil {
				break
			}
		}
		cancel()
	}()
	tool := &colabgpu.Tool{Colab: "no-colab", StateDir: dir, Model: settingstest.Example().Chat, Log: io.Discard}
	if err := serveChat(ctx, tool, port, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(up); !os.IsNotExist(err) {
		t.Error("returned while the address was still served")
	}
}

// Once the model has come up, the scheduler's later runs must not rent again.
func TestAScheduledRunAsksNothingOnceTheFileExists(t *testing.T) {
	file := filepath.Join(t.TempDir(), "up")
	if err := os.WriteFile(file, []byte("ready\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	log := &strings.Builder{}
	tool := &colabgpu.Tool{Colab: "no-colab", StateDir: t.TempDir(), Model: settingstest.Example().Chat, Log: log}
	if err := serveAPI(ctx, tool, 0, 5, file); err != nil || ctx.Err() != nil || log.Len() != 0 {
		t.Errorf("err %v, still running %v, log %q", err, ctx.Err(), log)
	}
}
