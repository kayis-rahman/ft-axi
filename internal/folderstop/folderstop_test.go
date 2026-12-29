package folderstop

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// start runs a detached program, as a server that left its shell's group does.
// The returned channel closes once it has exited.
func start(t *testing.T, dir, script string) <-chan struct{} {
	t.Helper()
	return detach(t, exec.Command("sh", "-c", script), dir)
}

func detach(t *testing.T, cmd *exec.Cmd, dir string) <-chan struct{} {
	t.Helper()
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The program prints once it is set up, so it cannot be listed or signalled
	// before its trap, file or child is in place.
	if _, err := out.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() { _ = cmd.Wait(); close(gone) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-gone })
	return gone
}

func exited(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

func macOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("fm-stop-folder reads open files with macOS's /usr/sbin/lsof")
	}
}

func folder(t *testing.T, names ...string) string {
	t.Helper()
	dir := filepath.Join(append([]string{t.TempDir()}, names...)...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Intent: docs/stop-folder.md: a task's stop ends what runs from its folder and
// nothing of a neighbouring folder.
func TestStopEndsOnlyWhatRunsFromTheFolder(t *testing.T) {
	macOnly(t)
	task := folder(t, "BuildCache", "task1")
	site := filepath.Join(task, "site")
	neighbour := filepath.Join(filepath.Dir(task), "task10")
	for _, d := range []string{site, neighbour} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	server := start(t, site, "echo; exec sleep 60")
	stubborn := start(t, task, "trap '' TERM; sleep 60 & echo; wait")
	other := start(t, neighbour, "echo; exec sleep 60")

	listed, err := Stop(task, true)
	if err != nil {
		t.Fatal(err)
	}
	// The server, the stubborn shell and its child.
	if len(listed.Found) != 3 || listed.Ended != 0 {
		t.Fatalf("dry run found %+v", listed)
	}
	select {
	case <-server:
		t.Fatal("dry run ended a program")
	default:
	}

	if _, err := Stop(task, false); err != nil {
		t.Fatal(err)
	}
	if !exited(server) || !exited(stubborn) {
		t.Fatal("a program still runs from the folder")
	}
	select {
	case <-other:
		t.Fatal("ended a program of the neighbouring folder")
	default:
	}
}

// Intent: docs/stop-folder.md: a program is still ended after its folder is gone.
func TestStopReachesAProgramWhoseFolderWasDeleted(t *testing.T) {
	macOnly(t)
	// The real path, since a folder that is gone can no longer be resolved.
	root, err := filepath.EvalSymlinks(folder(t, "BuildCache"))
	if err != nil {
		t.Fatal(err)
	}
	task := filepath.Join(root, "task1")
	if err := os.Mkdir(task, 0o755); err != nil {
		t.Fatal(err)
	}
	server := start(t, task, "echo; exec sleep 60")
	if err := os.Remove(task); err != nil {
		t.Fatal(err)
	}
	if _, err := Stop(task, false); err != nil {
		t.Fatal(err)
	}
	if !exited(server) {
		t.Fatal("the program outlived its deleted folder")
	}
}

// holdEnv turns the test binary into a program that keeps one file open.
const holdEnv = "FOLDERSTOP_TEST_HOLD"

func TestMain(m *testing.M) {
	if name := os.Getenv(holdEnv); name != "" {
		f, err := os.Open(name)
		if err != nil {
			os.Exit(1)
		}
		fmt.Println()
		time.Sleep(time.Minute)
		f.Close()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func install(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "holder")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func hold(t *testing.T, exe, dir, file string) <-chan struct{} {
	t.Helper()
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), holdEnv+"="+file)
	return detach(t, cmd, dir)
}

// Intent: docs/stop-folder.md: an installed app that only holds a file open in
// the folder is left running and named.
func TestStopLeavesAnInstalledAppThatOnlyHoldsAFile(t *testing.T) {
	macOnly(t)
	// lsof names real paths, and the temporary folder is reached through a link.
	root, err := filepath.EvalSymlinks(folder(t))
	if err != nil {
		t.Fatal(err)
	}
	task := filepath.Join(root, "BuildCache", "task1")
	apps := filepath.Join(root, "Applications")
	tools := filepath.Join(root, "tools")
	for _, d := range []string{task, apps, tools} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(task, "video.mp4")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	was := appFolders
	appFolders = []string{apps + "/"}
	t.Cleanup(func() { appFolders = was })

	app, tool, built := install(t, apps), install(t, tools), install(t, task)
	viewer := hold(t, app, root, file)
	worker := hold(t, app, task, file)
	reader := hold(t, tool, root, file)
	builtHere := hold(t, built, root, os.DevNull)

	said, err := Stop(task, false)
	if err != nil {
		t.Fatal(err)
	}
	if !exited(worker) || !exited(reader) || !exited(builtHere) {
		t.Fatalf("a program that works in, runs from or reads the folder still runs: %+v", said)
	}
	select {
	case <-viewer:
		t.Fatal("ended an app that only held a file open")
	default:
	}
	if len(said.Left) == 0 || said.Ended != 3 {
		t.Fatalf("report does not say what was left and ended: %+v", said)
	}
}

func TestCheckRefusesSharedAndUnrelatedFolders(t *testing.T) {
	for _, bad := range []string{
		"relative/BuildCache/x", "/", "/Users/someone", "/v/BuildCache", "/v/BuildCache/",
		"/v/BuildCache/home", "/v/BuildCache/home/go-build", "/v/BuildCache/x/../home",
	} {
		if _, err := Check(bad); err == nil {
			t.Errorf("Check(%q) accepted it", bad)
		}
	}
	if _, err := Check("/v/BuildCache/72ea5dfc"); err != nil {
		t.Error(err)
	}
}
