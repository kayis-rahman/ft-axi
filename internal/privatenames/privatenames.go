// Package privatenames looks for a Mac's private names in what a push would
// publish. The names are in a file on that Mac and nowhere in this module, and
// nothing here prints one: a finding names its line in the list instead.
package privatenames

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// List is the private names, ready to search for.
type List []name

type name struct {
	line int
	re   *regexp.Regexp
}

// Load reads the list: one name a line, blank lines and # comments skipped. A
// file that is missing or holds no name is an error, so that a check never
// passes for having nothing to look for.
func Load(path string) (List, error) {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, rest)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the private-name list %s is missing", path)
	}
	if err != nil {
		return nil, fmt.Errorf("the private-name list cannot be read: %w", err)
	}
	var list List
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		list = append(list, name{i + 1, regexp.MustCompile("(?i)" + regexp.QuoteMeta(straighten(line)))})
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("the private-name list %s holds no name", path)
	}
	return list, nil
}

// straighten makes a typed apostrophe and a typographic one the same.
func straighten(s string) string { return strings.ReplaceAll(s, "’", "'") }

// find returns text with each listed name starred out, and the list lines of
// the names it held. A name counts only as a whole word, so a short one does
// not match inside a longer, unrelated one.
func (l List) find(text string) (masked string, lines []int) {
	masked = straighten(text)
	for _, n := range l {
		var out strings.Builder
		last := 0
		for _, at := range n.re.FindAllStringIndex(masked, -1) {
			before, _ := utf8.DecodeLastRuneInString(masked[:at[0]])
			after, _ := utf8.DecodeRuneInString(masked[at[1]:])
			if wordRune(before) || wordRune(after) {
				continue
			}
			out.WriteString(masked[last:at[0]])
			out.WriteString("***")
			last = at[1]
		}
		if last > 0 {
			out.WriteString(masked[last:])
			masked = out.String()
			lines = append(lines, n.line)
		}
	}
	return masked, lines
}

// wordRune is false for utf8.RuneError, which stands for either end of a text.
func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// Finding is one place a listed name would be published.
type Finding struct {
	Commit string // short hash, "" for a pushed ref's own name
	Where  string // file, file:line, "message", "author", "tag message" or "ref name"
	Line   int    // the name's line in the list
}

func (f Finding) String() string {
	at := f.Where
	if f.Commit != "" {
		at = f.Commit + " " + at
	}
	return fmt.Sprintf("%s (list line %d)", at, f.Line)
}

// Push is what one push would publish.
type Push struct {
	Remote string   // a remote's name or an address; "" for the branch's own
	Refs   []string // revisions pushed, or --branches and --tags; none means HEAD
	As     []string // names the refs get there; none means the current branch's
}

type scan struct {
	list     List
	found    []Finding
	reported map[Finding]bool
}

func (s *scan) line(commit, where, text string) {
	_, lines := s.list.find(text)
	for _, n := range lines {
		masked, _ := s.list.find(where)
		f := Finding{commit, masked, n}
		if !s.reported[f] {
			s.reported[f] = true
			s.found = append(s.found, f)
		}
	}
}

// Outgoing searches the commits of p that the remote does not have, by its
// tracking branches: their messages, authors, file names and added lines, and
// the names the refs get there. commits is how many were read.
func Outgoing(ctx context.Context, dir string, p Push, list List) (found []Finding, commits int, err error) {
	remote := p.Remote
	if remote == "" {
		remote = defaultRemote(ctx, dir)
	}
	refs := p.Refs
	if len(refs) == 0 {
		refs = []string{"HEAD"}
	}
	as := p.As
	if len(as) == 0 {
		// A detached HEAD has no branch name to publish.
		if branch, err := git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
			as = []string{strings.TrimSpace(branch)}
		}
	}
	s := &scan{list: list, reported: map[Finding]bool{}}
	for _, n := range as {
		s.line("", "ref name", n)
	}
	tagged := refs
	if slices.Contains(refs, "--tags") {
		out, err := git(ctx, dir, "for-each-ref", "--format=%(refname)", "refs/tags")
		if err != nil {
			return nil, 0, err
		}
		tags := strings.Fields(out)
		for _, tag := range tags {
			s.line("", "ref name", tag)
		}
		tagged = append(tags, refs...)
	}
	for _, ref := range tagged {
		if kind, err := git(ctx, dir, "cat-file", "-t", ref); err == nil && strings.TrimSpace(kind) == "tag" {
			tag, err := git(ctx, dir, "cat-file", "-p", ref)
			if err != nil {
				return nil, 0, err
			}
			s.line("", "tag message", tag)
		}
	}
	args := []string{"-c", "core.quotePath=false", "-c", "log.showSignature=false", "log",
		"--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--text", "-p",
		// A merge's own additions are what it changed while resolving conflicts.
		"--diff-merges=remerge",
		"--src-prefix=a/", "--dst-prefix=b/", "--format=%x01%h%n%an <%ae>%n%cn <%ce>%n%B%x02"}
	args = append(args, refs...)
	// Only the destination's own branches are known to be public already: a
	// commit that another remote holds may still be private.
	if known := tracking(ctx, dir, remote); len(known) > 0 {
		args = append(args, "--not")
		for _, r := range known {
			args = append(args, "--remotes="+r)
		}
	}
	log, err := git(ctx, dir, append(args, "--")...)
	if err != nil {
		return nil, 0, err
	}
	commits = s.log(log)
	return s.found, commits, nil
}

