// Package guard decides whether a shell command line sleeps too long, could sign
// in to Apple or, where the settings ask, runs kept Python or pushes a private
// name to a public repository.
package guard

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// MaxSleep is the shortest single sleep that is refused.
const MaxSleep = 2 * time.Minute

const (
	pythonReason = "fm-guard refused Python that would be kept. Write it in Go; inline Python (-c or stdin) and a throwaway script outside a repository are allowed."
	sleepReason  = "fm-guard refused a sleep of 2 minutes or more. End the turn and let a completion notice or check-back wake you, or run a waiting loop as a background call."
	// Apple sign-ins need the account owner's yes for each one.
	ascReason      = "fm-guard refused asc without " + noAutoLogin + "=1: without it asc signs in to Apple again with the saved password when its web session has ended. Run it as " + noAutoLogin + "=1 asc …, and if asc then finds no session, ask the account's owner before any sign-in."
	ascLoginReason = "fm-guard refused an Apple sign-in: asc web auth login and asc cloudkit console login use the saved password even with " + noAutoLogin + "=1. Ask the account's owner, who runs it in their own terminal."
)

// noAutoLogin is asc's switch that keeps every command but its two logins on the
// cached web session.
const noAutoLogin = "ASC_WEB_NO_AUTO_LOGIN"

// maxDepth bounds how far `bash -c` strings inside one another are read.
const maxDepth = 5

var pythonName = regexp.MustCompile(`^(i?python|pypy)[0-9.]*$`)

// wrapper describes a program that runs another program named in its arguments.
type wrapper struct {
	valued string // space-separated options that take the next word as their value
	skip   int    // words of its own that come before the program
}

var wrappers = map[string]wrapper{
	"builtin":    {},
	"caffeinate": {valued: "-t -w"},
	"command":    {},
	"env":        {valued: "-u -C -P -S"},
	"exec":       {valued: "-a"},
	"gtimeout":   {valued: "-s -k --signal --kill-after", skip: 1},
	"nice":       {valued: "-n"},
	"nohup":      {},
	"stdbuf":     {valued: "-i -o -e"},
	"sudo":       {valued: "-u -g -h -p -C -D -r -t -U"},
	"time":       {valued: "-f -o"},
	"timeout":    {valued: "-s -k --signal --kill-after", skip: 1},
	"xargs":      {valued: "-I -J -n -P -L -R -E -s -a -d"},
}

// runners start a program only after their `run` subcommand.
var runners = map[string]string{
	"conda":  "-n -p --name --prefix",
	"pipenv": "",
	"poetry": "-C -P",
	"uv":     "--with --with-editable --with-requirements --python -p --project --directory --env-file --group --extra --package",
}

// unknown stands for a part of a word that the shell only fixes at run time.
const unknown = "\uFFFD"

// Check returns why the command line is refused, or "" to let it run. cwd is
// the directory the call runs in, used to tell a script kept in a repository
// from a throwaway one outside it; when empty the guard uses its own directory.
// A line it cannot parse, and a program or argument it cannot read, is let
// through: the guard must never stop a command it does not understand. A push to
// a public repository is the exception: once the guard reads where it goes, it
// refuses what it cannot check.
//
// A background call may sleep: it holds no turn, and waits that retry every few
// minutes run that way. The other rules hold either way. The Python rule and the
// private-name check hold only where rules asks for them.
func Check(cwd, command string, background bool, rules settings.Guard) string {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	return check(shell{cwd: resolvePath(cwd), refusePython: rules.RefusePython, names: rules.PrivateNames}, command, background, 0)
}

// shell is what the guard knows of the shell a command runs in.
type shell struct {
	cwd          string // "" when unknown
	noAutoLogin  bool   // asc's switch is exported with a value asc reads as on
	refusePython bool
	names        *settings.PrivateNames
	committed    bool // an earlier command on the line makes commits
}

