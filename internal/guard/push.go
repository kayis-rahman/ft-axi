package guard

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"github.com/kayis-rahman/ft-axi/internal/privatenames"
)

// pushLimit is how long the names check of a push may take. It is under the
// hook's own limit, past which the call would run unchecked.
const pushLimit = 4 * time.Second

// gitValued are git's own options that take the next word as their value.
var gitValued = []string{"-c", "--git-dir", "--work-tree", "--namespace", "--exec-path", "--config-env"}

// gitCommand splits git's arguments into the subcommand and what follows it,
// and the directory -C leaves it in.
func gitCommand(cwd string, args []string) (dir, verb string, rest []string) {
	dir = cwd
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "-C" && i+1 < len(args):
			i++
			if strings.Contains(args[i], unknown) {
				dir = ""
			} else {
				dir = resolveDir(dir, args[i])
			}
		case slices.Contains(gitValued, arg):
			i++
		case !strings.HasPrefix(arg, "-"):
			return dir, arg, args[i+1:]
		}
	}
	return dir, "", nil
}

// makesCommits are the git subcommands that change what a later push sends.
var makesCommits = []string{"am", "cherry-pick", "commit", "merge", "pull", "rebase", "reset", "revert"}

// commits reports whether node holds a command that makes commits.
func commits(node syntax.Node) bool {
	found := false
	syntax.Walk(node, func(node syntax.Node) bool {
		if call, ok := node.(*syntax.CallExpr); ok {
			words := callWords(call)
			if i := slices.IndexFunc(words, func(w string) bool { return path.Base(w) == "git" }); i >= 0 {
				_, verb, _ := gitCommand("", words[i+1:])
				found = found || slices.Contains(makesCommits, verb)
			}
		}
		return !found
	})
	return found
}

// checkGit holds a push to a public repository until its private-name check
// passes. A push from a directory the guard cannot read is let through.
func checkGit(sh shell, args []string) string {
	if sh.names == nil {
		return ""
	}
	dir, verb, rest := gitCommand(sh.cwd, args)
	if verb != "push" || dir == "" {
		return ""
	}
	push, unread, sends := readPush(rest)
	if !sends {
		return ""
	}
	blocked := ""
	switch {
	case sh.committed:
		blocked = "an earlier command on the same line makes commits, which do not exist yet for the private-name check. Run git push on its own."
	case unread:
		blocked = "the private-name check cannot tell what it pushes. Name the remote and branch in plain words."
	}
	ctx, cancel := context.WithTimeout(context.Background(), pushLimit)
	defer cancel()
	return privatenames.Refusal(ctx, *sh.names, dir, push, blocked)
}

// readPush reads the words after `git push`. unread means a remote or revision
// is only fixed at run time; sends is false for a dry run or a deletion, which
// publish nothing.
func readPush(args []string) (push privatenames.Push, unread, sends bool) {
	var words []string
	followTags := false
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "-n" || arg == "--dry-run" || arg == "-d" || arg == "--delete":
			return push, false, false
		case arg == "--all" || arg == "--branches":
			push.Refs = append(push.Refs, "--branches")
		case arg == "--mirror":
			push.Refs = append(push.Refs, "--branches", "--tags")
		case arg == "--tags":
			push.Refs = append(push.Refs, "--tags")
		case arg == "--follow-tags":
			followTags = true
		case arg == "--repo" && i+1 < len(args):
			i++
			push.Remote = args[i]
		case strings.HasPrefix(arg, "--repo="):
			push.Remote = strings.TrimPrefix(arg, "--repo=")
		case arg == "-o" || arg == "--push-option" || arg == "--receive-pack" || arg == "--exec":
			i++
		case !strings.HasPrefix(arg, "-"):
			words = append(words, arg)
		}
	}
	if len(words) > 0 {
		push.Remote, words = words[0], words[1:]
	}
	if strings.Contains(push.Remote, unknown) {
		push.Remote, unread = "?", true
	}
	deletions := 0
	for i := 0; i < len(words); i++ {
		word := strings.TrimPrefix(words[i], "+")
		if word == "tag" && i+1 < len(words) {
			i++
			word = "refs/tags/" + words[i]
		}
		from, to, renamed := strings.Cut(word, ":")
		switch {
		case strings.Contains(word, unknown):
			unread = true
		case from == "":
			deletions++
		default:
			push.Refs = append(push.Refs, from)
			if !renamed {
				to = from
			}
			// HEAD stands for the current branch, whose name is checked.
			if to != "HEAD" {
				push.As = append(push.As, to)
			}
		}
	}
	// It adds tags to what the push sends anyway, the current branch included.
	if followTags {
		if len(push.Refs) == 0 {
			push.Refs = append(push.Refs, "HEAD")
		}
		push.Refs = append(push.Refs, "--tags")
	}
	// A bare `git push` sends HEAD; one that only deletes sends nothing.
	return push, unread, deletions == 0 || len(push.Refs) > 0
}
