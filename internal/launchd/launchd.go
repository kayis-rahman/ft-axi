// Package launchd loads the timers' launch agents.
package launchd

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
)

// Plist returns a launchd agent that runs `command tick` every five minutes. A
// short interval, not a calendar time, so a sleeping Mac catches up on wake.
func Plist(label, logPath string, command []string) string {
	return PlistAction(label, logPath, "tick", 300, command)
}

// PlistAction returns a launchd agent that runs command action every interval
// seconds, and logs to logPath.
func PlistAction(label, logPath, action string, interval int, command []string) string {
	return PlistWords(label, logPath, interval, append(slices.Clone(command), action))
}

// PlistWords returns a launchd agent that runs command every interval seconds,
// and logs to logPath.
func PlistWords(label, logPath string, interval int, command []string) string {
	var words strings.Builder
	for _, word := range command {
		words.WriteString("<string>")
		_ = xml.EscapeText(&words, []byte(word)) // a strings.Builder takes every write
		words.WriteString("</string>")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>%s</array>
  <key>StartInterval</key><integer>%d</integer>
  <key>RunAtLoad</key><true/>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, label, words.String(), interval, logPath, logPath)
}

// Paths returns the command that runs this tool again and the log file called
// name.
func Paths(name string) (command []string, logp string) {
	bin, words, _ := invocation.Command()
	bin, _ = filepath.Abs(bin)
	home, _ := os.UserHomeDir()
	return append([]string{bin}, words...), filepath.Join(home, "Library", "Logs", name+".log")
}

func file(label string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

func domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

// Install writes the agent for command, loads it and returns its file.
func Install(label, logPath string, command []string) (string, error) {
	return InstallAction(label, logPath, "tick", 300, command)
}

// InstallAction writes the agent that runs command action every interval
// seconds, loads it and returns its file.
func InstallAction(label, logPath, action string, interval int, command []string) (string, error) {
	words := append(slices.Clone(command), action)
	return InstallWords(label, logPath, interval, words)
}

// InstallWords writes the agent that runs words every interval seconds, loads
// it and returns its file.
func InstallWords(label, logPath string, interval int, words []string) (string, error) {
	binary := words[0]
	// A task worktree is deleted when its task closes, which would leave the
	// job failing silently at every run.
	if strings.Contains(binary, "/worktrees/") {
		return "", fmt.Errorf("refusing to install from a worktree (%s): build into the kept checkout and run install from there", binary)
	}
	f := file(label)
	if err := os.WriteFile(f, []byte(PlistWords(label, logPath, interval, words)), 0o644); err != nil {
		return "", err
	}
	_ = exec.Command("launchctl", "bootout", domain()+"/"+label).Run()
	if out, err := exec.Command("launchctl", "bootstrap", domain(), f).CombinedOutput(); err != nil {
		return "", fmt.Errorf("launchctl bootstrap: %v: %s", err, out)
	}
	return f, nil
}

// Installed reports whether the agent's file is on this Mac.
func Installed(label string) bool {
	_, err := os.Stat(file(label))
	return err == nil
}

// Uninstall unloads and removes the agent, and says whether there was one.
func Uninstall(label string) (bool, error) {
	_ = exec.Command("launchctl", "bootout", domain()+"/"+label).Run()
	err := os.Remove(file(label))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}
