package fmcolabgpu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/colabgpu"
)

// serveChat puts the chat on a page only the signed-in Tailscale user can open,
// until ctx ends. The runtime starts once the page is reachable.
func serveChat(ctx context.Context, tool *colabgpu.Tool, port int, maxUnits float64) error {
	status, err := exec.CommandContext(ctx, "tailscale", "status", "--json").Output()
	if err != nil {
		return fmt.Errorf("tailscale status: %w", err)
	}
	name, login, err := colabgpu.Tailnet(status)
	if err != nil {
		return err
	}
	host := name + ":" + strconv.Itoa(port)
	// Loopback only: tailscale serve is the one way in.
	listener, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	web := colabgpu.NewWeb(ctx, tool, host, login, maxUnits)
	server := &http.Server{Handler: web, ReadHeaderTimeout: 10 * time.Second}
	go func() { cancel(server.Serve(listener)) }()

	// In the foreground, so the tailnet address is removed with this process.
	proxy := exec.CommandContext(ctx, "tailscale", "serve", "--https="+strconv.Itoa(port), "http://"+listener.Addr().String())
	proxy.Stdout, proxy.Stderr = io.Discard, os.Stderr
	// The tailscale command on a Mac is a shell script that does not exec the
	// program, so the whole group is signalled.
	proxy.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	proxy.Cancel = func() error { return syscall.Kill(-proxy.Process.Pid, syscall.SIGTERM) }
	proxy.WaitDelay = 5 * time.Second
	if err := proxy.Start(); err != nil {
		return err
	}
	removed := make(chan struct{})
	go func() {
		defer close(removed)
		err := proxy.Wait()
		cancel(fmt.Errorf("tailscale serve ended: %w", errors.Join(err, errors.New("the page is no longer reachable"))))
	}()
	// A refused port makes tailscale serve exit at once; rent nothing then.
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		fmt.Fprintf(os.Stderr, "fm-colab-gpu: chat page: https://%s/ (only %s on this tailnet)\n", host, login)
		web.Start()
		<-ctx.Done()
	}
	_ = server.Close()
	web.Wait()
	// Leaving first would orphan tailscale serve, which keeps the port taken and
	// the next page refused.
	<-removed
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		return cause
	}
	return nil
}
