// Package axi holds what every tool does the same way for an agent that
// runs it (github.com/kunchenguid/axi): it refuses what it does not know before
// doing anything, writes errors to stdout as TOON with exit status 1 or 2, and
// answers --help, --version and a bare run.
package axi

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Flag is one flag of a command. Def gives its type: string, bool, int, int64,
// float64, time.Duration, or []string for a flag given once
// per value.
type Flag struct {
	Name  string
	Value string // placeholder in help, empty for a bool
	Def   any
	Help  string
}

// Command is one action of a tool.
type Command struct {
	Name    string // "tab open"; empty for a tool with a single action
	Args    string // "<profile> [url]"
	Summary string
	Flags   []Flag
	// Examples and Summary may write {} for the name the tool was run by.
	Examples []string
	Min, Max int // how many arguments it takes; Max -1 has no limit
	// Passthrough leaves everything after the flags alone: it is another
	// program's command line.
	Passthrough bool
	Hidden      bool
	// Hints answers a flag a person is likely to try with what to use instead.
	Hints map[string]string
}

// Tool is a tool's command table, the one source of its help, its refusals, its
// home view and its part of SKILL.md.
type Tool struct {
	Old         string // the name the tool had as a program of its own
	Description string
	Commands    []*Command
	Notes       string // more help, after the commands
	// Live writes what this Mac holds for the tool right now, reading only and
	// costing nothing.
	Live func(d *toon.Doc)
}

// Call is a command line that passed its command's checks.
type Call struct {
	Tool    *Tool
	Command *Command
	Args    []string
	flags   *flag.FlagSet
}

func (c *Call) value(name string) any { return c.flags.Lookup(name).Value.(flag.Getter).Get() }

func (c *Call) String(name string) string          { return c.value(name).(string) }
func (c *Call) Bool(name string) bool              { return c.value(name).(bool) }
func (c *Call) Int(name string) int                { return c.value(name).(int) }
func (c *Call) Int64(name string) int64            { return c.value(name).(int64) }
func (c *Call) Float(name string) float64          { return c.value(name).(float64) }
func (c *Call) Duration(name string) time.Duration { return c.value(name).(time.Duration) }
func (c *Call) Strings(name string) []string       { return c.value(name).([]string) }

// list keeps every value of a repeated flag, as one may hold a comma.
type list []string

func (l *list) String() string     { return strings.Join(*l, ", ") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }
func (l *list) Get() any           { return []string(*l) }

// Given reports whether the flag was on the command line.
func (c *Call) Given(name string) bool {
	given := false
	c.flags.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}

// Name is what the person typed to reach the tool.
func (t *Tool) Name() string { return invocation.Name(t.Old) }

func (t *Tool) fill(s string) string { return strings.ReplaceAll(s, "{}", t.Name()) }

// Parse checks a command line. When done is true the answer is already written
// to out and the caller exits with code, having done nothing else.
func (t *Tool) Parse(args []string, out io.Writer) (call *Call, code int, done bool) {
	switch {
	case len(args) == 0:
		fmt.Fprint(out, t.Home())
		return nil, 0, true
	case len(args) == 1 && IsVersion(args[0]):
		fmt.Fprintln(out, Version())
		return nil, 0, true
	case isHelp(args[0]) || args[0] == "help":
		fmt.Fprint(out, t.Help())
		return nil, 0, true
	}
	cmd, rest := t.command(args)
	if cmd == nil {
		// `fm-brave-profile tab --help` asks about a group of actions.
		if len(args) > 1 && isHelp(args[len(args)-1]) {
			fmt.Fprint(out, t.Help())
			return nil, 0, true
		}
		return nil, Fail(out, Usagef("unknown command %q for `%s`", t.typed(args), t.Name()).
			With("commands: "+strings.Join(t.names(), ", ")+"; `"+t.Name()+" --help` explains them")), true
	}
	call, err := t.parse(cmd, rest)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(out, t.CommandHelp(cmd))
		return nil, 0, true
	case err != nil:
		return nil, Fail(out, err), true
	}
	return call, 0, false
}

func isHelp(a string) bool { return a == "-h" || a == "-help" || a == "--help" }

