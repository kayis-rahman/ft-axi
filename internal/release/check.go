package release

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/outside"
)

// Store is what is known of one store's builds.
type Store struct {
	Platform string // "ios" or "android"
	// Highest is the highest build number the store holds, 0 when it holds none.
	Highest int
	// Unknown says why Highest could not be told, and is "" when it could.
	Unknown string
	// Released is the version on sale, "" when none is known.
	Released string
}

var storeNames = map[string]string{"App Store": "ios", "Google Play": "android"}

// Saved reads what the stores timer last saved of one app, from its snapshot
// file (docs/stores-timer.md).
func Saved(path, app string) ([]Store, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap outside.Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("%s is not a stores snapshot: %w", path, err)
	}
	var stores []Store
	for _, l := range snap.Stores {
		platform := storeNames[l.Store]
		if l.App != app || platform == "" {
			continue
		}
		stores = append(stores, saved(platform, l.Versions))
	}
	if len(stores) == 0 {
		return nil, fmt.Errorf("%s holds no App Store or Google Play listing of %q", path, app)
	}
	return stores, nil
}

func saved(platform string, v *outside.Versions) Store {
	s := Store{Platform: platform}
	if v == nil {
		s.Unknown = "the snapshot has no versions for it"
		return s
	}
	// A release stays released however old its reading is.
	if v.Production != nil {
		s.Released = v.Production.Version
	}
	if v.State != "read" {
		s.Unknown = "its versions are " + v.State
		if v.Why != "" {
			s.Unknown += ": " + v.Why
		}
		return s
	}
	for _, build := range []*outside.Version{v.Nightly, v.Production} {
		if build == nil {
			continue
		}
		n, err := strconv.Atoi(build.Build)
		if err != nil {
			s.Unknown = fmt.Sprintf("build %q is not a whole number", build.Build)
			return s
		}
		s.Highest = max(s.Highest, n)
	}
	return s
}

// releaseName is Google Play's name for a release, "<version code> (<version
// name>)", which the snapshot holds as the version. A pre-release suffix on the
// version name does not count: on the production track that version is public.
var releaseName = regexp.MustCompile(`^\d+ \(([0-9.]+)(?:-[0-9A-Za-z.-]+)?\)$`)

// storeVersion reads a version as a store writes it, which may leave off zeros.
func storeVersion(s string) (Version, bool) {
	if m := releaseName.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	for n := strings.Count(s, "."); n < 2; n++ {
		s += ".0"
	}
	return ParseVersion(s)
}

// Check returns every reason not to upload a build of the commit: a number that is
// not above each store's highest, a version already released, a note file that
// is not one and, when base is given, a change since base with no note.
func (r Repo) Check(b Build, base string, stores []Store) ([]string, error) {
	var problems []string
	for _, s := range stores {
		switch {
		case s.Unknown != "":
			problems = append(problems, fmt.Sprintf("the highest %s build is unknown, as %s; give --%s-highest", s.Platform, s.Unknown, s.Platform))
		case b.Number <= s.Highest:
			problems = append(problems, fmt.Sprintf("build %d is not above the %s store's highest, %d", b.Number, s.Platform, s.Highest))
		}
		if s.Released == "" {
			continue
		}
		released, ok := storeVersion(s.Released)
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("the %s store's released version %q is not a version", s.Platform, s.Released))
		case b.Version.Compare(released) <= 0:
			problems = append(problems, fmt.Sprintf("version %s is not above %s, released on the %s store", b.Version, s.Released, s.Platform))
		}
	}
	tags, err := r.Released()
	if err != nil {
		return nil, err
	}
	for _, v := range tags {
		if v == b.Version {
			problems = append(problems, fmt.Sprintf("version %s is already released, as tag v%s", v, v))
		}
	}
	files, err := r.AllNotes()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Err != nil {
			problems = append(problems, f.Path+": "+f.Err.Error())
		}
	}
	if base != "" {
		changed, noted, err := r.Change(base)
		if err != nil {
			return nil, err
		}
		if changed && !noted {
			problems = append(problems, "the change since "+base+" adds no note file under "+NotesDir+"/")
		}
	}
	return problems, nil
}
