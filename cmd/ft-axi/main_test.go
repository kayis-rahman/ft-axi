package main

// Intent, from the approved plan's first part: one program holds the eleven
// tools as `ft-axi <area> <action>`, run by an old name (a link to it) it does
// what that tool did, and launch agents and task-close stops keep working.

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// build makes ft-axi in a folder of its own, where an earlier build left a
// program under an old name, and links the old names to it.
func build(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "ft-axi"), ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "fm-sim"), []byte("an earlier build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, dir, "ft-axi", "", "link"); code != 0 {
		t.Fatalf("link exited %d: %s", code, out)
	}
	return dir
}

// run runs a program of dir with an empty home and no PATH, so that no tool can
// reach a sign-in, a running session or another program.
func run(t *testing.T, dir, name, stdin string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(filepath.Join(dir, name), args...)
	cmd.Env = []string{"HOME=" + dir, "PATH=", "TMPDIR=" + dir}
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return out.String(), cmd.ProcessState.ExitCode()
}

func TestOldNamesAndAreasReachTheSameTool(t *testing.T) {
	dir := build(t)
	const sleep = `{"tool_name":"Bash","tool_input":{"command":"sleep 600"}}`
	for _, c := range []struct{ old, area string }{
		{"fm-sim", "sim"},
		{"fm-brave-profile", "browser"},
		{"fm-colab-gpu", "colab"},
		{"fm-line-free", "memory"},
		{"fm-stop-folder", "stop-folder"},
		{"fm-sheet", "sheet"},
		{"fm-outside", "outside"},
		{"fm-cache", "cache"},
		{"fm-stats", "stats"},
		{"fm-nightly-timer", "timer nightly"},
		{"fm-stores-timer", "timer stores"},
		{"fm-testlab-timer", "timer testlab"},
		{"fm-guard", "guard"},
	} {
		// Each name's help names what was typed, and is otherwise the same.
		byName, code := run(t, dir, c.old, "", "--help")
		byArea, areaCode := run(t, dir, "ft-axi", "", append(strings.Fields(c.area), "--help")...)
		if code != 0 || areaCode != 0 || !strings.Contains(byName, "Usage: "+c.old) || !strings.Contains(byArea, "Usage: ft-axi "+c.area) {
			t.Errorf("%s --help exited %d with %.120q; ft-axi %s exited %d", c.old, code, byName, c.area, areaCode)
		}
		if got := strings.ReplaceAll(byArea, "ft-axi "+c.area, c.old); got != byName {
			t.Errorf("ft-axi %s --help is %.300q, unlike %s's %.300q", c.area, byArea, c.old, byName)
		}
	}
	for _, args := range [][]string{{"fm-guard"}, {"ft-axi", "guard"}} {
		out, code := run(t, dir, args[0], sleep, args[1:]...)
		if code != 0 || !strings.HasPrefix(out, `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",`) {
			t.Errorf("%v exited %d with %q", args, code, out)
		}
	}
}

// Intent: every command refuses a flag or command it does not know, by either
// name, with exit 2 and a structured error, before it does anything.
func TestEveryCommandRefusesAnUnknownFlag(t *testing.T) {
	dir := build(t)
	before := listing(t, dir)
	for _, c := range slices.Concat(tools, late) {
		for _, command := range c.spec.Commands {
			args := append(strings.Fields(c.area), strings.Fields(command.Name)...)
			args = append(args, "--no-such-flag")
			out, code := run(t, dir, "ft-axi", "", args...)
			if code != 2 || !strings.HasPrefix(out, "error: unknown flag --no-such-flag for ") {
				t.Errorf("ft-axi %v exited %d with %.200q", args, code, out)
			}
		}
	}
	out, code := run(t, dir, "ft-axi", "", "no-such-area")
	if code != 2 || !strings.HasPrefix(out, `error: "unknown command \"no-such-area\" for `) {
		t.Errorf("ft-axi no-such-area exited %d with %q", code, out)
	}
	if after := listing(t, dir); after != before {
		t.Errorf("a refused command changed the home folder:\n%s\nfrom\n%s", after, before)
	}
}