// command finds the command the first words name, the longest name first.
func (t *Tool) command(args []string) (*Command, []string) {
	if len(t.Commands) == 1 && t.Commands[0].Name == "" {
		return t.Commands[0], args
	}
	var found *Command
	words := 0
	for _, c := range t.Commands {
		name := strings.Fields(c.Name)
		if len(name) > words && len(args) >= len(name) && slices.Equal(args[:len(name)], name) {
			found, words = c, len(name)
		}
	}
	return found, args[words:]
}

func (t *Tool) names() []string {
	var names []string
	for _, c := range t.Commands {
		if !c.Hidden {
			names = append(names, c.Name)
		}
	}
	return names
}

// path is the words that run the command.
func (t *Tool) path(c *Command) string { return strings.TrimSpace(t.Name() + " " + c.Name) }

func (t *Tool) parse(cmd *Command, args []string) (*Call, error) {
	fs := flag.NewFlagSet(cmd.Name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	for _, f := range cmd.Flags {
		switch d := f.Def.(type) {
		case string:
			fs.String(f.Name, d, "")
		case bool:
			fs.Bool(f.Name, d, "")
		case int:
			fs.Int(f.Name, d, "")
		case int64:
			fs.Int64(f.Name, d, "")
		case float64:
			fs.Float64(f.Name, d, "")
		case time.Duration:
			fs.Duration(f.Name, d, "")
		case []string:
			fs.Var(new(list), f.Name, "")
		default:
			return nil, fmt.Errorf("flag %s has no type", f.Name)
		}
	}
	var positional []string
	if cmd.Passthrough {
		if err := fs.Parse(args); err != nil {
			return nil, t.flagError(cmd, err)
		}
		positional = fs.Args()
	} else {
		// Flags are taken before and after the arguments, up to a "--".
		var after []string
		if i := slices.Index(args, "--"); i >= 0 {
			args, after = args[:i], args[i+1:]
		}
		for {
			if err := fs.Parse(args); err != nil {
				return nil, t.flagError(cmd, err)
			}
			if fs.NArg() == 0 {
				break
			}
			positional, args = append(positional, fs.Arg(0)), fs.Args()[1:]
		}
		positional = append(positional, after...)
	}
	if len(positional) < cmd.Min || cmd.Max >= 0 && len(positional) > cmd.Max {
		what := "missing an argument"
		if cmd.Max >= 0 && len(positional) > cmd.Max {
			what = fmt.Sprintf("unexpected argument %q", positional[cmd.Max])
		}
		return nil, Usagef("%s for `%s`", what, t.path(cmd)).With("usage: " + t.usageLine(cmd))
	}
	return &Call{Tool: t, Command: cmd, Args: positional, flags: fs}, nil
}

func (t *Tool) flagError(cmd *Command, err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	name, unknown := strings.CutPrefix(err.Error(), "flag provided but not defined: -")
	if !unknown {
		return Usagef("%s for `%s`", err, t.path(cmd)).With("usage: " + t.usageLine(cmd))
	}
	var valid []string
	for _, f := range cmd.Flags {
		valid = append(valid, dashed(f.Name))
	}
	help := "valid flags for `" + t.path(cmd) + "`: none (--help always allowed)"
	if len(valid) > 0 {
		help = "valid flags for `" + t.path(cmd) + "`: " + strings.Join(valid, ", ") + " (--help always allowed)"
	}
	e := Usagef("unknown flag %s for `%s`", dashed(name), t.path(cmd))
	if hint := cmd.Hints[name]; hint != "" {
		e.With(t.fill(hint))
	}
	return e.With(help)
}

// dashed writes a flag as its help does: one dash for a single letter.
func dashed(name string) string {
	if len(name) == 1 {
		return "-" + name
	}
	return "--" + name
}

func (t *Tool) usageLine(c *Command) string {
	line := t.path(c)
	if c.Passthrough {
		if len(c.Flags) > 0 {
			line += " [flags]"
		}
		return line + " -- " + c.Args
	}
	if c.Args != "" {
		line += " " + c.Args
	}
	if len(c.Flags) > 0 {
		line += " [flags]"
	}
	return line
}

// CommandHelp is one action's reference.
func (t *Tool) CommandHelp(c *Command) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: %s\n\n%s\n", t.usageLine(c), t.fill(c.Summary))
	if len(c.Flags) > 0 {
		b.WriteString("\nFlags:\n")
		for _, f := range c.Flags {
			name := dashed(f.Name)
			if f.Value != "" {
				name += " " + f.Value
			}
			def := ""
			if d := fmt.Sprint(f.Def); f.Value != "" && d != "" && d != "0" && d != "0s" && d != "[]" {
				def = " (default " + d + ")"
			}
			fmt.Fprintf(&b, "  %-20s %s%s\n", name, t.fill(f.Help), def)
		}
	}
	if len(c.Examples) > 0 {
		b.WriteString("\nExamples:\n")
		for _, e := range c.Examples {
			fmt.Fprintf(&b, "  %s\n", t.fill(e))
		}
	}
	return b.String()
}