var hunk = regexp.MustCompile(`^@@ -\S+ \+(\d+)`)

// log reads git log's output in the format Outgoing asks for.
func (s *scan) log(out string) (commits int) {
	var commit, path string
	header, number := 0, 0
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "\x01"):
			commit, path, header, number = line[1:], "", 1, 0
			commits++
		case header == 1 || header == 2:
			s.line(commit, "author", line)
			header++
		case header == 3:
			if line, last := strings.CutSuffix(line, "\x02"); last {
				s.line(commit, "message", line)
				header = 0
			} else {
				s.line(commit, "message", line)
			}
		case strings.HasPrefix(line, "diff --git "):
			path, number = line[strings.LastIndex(line, " b/")+3:], 0
			s.line(commit, path, path)
		case strings.HasPrefix(line, "@@ "):
			if m := hunk.FindStringSubmatch(line); m != nil {
				number, _ = strconv.Atoi(m[1])
			}
		case number > 0 && strings.HasPrefix(line, "+"):
			s.line(commit, path+":"+strconv.Itoa(number), line[1:])
			number++
		case number > 0 && strings.HasPrefix(line, " "):
			number++
		}
	}
	return commits
}

// Public reports whether a push to remote from dir goes to one of repos. An
// empty remote is the branch's own, and "?" one the caller could not read,
// which counts when any remote of dir is public.
func Public(ctx context.Context, dir, remote string, repos []string) bool {
	var remotes []string
	switch remote {
	case "":
		remotes = []string{defaultRemote(ctx, dir)}
	case "?":
		all, err := git(ctx, dir, "remote")
		if err != nil {
			return false
		}
		remotes = strings.Fields(all)
	default:
		remotes = []string{remote}
	}
	for _, r := range remotes {
		addresses := r
		if isRemote(ctx, dir, r) {
			out, err := git(ctx, dir, "remote", "get-url", "--push", "--all", r)
			if err != nil {
				continue
			}
			addresses = out
		}
		for _, address := range strings.Fields(addresses) {
			address = normalize(address)
			if slices.ContainsFunc(repos, func(repo string) bool {
				repo = strings.ToLower(repo)
				return strings.HasSuffix(address, "/"+repo) || strings.HasSuffix(address, ":"+repo)
			}) {
				return true
			}
		}
	}
	return false
}

func normalize(address string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(address, "/"), ".git"))
}

// tracking names the remotes whose branches show what a push to remote finds
// there already: remote itself, or for an address each remote that fetches from
// it and pushes nowhere else. A remote with another push address may track a
// private repository, so it vouches for nothing pushed by address.
func tracking(ctx context.Context, dir, remote string) []string {
	if isRemote(ctx, dir, remote) {
		return []string{remote}
	}
	// git rewrites a typed address by url.insteadOf, as it does a remote's.
	address, err := git(ctx, dir, "ls-remote", "--get-url", remote)
	if err != nil {
		return nil
	}
	all, err := git(ctx, dir, "remote")
	if err != nil {
		return nil
	}
	var known []string
	for _, r := range strings.Fields(all) {
		fetch, fetchErr := git(ctx, dir, "remote", "get-url", r)
		push, pushErr := git(ctx, dir, "remote", "get-url", "--push", "--all", r)
		if fetchErr == nil && pushErr == nil && push == fetch &&
			normalize(strings.TrimSpace(fetch)) == normalize(strings.TrimSpace(address)) {
			known = append(known, r)
		}
	}
	return known
}

// refusals is how many places a refusal names; the command lists them all.
const refusals = 10

// Refusal is why a push from dir must not run, or "" to let it run. A push to
// another repository is none of its business. blocked, when not empty, is why
// the push cannot be checked from the command line that holds it.
func Refusal(ctx context.Context, rules settings.PrivateNames, dir string, p Push, blocked string) string {
	const refused = "fm-guard refused this push: "
	if err := rules.Valid(); err != nil {
		return refused + err.Error() + " (docs/settings.md)."
	}
	if !Public(ctx, dir, p.Remote, rules.Repos) {
		return ""
	}
	if blocked != "" {
		return refused + blocked
	}
	list, err := Load(rules.List)
	if err != nil {
		return refused + err.Error() + ". Put the list back before pushing to a public repository."
	}
	found, _, err := Outgoing(ctx, dir, p, list)
	if ctx.Err() != nil {
		return refused + "the private-name check ran out of time. Run `ft-axi names check`, then push from your own terminal."
	}
	if err != nil {
		return refused + "the private-name check could not read it: " + err.Error()
	}
	if len(found) == 0 {
		return ""
	}
	var places []string
	for _, f := range found[:min(len(found), refusals)] {
		places = append(places, f.String())
	}
	return refused + fmt.Sprintf("it would publish a private name (%d found): %s. Rewrite those commits, then run `ft-axi names check`.", len(found), strings.Join(places, "; "))
}

// defaultRemote is where `git push` with no remote goes.
func defaultRemote(ctx context.Context, dir string) string {
	branch, _ := git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch = strings.TrimSpace(branch)
	for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
		if value, err := git(ctx, dir, "config", "--get", key); err == nil {
			return strings.TrimSpace(value)
		}
	}
	return "origin"
}

func isRemote(ctx context.Context, dir, name string) bool {
	all, err := git(ctx, dir, "remote")
	return err == nil && slices.Contains(strings.Fields(all), name)
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		reason, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
		return "", fmt.Errorf("git %s: %s", args[0], reason)
	}
	return string(out), err
}
