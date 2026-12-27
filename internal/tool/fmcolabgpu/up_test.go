package fmcolabgpu

import (
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// Intent: an agent's first request starts the server when it is not running,
// and the server holds the GPU for 15 idle minutes.
func TestUpStartsOneServerAndLeavesItRunning(t *testing.T) {
	upTwice(t, "fm-colab-gpu", nil, "chat --api")
}

// The approved plan keeps detached runs working in the one program: started as
// `ft-axi colab up`, the server is started through the colab area too.
func TestUpThroughFtAxiStartsItsServerThroughTheColabArea(t *testing.T) {
	upTwice(t, "ft-axi", []string{"colab"}, "colab chat --api")
}

// upTwice builds the program as name, runs up twice and checks that one server,
// started with the words in server, is left running.
func upTwice(t *testing.T, name string, area []string, server string) {
	t.Helper()
	dir := t.TempDir()
	settingstest.Write(t, dir, settingstest.Example())
	program := filepath.Join(dir, name)
	if out, err := exec.Command("go", "build", "-o", program, "../../../cmd/ft-axi").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(free.Addr().(*net.TCPAddr).Port)
	free.Close()
	state := filepath.Join(dir, "state")
	pid := func() int {
		data, _ := os.ReadFile(filepath.Join(state, "api-"+port+".pid"))
		n, _ := strconv.Atoi(string(data))
		return n
	}
	t.Cleanup(func() {
		if n := pid(); n > 0 {
			_ = syscall.Kill(n, syscall.SIGTERM)
		}
	})
	up := func() {
		t.Helper()
		cmd := exec.Command(program, append(area, "up", "--api", port)...)
		// No Colab here: the server stays up although no runtime can be had.
		cmd.Env = append(os.Environ(), "HOME="+dir, "FM_COLAB_GPU_STATE="+state, "FM_COLAB_BIN=false")
		// Output returns only once nothing holds the pipe, the server included.
		out, err := cmd.Output()
		if err != nil || string(out) != "none\n" {
			t.Fatalf("up printed %q: %v", out, err)
		}
		res, err := http.Get("http://127.0.0.1:" + port + "/v1/models")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if body, _ := io.ReadAll(res.Body); !strings.Contains(string(body), "example-model") {
			t.Fatalf("the server lists %s", body)
		}
	}

	up()
	first := pid()
	command, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(first)).Output()
	if err != nil || !strings.Contains(string(command), server) || !strings.Contains(string(command), "--idle 15m0s") {
		t.Errorf("the server runs as %q: %v", command, err)
	}
	up()
	if pid() != first {
		t.Errorf("a second up replaced server %d with %d", first, pid())
	}
}