func check(sh shell, command string, background bool, depth int) string {
	if depth > maxDepth {
		return ""
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return ""
	}
	return checkStmts(&sh, file.Stmts, background, depth)
}

// checkStmts evaluates commands in order so a `cd` or `export` changes what
// the commands after it see, as in the shell. An empty cwd means the directory
// is unknown, so a relative script path cannot be placed; a refusal is kept only
// for paths it can see.
func checkStmts(sh *shell, stmts []*syntax.Stmt, background bool, depth int) string {
	for _, stmt := range stmts {
		if reason := checkStmt(sh, stmt, background, depth); reason != "" {
			return reason
		}
	}
	return ""
}

func checkStmt(sh *shell, stmt *syntax.Stmt, background bool, depth int) string {
	// After the statement, so a command is judged by what ran before it.
	defer func() { sh.committed = sh.committed || commits(stmt) }()
	switch cmd := stmt.Cmd.(type) {
	case *syntax.BinaryCmd:
		switch cmd.Op {
		case syntax.AndStmt, syntax.OrStmt:
			if reason := checkStmt(sh, cmd.X, background, depth); reason != "" {
				return reason
			}
			return checkStmt(sh, cmd.Y, background, depth)
		}
	case *syntax.Subshell:
		// A subshell's cd or export does not reach the shell it runs in.
		inner := *sh
		return checkStmts(&inner, cmd.Stmts, background, depth)
	case *syntax.Block:
		return checkStmts(sh, cmd.Stmts, background, depth)
	case *syntax.CallExpr:
		// A background command runs in a subshell, so it changes nothing here.
		if !stmt.Background {
			sh.follow(cmd)
		}
	case *syntax.DeclClause:
		if !stmt.Background && cmd.Variant.Value == "export" {
			sh.export(cmd.Args)
		}
	}
	return checkNode(*sh, stmt, background, depth)
}

// follow applies what a command changes for the commands after it.
func (sh *shell) follow(call *syntax.CallExpr) {
	words := callWords(call)
	switch {
	case len(words) == 0:
		// An assignment on its own reaches programs only if already exported.
		sh.noAutoLogin = sh.noAutoLogin && sh.assigned(call.Assigns).noAutoLogin
	case path.Base(words[0]) == "cd":
		sh.cwd = afterCD(sh.cwd, words[1:])
	case words[0] == "unset" && slices.Contains(words[1:], noAutoLogin):
		sh.noAutoLogin = false
	}
}

func (sh *shell) export(args []*syntax.Assign) {
	removing := false
	for _, arg := range args {
		value := ""
		if arg.Value != nil {
			value = literal(arg.Value)
		}
		switch {
		case arg.Name == nil && strings.HasPrefix(value, "-"):
			removing = removing || strings.Contains(value, "n")
		case arg.Name == nil:
			*sh = sh.set(value)
		case arg.Name.Value != noAutoLogin:
		case removing:
			sh.noAutoLogin = false
		case !arg.Naked:
			sh.noAutoLogin = readsAsOn(value)
		}
	}
}

// assigned is the shell a command with these leading assignments runs in.
func (sh shell) assigned(assigns []*syntax.Assign) shell {
	for _, assign := range assigns {
		if assign.Name != nil && assign.Name.Value == noAutoLogin {
			sh.noAutoLogin = assign.Value != nil && readsAsOn(literal(assign.Value))
		}
	}
	return sh
}

// set applies one NAME=value word, as env and a quoted export take it.
func (sh shell) set(word string) shell {
	if name, value, ok := strings.Cut(word, "="); ok && name == noAutoLogin {
		sh.noAutoLogin = readsAsOn(value)
	}
	return sh
}

