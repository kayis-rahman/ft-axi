// Package release gives an app's builds their version and build number, from
// its git history alone, checks them before an upload and sets Xcode Cloud's
// next build number. It holds nothing about any app: every iOS and Android
// build of one commit, on any computer, gets the same number and version.
package release

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Repo is an app's git checkout, at the folder that holds VERSION.
type Repo struct {
	Dir string
	// Rev is the commit every answer is about, HEAD when "".
	Rev string
}

func (r Repo) rev() string {
	if r.Rev == "" {
		return "HEAD"
	}
	return r.Rev
}

// git returns what a git command printed. Paths it names are relative to Dir.
func (r Repo) git(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", r.Dir}, args...)...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		why := strings.TrimSpace(errs.String())
		if why == "" {
			why = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), why)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// Version is a MAJOR.MINOR.PATCH version.
type Version [3]int

var versionPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

// ParseVersion reads MAJOR.MINOR.PATCH.
func ParseVersion(s string) (Version, bool) {
	m := versionPattern.FindStringSubmatch(s)
	var v Version
	if m == nil {
		return v, false
	}
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// Compare orders versions.
func (v Version) Compare(w Version) int { return slices.Compare(v[:], w[:]) }

// releaseTag names a released version: a tag with no channel suffix.
func releaseTag(name string) (Version, bool) {
	rest, ok := strings.CutPrefix(name, "v")
	if !ok {
		return Version{}, false
	}
	return ParseVersion(rest)
}

// tags returns the released versions among the tags git lists with filter,
// oldest first.
func (r Repo) tags(filter ...string) ([]Version, error) {
	out, err := r.git(append([]string{"tag", "--list", "v*"}, filter...)...)
	if err != nil {
		return nil, err
	}
	var versions []Version
	for _, name := range lines(out) {
		if v, ok := releaseTag(name); ok {
			versions = append(versions, v)
		}
	}
	slices.SortFunc(versions, Version.Compare)
	return versions, nil
}

// Released returns every released version the repository has a tag for, on any
// branch.
func (r Repo) Released() ([]Version, error) { return r.tags() }

// LastRelease is the tag of the newest released version in the commit's
// history, or "" when there is none.
func (r Repo) LastRelease() (string, error) {
	merged, err := r.tags("--merged", r.rev())
	if err != nil || len(merged) == 0 {
		return "", err
	}
	return "v" + merged[len(merged)-1].String(), nil
}

// Build is what the builds of one commit are called.
type Build struct {
	Version Version
	// Number is the commit's UTC time as YYMMDDHH.
	Number    int
	Commit    string
	Committed time.Time
	// From says which rule gave the version.
	From string
}

// ErrShallow refuses a checkout without the history and tags the version comes
// from: it would answer with an older version and no error.
var ErrShallow = errors.New("the checkout is shallow, so released versions and changes since them are unknown")

// Whole refuses a shallow checkout. Every answer that reads tags or history
// asks it first.
func (r Repo) Whole() error {
	shallow, err := r.git("rev-parse", "--is-shallow-repository")
	if err == nil && shallow == "true" {
		return ErrShallow
	}
	return err
}

// Number answers for the commit. The version follows the kinds of change since
// the last release, as Infinitary's does: the next patch, or the next minor
// after a breaking change. VERSION names the first release, and a higher one there is
// how a person raises the major version. A version tagged on any branch is
// taken, so the answer steps past it by the same kind of change; it does not
// jump to above the highest tag, as an older release line keeps its own numbers.
func (r Repo) Number() (Build, error) {
	var b Build
	if err := r.Whole(); err != nil {
		return b, err
	}
	head, err := r.git("log", "-1", "--format=%H %ct", r.rev())
	if err != nil {
		return b, err
	}
	commit, stamp, _ := strings.Cut(head, " ")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return b, fmt.Errorf("the commit's time %q: %w", stamp, err)
	}
	b.Commit, b.Committed = commit, time.Unix(seconds, 0).UTC()
	if b.Number, err = strconv.Atoi(b.Committed.Format("06010215")); err != nil {
		return b, err
	}
	b.Version, b.From, err = r.version()
	return b, err
}

func (r Repo) version() (Version, string, error) {
	// ./ reads the VERSION of Dir even when it is below the repository's top.
	text, err := r.git("show", r.rev()+":./VERSION")
	if err != nil {
		return Version{}, "", fmt.Errorf("no committed VERSION file: %w", err)
	}
	file, ok := ParseVersion(strings.TrimSpace(text))
	if !ok {
		return Version{}, "", fmt.Errorf("VERSION must be MAJOR.MINOR.PATCH, got %q", strings.TrimSpace(text))
	}
	here, err := r.tags("--points-at", r.rev())
	if err != nil {
		return Version{}, "", err
	}
	if len(here) > 0 {
		v := here[len(here)-1]
		return v, "the release tag on this commit", nil
	}
	last, err := r.LastRelease()
	if err != nil {
		return Version{}, "", err
	}
	next, from, breaking := file, "VERSION, as no release is in its history", false
	if last != "" {
		if breaking, err = r.breakingSince(last); err != nil {
			return Version{}, "", err
		}
		previous, _ := releaseTag(last)
		next, from = previous.after(breaking), "the next patch after "+last
		if breaking {
			from = "the next minor after a breaking change since " + last
		}
		if file.Compare(next) > 0 {
			next, from = file, "VERSION, which is above "+from
		}
	}
	released, err := r.Released()
	if err != nil {
		return Version{}, "", err
	}
	var taken Version
	passed := false
	for slices.Contains(released, next) {
		taken, passed = next, true
		next = next.after(breaking)
	}
	if passed {
		from += fmt.Sprintf(", stepped past v%s, already released", taken)
	}
	return next, from, nil
}

// after is the next minor after a breaking change, else the next patch.
func (v Version) after(breaking bool) Version {
	if breaking {
		return Version{v[0], v[1] + 1, 0}
	}
	v[2]++
	return v
}

var (
	breakingSubject = regexp.MustCompile(`(?m)^[a-z]+(\([^)]*\))?!:`)
	breakingBody    = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE`)
)

func (r Repo) breakingSince(tag string) (bool, error) {
	subjects, err := r.git("log", tag+".."+r.rev(), "--format=%s")
	if err != nil {
		return false, err
	}
	bodies, err := r.git("log", tag+".."+r.rev(), "--format=%b")
	if err != nil {
		return false, err
	}
	return breakingSubject.MatchString(subjects) || breakingBody.MatchString(bodies), nil
}