// Help is the tool's reference: its actions and notes.
func (t *Tool) Help() string {
	if len(t.Commands) == 1 && t.Commands[0].Name == "" {
		help := t.CommandHelp(t.Commands[0])
		if t.Notes != "" {
			help += "\n" + t.fill(t.Notes)
		}
		return help
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: %s <command> [flags]\n\n%s\n\nCommands:\n", t.Name(), t.Description)
	for _, c := range t.Commands {
		if !c.Hidden {
			fmt.Fprintf(&b, "  %s\n      %s\n", t.usageLine(c), strings.ReplaceAll(t.fill(c.Summary), "\n", "\n      "))
		}
	}
	fmt.Fprintf(&b, "\n`%s <command> --help` lists a command's flags.\n", t.Name())
	if t.Notes != "" {
		b.WriteString("\n" + t.fill(t.Notes))
	}
	return b.String()
}

// Home is what a bare run shows: what the tool is, what this Mac holds for it
// now, and what to run next.
func (t *Tool) Home() string {
	var d toon.Doc
	d.Field("bin", Bin())
	d.Field("description", t.Description)
	if t.Live != nil {
		t.Live(&d)
	}
	var rows [][]any
	for _, c := range t.Commands {
		if !c.Hidden {
			summary := strings.ReplaceAll(t.fill(c.Summary), "\n", " ")
			rows = append(rows, []any{t.usageLine(c), summary})
		}
	}
	d.Table("commands", "none", []string{"run", "what"}, rows)
	d.List("help", "Run `"+t.Name()+" --help` for every command and its flags")
	return d.String()
}

// Bin is this program's path, with the home folder written as ~.
func Bin() string {
	exe, err := os.Executable()
	if err != nil {
		return invocation.Program
	}
	// Under an old name the link is what was run.
	if invocation.ByOldName() {
		if link := filepath.Join(filepath.Dir(exe), filepath.Base(os.Args[0])); exists(link) {
			exe = link
		}
	}
	return Tilde(exe)
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// Tilde writes a path under the home folder from ~.
func Tilde(path string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return "~" + string(filepath.Separator) + rest
		}
	}
	return path
}

// IsVersion reports whether the argument asks for the version.
func IsVersion(a string) bool { return a == "-v" || a == "-V" || a == "--version" }

// Version is the build's own version, which Go stamps from the commit.
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// Error is a failure and what to do about it. Code is the exit status: 1 for a
// failure, 2 for a command line that was wrong, when nothing was done.
type Error struct {
	Code    int
	Message string
	Help    []string
}

func (e *Error) Error() string { return e.Message }

// With adds a line of help.
func (e *Error) With(help ...string) *Error {
	e.Help = append(e.Help, help...)
	return e
}

// Usagef is a wrong command line.
func Usagef(format string, args ...any) *Error {
	return &Error{Code: 2, Message: fmt.Sprintf(format, args...)}
}

// errorLimit keeps another program's output, which some errors quote, from
// filling the answer.
const errorLimit = 600

// Fail writes err to out, where the agent reads, and returns the exit status.
// A message that is cut goes to stderr whole.
func Fail(out io.Writer, err error) int {
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Code: 1, Message: err.Error()}
	}
	message, cut := Truncate(e.Message, errorLimit)
	if cut {
		fmt.Fprintln(os.Stderr, e.Message)
	}
	var d toon.Doc
	d.Field("error", message)
	if len(e.Help) > 0 {
		d.List("help", e.Help...)
	}
	fmt.Fprint(out, d.String())
	return e.Code
}

// Truncate cuts a long text to limit characters and says how long it was.
func Truncate(s string, limit int) (string, bool) {
	r := []rune(s)
	if len(r) <= limit {
		return s, false
	}
	return fmt.Sprintf("%s... (truncated, %d chars total)", string(r[:limit]), len(r)), true
}
