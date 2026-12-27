package launchd

import (
	"io"

	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// InstallCommand is a timer's install: it loads the agent that runs tick
// every five minutes and says where.
func InstallCommand(out io.Writer, label, logName string) error {
	return InstallActionCommand(out, label, logName, "tick", 300)
}

// InstallActionCommand is a timer's install for another action and interval.
func InstallActionCommand(out io.Writer, label, logName, action string, interval int) error {
	command, logp := Paths(logName)
	f, err := InstallAction(label, logp, action, interval, command)
	if err != nil {
		return err
	}
	return say(out, "installed "+f)
}

// UninstallCommand is a timer's uninstall.
func UninstallCommand(out io.Writer, label string) error {
	removed, err := Uninstall(label)
	if err != nil {
		return err
	}
	if !removed {
		return say(out, "not installed (no-op)")
	}
	return say(out, "removed")
}

func say(out io.Writer, what string) error {
	var d toon.Doc
	d.Field("timer", what)
	_, err := io.WriteString(out, d.String())
	return err
}