// readsAsOn matches the values asc takes as switching a setting on.
func readsAsOn(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// checkNode checks every command inside node, without changing the shell: a
// pipeline, loop, conditional or function may not run, and its cd or export
// cannot be counted on by the commands after it.
func checkNode(sh shell, node syntax.Node, background bool, depth int) string {
	reason := ""
	syntax.Walk(node, func(node syntax.Node) bool {
		if call, ok := node.(*syntax.CallExpr); ok && reason == "" {
			reason = checkWords(sh.assigned(call.Assigns), callWords(call), background, depth)
		}
		return reason == ""
	})
	return reason
}

func callWords(call *syntax.CallExpr) []string {
	words := make([]string, len(call.Args))
	for i, word := range call.Args {
		words[i] = literal(word)
	}
	return words
}

// afterCD is the directory a `cd` leaves the shell in, or "" when the guard
// cannot read it: cd - jumps to a directory the line does not name, and a
// target with a shell expansion is only fixed at run time.
func afterCD(cwd string, args []string) string {
	rest := args
	for len(rest) > 0 {
		arg := rest[0]
		if arg == "--" {
			rest = rest[1:]
			break
		}
		if arg == "-L" || arg == "-P" || arg == "-e" || arg == "-@" {
			rest = rest[1:]
			continue
		}
		break
	}
	if len(rest) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return resolveDir(cwd, home)
	}
	if len(rest) != 1 || rest[0] == "-" || rest[0] == "" || strings.Contains(rest[0], unknown) {
		return ""
	}
	return resolveDir(cwd, rest[0])
}

// resolveDir is dir made absolute from base, with symlinks resolved when it
// exists; "" stays unknown if base is unknown and dir is not absolute.
func resolveDir(base, dir string) string {
	if strings.HasPrefix(dir, "~") {
		if dir != "~" && !strings.HasPrefix(dir, "~/") {
			return ""
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/"))
	}
	if !filepath.IsAbs(dir) {
		if base == "" {
			return ""
		}
		dir = filepath.Join(base, dir)
	}
	return resolvePath(dir)
}

func resolvePath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return p
}

// literal is a word's text with each expansion as unknown, so "$VENV/bin/python"
// still names its program.
func literal(word *syntax.Word) string {
	var text strings.Builder
	var add func(parts []syntax.WordPart, quoted bool)
	add = func(parts []syntax.WordPart, quoted bool) {
		for _, part := range parts {
			switch part := part.(type) {
			case *syntax.Lit:
				text.WriteString(unescape(part.Value, quoted))
			case *syntax.SglQuoted:
				text.WriteString(part.Value)
			case *syntax.DblQuoted:
				add(part.Parts, true)
			default:
				text.WriteString(unknown)
			}
		}
	}
	add(word.Parts, false)
	return text.String()
}

// unescape drops the backslashes a shell would, so `\python` reads as python.
func unescape(value string, quoted bool) string {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+1 < len(value) && (!quoted || strings.IndexByte("$`\"\\\n", value[i+1]) >= 0) {
			i++
			if value[i] == '\n' {
				continue
			}
		}
		out.WriteByte(value[i])
	}
	return out.String()
}

