package fmcolabgpu

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/colabgpu"
)

// serveAPI puts the model behind an OpenAI-compatible API for programs on this
// computer only, until ctx ends. The runtime starts once the API is listening.
//
// With untilUp, a scheduler does the retrying: each GPU is asked once, and the
// command ends if Colab has none. The file at untilUp records that the model came
// up, or why retrying will not help, and while it exists nothing is asked.
func serveAPI(ctx context.Context, tool *colabgpu.Tool, port int, maxUnits float64, untilUp string) error {
	if untilUp != "" {
		if _, err := os.Stat(untilUp); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	addr := "127.0.0.1:" + strconv.Itoa(port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	model := colabgpu.NewWeb(ctx, tool, "", "", maxUnits)
	if err := os.MkdirAll(tool.StateDir, 0o700); err != nil {
		return err
	}
	model.DayFile = filepath.Join(tool.StateDir, "api-spent")
	if err := os.WriteFile(filepath.Join(tool.StateDir, fmt.Sprintf("api-%d.pid", port)), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return err
	}
	if untilUp != "" {
		record := func(line string) {
			if err := os.WriteFile(untilUp, []byte(line+"\n"), 0o600); err != nil {
				cancel(err)
			}
		}
		var up atomic.Bool
		model.Once = true
		model.OnUp = func() {
			up.Store(true)
			record("ready " + time.Now().Format(time.RFC3339))
		}
		model.OnDown = func(err error) {
			if up.Load() {
				return // later requests start the model again
			}
			if err != nil && colabgpu.Final(err, untilUp+".lost") {
				record("failed " + err.Error())
			}
			cancel(context.Canceled)
		}
	}
	server := &http.Server{Handler: model.API(addr), ReadHeaderTimeout: 10 * time.Second}
	go func() { cancel(server.Serve(listener)) }()
	fmt.Fprintf(os.Stderr, "fm-colab-gpu: API for this computer: http://%s/v1\n", addr)
	model.Start()
	<-ctx.Done()
	_ = server.Close()
	model.Wait()
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		return cause
	}
	return nil
}