// listing names every file under dir.
func listing(t *testing.T, dir string) string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		names = append(names, path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(names, "\n")
}

// Intent: run with nothing, ft-axi shows what this Mac holds now with its path
// and description, and changes nothing.
func TestTheHomeViewReadsThisMacAndChangesNothing(t *testing.T) {
	dir := build(t)
	settingstest.Write(t, dir, settingstest.Example())
	before := listing(t, dir)
	out, code := run(t, dir, "ft-axi", "")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	for _, want := range []string{
		"bin: ~/ft-axi\ndescription: ",
		"sim:\n  lease: none\n",
		"browsers_up: ",
		"nightly_timer:\n  installed: false\n",
		"stores_timer:\n  installed: false\n",
		"testlab_timer:\n  installed: false\n",
		"update_timer:\n  installed: false\n",
		"health_timer:\n  installed: false\n",
		"flow_credits: 0 recorded\n",
		"private_names:\n  check: \"off: no guard.private_names section in the settings file\"\n",
		fmt.Sprintf("areas[%d]{area,old_name}:\n  sim,fm-sim\n", len(tools)+len(late)),
		"  names,none\n",
		"cache,fm-cache\n",
		"  health,none\n",
		"  flow walk,none\n",
		"  flow,none\n",
		"  release,none\n",
		"  ci,none\n",
		"  test,none\n",
		"  codespace,none\n",
		"  timer update,none\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if help, _ := run(t, dir, "ft-axi", "", "--help"); !strings.Contains(help, "\n  timer update   none\n") {
		t.Errorf("the help does not list the update timer:\n%s", help)
	}
	if after := listing(t, dir); after != before {
		t.Errorf("the home view changed the home folder:\n%s\nfrom\n%s", after, before)
	}
}

// Intent: -v, -V and --version each print the version alone, for the program and
// for a tool in it.
func TestVersionFlags(t *testing.T) {
	dir := build(t)
	want, _ := run(t, dir, "ft-axi", "", "--version")
	if want == "" || strings.Count(want, "\n") != 1 || strings.Contains(want, ":") {
		t.Fatalf("--version printed %q", want)
	}
	for _, args := range [][]string{{"ft-axi", "-v"}, {"ft-axi", "-V"}, {"ft-axi", "sim", "--version"}, {"fm-stats", "-v"}} {
		if out, code := run(t, dir, args[0], "", args[1:]...); code != 0 || out != want {
			t.Errorf("%v exited %d with %q, want %q", args, code, out, want)
		}
	}
}

// Intent: the colabjobs helper and its old name are retired from ft-axi, so an earlier link to ft-axi is removed and nothing offers them.
func TestTheColabjobsHelperAndNameAreRetired(t *testing.T) {
	dir := build(t)
	if _, err := os.Lstat(filepath.Join(dir, "colabjobs")); !os.IsNotExist(err) {
		t.Errorf("colabjobs was linked by build: %v", err)
	}
	if err := os.Symlink("ft-axi", filepath.Join(dir, "colabjobs")); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, dir, "ft-axi", "", "link"); code != 0 {
		t.Fatalf("link exited %d: %s", code, out)
	}
	if _, err := os.Lstat(filepath.Join(dir, "colabjobs")); !os.IsNotExist(err) {
		t.Errorf("a stale colabjobs link remained: %v", err)
	}
	for _, args := range [][]string{{"ft-axi", "colabjobs"}, {"ft-axi", "colabjobs", "serve"}, {"ft-axi", "colabjobs", "--help"}} {
		out, code := run(t, dir, args[0], "", args[1:]...)
		if code != 2 || !strings.Contains(out, `unknown command \"colabjobs`) {
			t.Errorf("%v exited %d: %s", args, code, out)
		}
	}
	for _, args := range [][]string{{"ft-axi"}, {"ft-axi", "--help"}, {"ft-axi", "skill"}} {
		out, code := run(t, dir, args[0], "", args[1:]...)
		if code != 0 || strings.Contains(out, "colabjobs") {
			t.Errorf("%v exited %d and still offers the retired helper: %s", args, code, out)
		}
	}
}