func checkWords(sh shell, words []string, background bool, depth int) string {
	if len(words) == 0 || words[0] == "" {
		return ""
	}
	name, args := path.Base(words[0]), words[1:]
	switch {
	case pythonName.MatchString(name):
		if !sh.refusePython {
			return ""
		}
		return checkPython(sh.cwd, args)
	case strings.HasSuffix(name, ".py"):
		if sh.refusePython && keptScript(sh.cwd, words[0]) {
			return pythonReason
		}
		return ""
	case name == "sleep" || name == "gsleep":
		if !background && sleepFor(args) >= MaxSleep.Seconds() {
			return sleepReason
		}
		return ""
	case name == "git":
		return checkGit(sh, args)
	case name == "asc":
		return checkASC(sh.noAutoLogin, args)
	case name == "eval":
		return check(sh, strings.Join(args, " "), background, depth+1)
	case name == "sh" || name == "bash" || name == "zsh" || name == "dash":
		return check(sh, inlineScript(args), background, depth+1)
	case name == "find":
		for i, arg := range args {
			if arg == "-exec" || arg == "-execdir" {
				if reason := checkWords(sh, args[i+1:], background, depth); reason != "" {
					return reason
				}
			}
		}
		return ""
	case name == "infinitary-load-axi" || name == "fm-sim" || name == "ft-axi" && len(args) > 0 && args[0] == "sim":
		for i, arg := range args {
			if arg == "--" {
				return checkWords(sh, args[i+1:], background, depth)
			}
		}
		return ""
	}
	if valued, ok := runners[name]; ok {
		rest := afterOptions(args, valued)
		if len(rest) == 0 || rest[0] != "run" {
			return ""
		}
		return checkWords(sh, afterOptions(rest[1:], valued), background, depth)
	}
	wrap, ok := wrappers[name]
	if !ok {
		return ""
	}
	// `command -v x` only looks x up.
	if name == "command" && len(args) > 0 && (args[0] == "-v" || args[0] == "-V") {
		return ""
	}
	rest := afterOptions(args, wrap.valued)
	if name == "env" {
		if envDrops(args[:len(args)-len(rest)]) {
			sh.noAutoLogin = false
		}
		for len(rest) > 0 && strings.Contains(rest[0], "=") {
			sh, rest = sh.set(rest[0]), rest[1:]
		}
	}
	if len(rest) <= wrap.skip {
		return ""
	}
	return checkWords(sh, rest[wrap.skip:], background, depth)
}

// envDrops reports whether env's options keep noAutoLogin from the program:
// -i or - starts it with an empty environment, and -u removes one variable.
func envDrops(options []string) bool {
	for i, option := range options {
		if option == "-" {
			return true
		}
		if strings.HasPrefix(option, "--") || !strings.HasPrefix(option, "-") {
			continue
		}
	letters:
		for j := 1; j < len(option); j++ {
			switch option[j] {
			case 'i':
				return true
			case 'u':
				value := option[j+1:]
				if value == "" && i+1 < len(options) {
					value = options[i+1]
				}
				if value == noAutoLogin {
					return true
				}
				break letters
			}
		}
	}
	return false
}

// checkASC keeps asc from signing in to Apple with the saved password unasked.
// Every call must carry the switch, not a list of the commands that use a web
// session, since a later asc may add one.
func checkASC(noAutoLoginSet bool, args []string) string {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		return ""
	}
	var words []string
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			words = append(words, arg)
		}
	}
	// Padded so a match is whole words, wherever root flag values put it.
	command := " " + strings.Join(words, " ") + " "
	switch {
	case strings.Contains(command, " web auth login "), strings.Contains(command, " cloudkit console login "):
		return ascLoginReason
	case !noAutoLoginSet:
		return ascReason
	}
	return ""
}

// pythonMode is what a Python invocation runs, read from its own options.
type pythonMode int

const (
	pythonStdin pythonMode = iota
	pythonInline
	pythonModule
	pythonScript
	pythonUnreadable
)

// checkPython lets a throwaway Python script run, so code passed inline or on
// stdin, and a script outside any repository, runs. Python that would be kept,
// a module or a script inside a repository, is refused,
// and a form the guard cannot read is let through like everything else.
func checkPython(cwd string, args []string) string {
	mode, script := pythonRun(args)
	switch mode {
	case pythonModule:
		return pythonReason
	case pythonScript:
		if keptScript(cwd, script) {
			return pythonReason
		}
	}
	return ""
}

