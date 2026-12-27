package fmbraveprofile

import (
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
	"github.com/kayis-rahman/ft-axi/internal/settings"
)

var ownerFlag = axi.Flag{Name: "owner", Value: "<key>", Def: "", Help: "task or script that owns the tab (required)"}

var newTabFlags = []axi.Flag{
	ownerFlag,
	{Name: "keep", Def: false, Help: "leave the tab open at task end"},
	{Name: "pid", Value: "<n>", Def: 0, Help: "outside a task: the script's process id"},
}

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-brave-profile",
	Description: "Start Brave on a kept sign-in profile and track which task opened each tab, so those tabs close when it ends.",
	Live:        live,
	Commands: []*axi.Command{
		{Name: "start", Args: "<profile>", Min: 1, Max: 1, Summary: "start Brave on the profile, or reuse it, and print its CDP URL",
			Flags:    []axi.Flag{{Name: "headed", Def: false, Help: "open a visible window; the default is headless"}},
			Examples: []string{"{} start work", "{} start work --headed"}},
		{Name: "url", Args: "<profile>", Min: 1, Max: 1, Summary: "print the CDP URL of the Brave holding the profile, else of its listed port",
			Examples: []string{"{} url work"}},
		{Name: "status", Summary: "show which profiles have a running Brave, and its port", Examples: []string{"{} status"}},
		{Name: "label", Args: "[profile...]", Max: -1, Summary: "set the window name and colour of closed profiles (default: all)",
			Examples: []string{"{} label", "{} label work"}},
		{Name: "tab open", Args: "<profile> [url]", Min: 1, Max: 2, Flags: newTabFlags,
			Summary: "open a background tab and print its id", Examples: []string{"{} tab open work https://example.com --owner TASK-1"}},
		{Name: "tab add", Args: "<profile> <id>", Min: 2, Max: 2, Flags: newTabFlags,
			Summary: "record a tab your driver made", Examples: []string{"{} tab add work <id> --owner TASK-1"}},
		{Name: "tab keep", Args: "<id>", Min: 1, Max: 1, Flags: []axi.Flag{ownerFlag},
			Summary: "leave the tab open when the owner ends", Examples: []string{"{} tab keep <id> --owner TASK-1"}},
		{Name: "tab close", Args: "<id>", Min: 1, Max: 1, Flags: []axi.Flag{ownerFlag},
			Summary: "close the tab and its popups", Examples: []string{"{} tab close <id> --owner TASK-1"}},
		{Name: "tab list", Flags: []axi.Flag{ownerFlag}, Summary: "show the owner's tabs", Examples: []string{"{} tab list --owner TASK-1"}},
		{Name: "tab close-all", Flags: []axi.Flag{ownerFlag},
			Summary:  "end the owner's agent-browser session, then close its unkept tabs and their popups",
			Examples: []string{"{} tab close-all --owner TASK-1"}},
	},
	Notes: `A task passes its task key as --owner; its first tab registers close-all to run when the task ends.
A script outside a task passes --pid with its own process id and closes its tabs itself; once that
process is gone, a later tab command closes its unkept tabs.
Only listed tabs and popups they opened are closed. A blank tab is opened before a profile's last one
closes, and no browser is quit.

The profiles, their ports, labels and cache folder are in the settings file; status lists them.
A launch keeps the profile's Cache and Code Cache in that cache folder when its drive is mounted.
A profile open in Brave is skipped by label. start also applies the label before it launches a profile that is not running.
`,
}

// use loads the settings' profiles.
func use() error {
	b, err := settings.LoadBrowser()
	if err != nil {
		return err
	}
	braveprofile.Use(b)
	return nil
}

// known refuses a profile name before anything is done with it.
func known(name string) error {
	if _, ok := braveprofile.Profiles[name]; !ok {
		return axi.Usagef("unknown profile %q", name).With("profiles: " + strings.Join(braveprofile.Names(), ", "))
	}
	return nil
}
