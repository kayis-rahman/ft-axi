// Package ftpermit is `ft-axi permit`, which makes macOS ask for the Removable
// Volumes permission while a person is at the screen.
//
// A program started from a terminal borrows the terminal's permissions, so only
// a launchd job makes macOS ask about ft-axi itself.
package ftpermit

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftinstall"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

const (
	label   = "com.kayisrahman.ft-axi.permit"
	wait    = 5 * time.Minute
	allowed = "allowed"
)

// workDrive is the volume that holds the browser cache folder the settings name,
// or "".
func workDrive() string {
	b, err := settings.LoadBrowser()
	if err != nil || b.CacheDir == "" {
		return ""
	}
	return filepath.Dir(b.CacheDir)
}

// Spec is the command's help and the flags it takes. It has no old name.
var Spec = axi.Tool{
	Old:         invocation.Program + " permit",
	Description: "Make macOS ask to let the installed ft-axi use the work drive.",
	Commands: []*axi.Command{{
		Summary:  "start a one-off launchd job that reads the drive as the installed ft-axi, so macOS\nasks whether ft-axi may use it. Run it with a person at this Mac's screen. It waits\nup to 5 minutes and exits 0 only when allowed",
		Flags:    []axi.Flag{{Name: "volume", Value: "<folder>", Def: "", Help: "drive to read (default: the one that holds the browser cache folder in the settings file)"}},
		Examples: []string{"{}"},
	}},
}

// Main runs the command on the words after `permit`.
func Main(args []string) {
	// An interrupt still unloads the job.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, args, wait, os.Stdout)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, wait time.Duration, out io.Writer) int {
	volume := ""
	switch {
	// The job's own command line, which ask writes into its plist.
	case len(args) == 4 && args[0] == "--probe" && args[2] == "--volume":
		if err := probe(args[1], args[3]); err != nil {
			return axi.Fail(out, err)
		}
		return 0
	// A bare run asks, so only other command lines are parsed.
	case len(args) > 0:
		call, code, done := Spec.Parse(args, out)
		if done {
			return code
		}
		volume = call.String("volume")
		// The flag package takes a following flag as the folder.
		if strings.HasPrefix(volume, "-") {
			return axi.Fail(out, axi.Usagef("--volume needs a folder for `%s`", Spec.Name()))
		}
	}
	if volume == "" {
		volume = workDrive()
	}
	if volume == "" {
		return axi.Fail(out, axi.Usagef("--volume is needed: the settings file names no browser cache folder"))
	}
	// launchd starts the job in /, where a relative folder would name another one.
	volume, err := filepath.Abs(volume)
	if err != nil {
		return axi.Fail(out, err)
	}
	answer, err := ask(ctx, volume, wait)
	if err != nil {
		return axi.Fail(out, err)
	}
	var d toon.Doc
	if answer != allowed {
		d.Field("drive", "not allowed")
		d.Field("volume", volume)
		d.Field("reason", answer)
		d.List("help", "turn ft-axi on in System Settings, Privacy & Security, Files & Folders, then run `"+Spec.Name()+"` again")
		fmt.Fprint(out, d.String())
		return 1
	}
	d.Field("drive", "allowed")
	d.Field("volume", volume)
	fmt.Fprint(out, d.String())
	return 0
}

// probe reads the volume, which blocks while macOS asks, and records the answer.
func probe(result, volume string) error {
	answer := allowed
	if _, err := os.ReadDir(volume); err != nil {
		answer = err.Error()
	}
	// Renamed into place so the waiting command never reads half an answer.
	if err := os.WriteFile(result+".new", []byte(answer), 0o600); err != nil {
		return err
	}
	return os.Rename(result+".new", result)
}

// ask runs probe as a launchd job of the installed program and returns what it
// recorded.
func ask(ctx context.Context, volume string, wait time.Duration) (string, error) {
	program, err := ftinstall.Path()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(program); err != nil {
		return "", (&axi.Error{Code: 1, Message: "ft-axi is not installed: " + err.Error()}).With("run `ft-axi install` first")
	}
	work, err := os.MkdirTemp("", "ft-axi-permit-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	result, plist := filepath.Join(work, "result"), filepath.Join(work, label+".plist")
	if err := os.WriteFile(plist, job(program, "permit", "--probe", result, "--volume", volume), 0o600); err != nil {
		return "", err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	bootout := func() { _ = exec.Command("launchctl", "bootout", domain+"/"+label).Run() }
	bootout() // a run that was killed can leave its job loaded
	if out, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, plist).CombinedOutput(); err != nil {
		return "", fmt.Errorf("launchctl bootstrap: %w: %s", err, strings.TrimSpace(string(out)))
	}
	defer bootout()
	fmt.Fprintf(os.Stderr, "waiting up to %s: answer the macOS prompt on this Mac's screen\n", wait)
	deadline := time.After(wait)
	for {
		answer, err := os.ReadFile(result)
		if err == nil {
			return string(answer), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline:
			return fmt.Sprintf("no answer within %s", wait), nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// job is a launchd job that runs command once, as soon as it is loaded.
func job(command ...string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + label + `</string>
  <key>ProgramArguments</key>
  <array>`)
	for _, word := range command {
		b.WriteString("<string>")
		_ = xml.EscapeText(&b, []byte(word)) // a bytes.Buffer takes every write
		b.WriteString("</string>")
	}
	b.WriteString(`</array>
  <key>RunAtLoad</key><true/>
</dict>
</plist>
`)
	return b.Bytes()
}