// pythonRun reads Python's leading options to find what it runs: inline code
// with -c, a module with -m, a script file, or stdin. Options that take a value
// (-W, -X, --check-hash-based-pycs) consume it; an option it does not know
// leaves the run unreadable, so the call is let through.
func pythonRun(args []string) (pythonMode, string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-":
			return pythonStdin, ""
		case arg == "--":
			if i+1 < len(args) {
				return pythonScript, args[i+1]
			}
			return pythonStdin, ""
		case strings.HasPrefix(arg, "--"):
			name, _, attached := strings.Cut(arg, "=")
			switch name {
			case "--version", "--help":
			case "--check-hash-based-pycs":
				if !attached && i+1 < len(args) {
					i++
				}
			default:
				return pythonUnreadable, ""
			}
		case strings.HasPrefix(arg, "-"):
			for j := 1; j < len(arg); j++ {
				switch arg[j] {
				case 'c':
					return pythonInline, ""
				case 'm':
					return pythonModule, ""
				case 'W', 'X':
					if j == len(arg)-1 && i+1 < len(args) {
						i++
					}
					j = len(arg)
				}
			}
		default:
			return pythonScript, arg
		}
	}
	return pythonStdin, ""
}

// keptScript reports whether a Python script would be kept: its path, with
// symlinks and a leading ~ resolved, is inside a git repository. A path the
// guard cannot read or one outside every repository is throwaway.
func keptScript(cwd, script string) bool {
	if script == "" || strings.Contains(script, unknown) {
		return false
	}
	if strings.HasPrefix(script, "~") {
		if script != "~" && !strings.HasPrefix(script, "~/") {
			return false
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		script = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(script, "~"), "/"))
	}
	if !filepath.IsAbs(script) {
		if cwd == "" {
			return false
		}
		script = filepath.Join(cwd, script)
	}
	script = resolvePath(script)
	for dir := filepath.Dir(script); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		if parent := filepath.Dir(dir); parent == dir {
			return false
		}
	}
}

// afterOptions drops the leading options, with the values of those that take one.
func afterOptions(args []string, valued string) []string {
	takes := strings.Fields(valued)
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		option := args[0]
		args = args[1:]
		if option == "--" {
			break
		}
		if wantsNext(option, takes) && len(args) > 0 {
			args = args[1:]
		}
	}
	return args
}

// wantsNext reports whether the word after option is its value. In a cluster
// such as -Eu, the first letter that takes a value takes the rest of the
// cluster, or the next word when nothing is left.
func wantsNext(option string, takes []string) bool {
	if strings.HasPrefix(option, "--") {
		return slices.Contains(takes, option)
	}
	for i := 1; i < len(option); i++ {
		if slices.Contains(takes, "-"+option[i:i+1]) {
			return i == len(option)-1
		}
	}
	return false
}

// inlineScript is the string a shell was given with -c, or "". The string is
// the first word after all the options, some of which take a value.
func inlineScript(args []string) string {
	inline := false
	for len(args) > 0 && (strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[0], "+")) {
		option := args[0]
		args = args[1:]
		if option == "--" {
			break
		}
		if strings.HasPrefix(option, "--") {
			if (option == "--rcfile" || option == "--init-file") && len(args) > 0 {
				args = args[1:]
			}
			continue
		}
		inline = inline || option[0] == '-' && strings.Contains(option, "c")
		if last := option[len(option)-1]; (last == 'o' || last == 'O') && len(args) > 0 {
			args = args[1:]
		}
	}
	if !inline || len(args) == 0 {
		return ""
	}
	return args[0]
}

// sleepFor adds up sleep's arguments in seconds, as GNU and BSD sleep do. An
// argument the line does not fix counts as nothing.
func sleepFor(args []string) float64 {
	units := map[byte]float64{'s': 1, 'm': 60, 'h': 3600, 'd': 86400}
	total := 0.0
	for _, arg := range args {
		unit := 1.0
		if n := len(arg); n > 0 {
			if u, ok := units[arg[n-1]]; ok {
				unit, arg = u, arg[:n-1]
			}
		}
		if value, err := strconv.ParseFloat(arg, 64); err == nil && value > 0 {
			total += value * unit
		}
	}
	return total
}