// Intent: the committed skill file is what the commands say now.
func TestTheSkillFileIsCurrent(t *testing.T) {
	dir := build(t)
	out, code := run(t, dir, "ft-axi", "", "skill")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	committed, err := os.ReadFile("../../skills/ft-axi/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(committed) != out {
		t.Error("skills/ft-axi/SKILL.md is stale: run `bin/ft-axi skill > skills/ft-axi/SKILL.md`")
	}
}

// A launch agent runs `<program> tick`, so the program it records has to reach
// the same timer again.
func TestATimersLaunchAgentRunsThatTimerAgain(t *testing.T) {
	if runtime.GOOS != "darwin" {
		// Linux reports a linked program by the file the link names, so an old
		// name would be recorded as ft-axi.
		t.Skip("launch agents are macOS only")
	}
	dir := build(t)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"fm-testlab-timer", []string{"plist"},
			"<array><string>" + dir + "/fm-testlab-timer</string><string>tick</string></array>"},
		{"fm-nightly-timer", []string{"plist"},
			"<array><string>" + dir + "/fm-nightly-timer</string><string>tick</string></array>"},
		{"fm-stores-timer", []string{"plist"},
			"<array><string>" + dir + "/fm-stores-timer</string><string>tick</string></array>"},
		{"ft-axi", []string{"timer", "stores", "plist"},
			"<array><string>" + dir + "/ft-axi</string><string>timer</string><string>stores</string><string>tick</string></array>"},
		{"ft-axi", []string{"timer", "testlab", "plist"},
			"<array><string>" + dir + "/ft-axi</string><string>timer</string><string>testlab</string><string>tick</string></array>"},
		{"ft-axi", []string{"timer", "nightly", "plist"},
			"<array><string>" + dir + "/ft-axi</string><string>timer</string><string>nightly</string><string>tick</string></array>"},
	} {
		out, code := run(t, dir, c.name, "", c.args...)
		if code != 0 || !strings.Contains(out, c.want) {
			t.Errorf("%s %v exited %d without %s:\n%s", c.name, c.args, code, c.want, out)
		}
	}
}

// One program registers every picture format its tools read; the Colab jobs
// still take only the two they took.
func TestAColabJobStillRefusesAGIF(t *testing.T) {
	dir := build(t)
	input := filepath.Join(dir, "in.gif")
	f, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(gif.Encode(f, image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black}), nil), f.Close()); err != nil {
		t.Fatal(err)
	}
	out, code := run(t, dir, "fm-colab-gpu", "", "mesh", "--owner", "test", "--input", input, "--out", filepath.Join(dir, "mesh.glb"))
	if code != 1 || !strings.Contains(out, "is not a PNG or JPEG image") {
		t.Errorf("a GIF exited %d with %q", code, out)
	}
}

// link replaces files, so a mistyped one must change nothing.
func TestLinkRefusesArguments(t *testing.T) {
	dir := build(t)
	if err := os.Remove(filepath.Join(dir, "fm-guard")); err != nil {
		t.Fatal(err)
	}
	if _, code := run(t, dir, "ft-axi", "", "link", "--dry-run"); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if _, err := os.Lstat(filepath.Join(dir, "fm-guard")); !os.IsNotExist(err) {
		t.Errorf("fm-guard was linked: %v", err)
	}
}

// install and permit change the Mac, so a mistyped one must stop at once.
func TestInstallAndPermitRefuseArguments(t *testing.T) {
	dir := build(t)
	for _, args := range [][]string{{"install", "--dry-run"}, {"permit", "--dry-run"}} {
		out, code := run(t, dir, "ft-axi", "", args...)
		if code != 2 || !strings.HasPrefix(out, "error: unknown flag --dry-run for ") {
			t.Errorf("%v exited %d: %s", args, code, out)
		}
	}
}
