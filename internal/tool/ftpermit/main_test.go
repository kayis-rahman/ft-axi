package ftpermit

// Intent, from the approved plan's signed-install part: permit makes the
// installed ft-axi itself read the drive from a launchd job, and exits 0 only
// when that read was allowed.
//
// `launchctl` is a stand-in that runs the job's command line, and the installed
// ft-axi is this test binary, so the real probe runs. A folder without read
// permission stands in for a drive macOS refuses.

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "launchctl":
		os.Exit(launchctl(os.Args[1:]))
	case "ft-axi":
		if len(os.Args) < 2 || os.Args[1] != "permit" {
			os.Exit(99)
		}
		os.Exit(run(context.Background(), os.Args[2:], time.Second, os.Stdout))
	}
	os.Exit(m.Run())
}

// launchctl logs its call and, on bootstrap, runs the job as launchd would.
func launchctl(args []string) int {
	log, err := os.OpenFile(os.Getenv("STANDIN_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(log, args[0])
	log.Close()
	if args[0] != "bootstrap" || os.Getenv("STANDIN_IDLE") != "" {
		return 0
	}
	data, err := os.ReadFile(args[2])
	if err != nil {
		panic(err)
	}
	var plist struct {
		Command []string  `xml:"dict>array>string"`
		RunNow  *struct{} `xml:"dict>true"`
	}
	if err := xml.Unmarshal(data, &plist); err != nil || plist.RunNow == nil {
		return 5
	}
	job := exec.Command(plist.Command[0], plist.Command[1:]...)
	job.Dir = "/"
	_ = job.Run() // launchd does not report how the job ended
	return 0
}

// scratch installs ft-axi under a new HOME and returns the launchctl log.
func scratch(t *testing.T) (log string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bin, standIns := filepath.Join(root, "home", ".local", "bin"), filepath.Join(root, "stand-ins")
	for dir, name := range map[string]string{bin: "ft-axi", standIns: "launchctl"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(self, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	log = filepath.Join(root, "launchctl.log")
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("PATH", standIns)
	t.Setenv("STANDIN_LOG", log)
	return log
}

func permit(wait time.Duration, args ...string) (string, int) {
	var out bytes.Buffer
	code := run(context.Background(), args, wait, &out)
	return out.String(), code
}

func calls(t *testing.T, log string) string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// The job is unloaded before, in case an earlier run left it, and after.
const loadedOnce = "bootout\nbootstrap\nbootout\n"

func TestPermitReportsWhetherTheJobCouldReadTheDrive(t *testing.T) {
	for _, c := range []struct {
		name string
		mode os.FileMode
		code int
		want string
	}{
		{"allowed", 0o755, 0, "drive: allowed\n"},
		{"refused", 0, 1, "drive: not allowed\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.mode == 0 && os.Geteuid() == 0 {
				t.Skip("root reads a folder whatever its mode")
			}
			log := scratch(t)
			// A name the plist has to escape.
			volume := filepath.Join(t.TempDir(), "Extra drive <&>")
			if err := os.Mkdir(volume, c.mode); err != nil {
				t.Fatal(err)
			}
			out, code := permit(time.Minute, "--volume", volume)
			if code != c.code || !strings.HasPrefix(out, c.want) || !strings.Contains(out, volume) {
				t.Errorf("exit %d: %s", code, out)
			}
			if c.mode == 0 && !strings.Contains(out, "permission denied") {
				t.Errorf("no reason: %s", out)
			}
			if got := calls(t, log); got != loadedOnce {
				t.Errorf("launchctl ran %q", got)
			}
		})
	}
}

func TestPermitGivesUpWhenNobodyAnswers(t *testing.T) {
	log := scratch(t)
	t.Setenv("STANDIN_IDLE", "1")
	out, code := permit(200*time.Millisecond, "--volume", t.TempDir())
	if code != 1 || !strings.Contains(out, "reason: no answer within 200ms") {
		t.Errorf("exit %d: %s", code, out)
	}
	if got := calls(t, log); got != loadedOnce {
		t.Errorf("launchctl ran %q", got)
	}
}

func TestPermitLoadsNothingUnlessItCanAsk(t *testing.T) {
	log := scratch(t)
	for _, args := range [][]string{{"--dry-run"}, {"--volume"}, {"--volume", "--help"}} {
		if out, code := permit(time.Second, args...); code != 2 {
			t.Errorf("%v exited %d: %s", args, code, out)
		}
	}
	t.Setenv("HOME", t.TempDir())
	if out, code := permit(time.Second); code != 2 || !strings.Contains(out, "--volume") {
		t.Errorf("no drive named anywhere: exit %d: %s", code, out)
	}
	if out, code := permit(time.Second, "--volume", t.TempDir()); code != 1 || !strings.Contains(out, "ft-axi install") {
		t.Errorf("not installed: exit %d: %s", code, out)
	}
	if got := calls(t, log); got != "" {
		t.Errorf("launchctl ran %q", got)
	}
}

// Intent: with no --volume, permit reads the drive that holds the browser cache
// in the settings file.
func TestPermitReadsTheSettingsDrive(t *testing.T) {
	scratch(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	drive := t.TempDir()
	s := settingstest.Example()
	s.Browser.CacheDir = filepath.Join(drive, "offload")
	settingstest.Write(t, home, s)
	out, code := permit(time.Minute)
	if code != 0 || !strings.Contains(out, drive) {
		t.Errorf("exit %d: %s", code, out)
	}
}
