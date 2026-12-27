package fmcolabgpu

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/colabgpu"
)

const (
	upIdle = 15 * time.Minute
	// upWait stays inside the 10 seconds Pi gives a command that names its key.
	upWait = 8 * time.Second
	// upOwner keeps the server's runtimes apart from any task's, so no task's sweep
	// stops them. The settings file may name another.
	upOwner = "chat-api"
)

// bringUp leaves an API server listening on port, starting a detached one when
// none answers, then prints the key a client sends it. Pi runs this before every
// request, so nothing has to be running or scheduled beforehand.
func bringUp(ctx context.Context, tool *colabgpu.Tool, port int, maxUnits float64, idle time.Duration) error {
	addr := "127.0.0.1:" + strconv.Itoa(port)
	if !answers(ctx, addr, tool.Model.Model) {
		if err := startServer(ctx, tool, addr, port, maxUnits, idle); err != nil {
			return err
		}
	}
	fmt.Println("none") // the server checks no key
	return nil
}

func startServer(ctx context.Context, tool *colabgpu.Tool, addr string, port int, maxUnits float64, idle time.Duration) error {
	if err := os.MkdirAll(tool.StateDir, 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(tool.StateDir, fmt.Sprintf("api-%d.log", port))
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	owner := tool.Owner
	if owner == "" {
		owner = cmp.Or(tool.Model.APIOwner, upOwner)
	}
	args := []string{"chat", "--api", strconv.Itoa(port), "--owner", owner,
		"--max-units", strconv.FormatFloat(maxUnits, 'f', -1, 64), "--idle", idle.String()}
	if tool.Account != "" {
		args = append(args, "--account", tool.Account)
	}
	server := exec.Command(tool.Self, slices.Concat(tool.SelfArgs, args)...)
	// The caller reads our output to its end, so the server must not hold it, and
	// its own session keeps the caller's Ctrl-C from reaching it.
	server.Stdout, server.Stderr = log, log
	server.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// colab is installed beside this program, which a bare PATH may not list.
	server.Env = append(os.Environ(), "PATH="+os.Getenv("PATH")+string(os.PathListSeparator)+filepath.Dir(tool.Self))
	if err := server.Start(); err != nil {
		return err
	}
	ended := make(chan struct{})
	go func() {
		_ = server.Wait()
		close(ended)
	}()
	deadline := time.After(upWait)
	for !answers(ctx, addr, tool.Model.Model) {
		select {
		case <-ended:
			if answers(ctx, addr, tool.Model.Model) { // another caller's server took the port first
				return nil
			}
			return fmt.Errorf("the server did not start; see %s", logPath)
		case <-deadline:
			return fmt.Errorf("the server did not answer in %s; see %s", upWait, logPath)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

// answers reports whether this model's API is at addr.
func answers(ctx context.Context, addr, model string) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/models", nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	return err == nil && bytes.Contains(body, []byte(model))
}
