package release

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// setting is one line of a build file that holds the version or the number.
type setting struct {
	name string
	line *regexp.Regexp // its first group is kept, then the value, then the second
	// value is what goes between the two groups.
	value func(Build) string
}

func versionOf(b Build) string { return b.Version.String() }
func numberOf(b Build) string  { return fmt.Sprint(b.Number) }

func quoted(value func(Build) string) func(Build) string {
	return func(b Build) string { return `"` + value(b) + `"` }
}

func line(name, assign, old, end string, value func(Build) string) setting {
	return setting{name, regexp.MustCompile(`(?m)^(\s*` + regexp.QuoteMeta(name) + assign + `)` + old + `(` + end + `)`), value}
}

// The settings of each build file, in pairs of a version and its number: a
// file that holds one of a pair without the other would ship half stamped.
var (
	godot = [][2]setting{
		{
			line("application/short_version", "=", `[^\r\n]*`, "", quoted(versionOf)),
			line("application/version", "=", `[^\r\n]*`, "", quoted(numberOf)),
		},
		{
			line("version/name", "=", `[^\r\n]*`, "", quoted(versionOf)),
			line("version/code", "=", `[^\r\n]*`, "", numberOf),
		},
	}
	xcode = [][2]setting{{
		line("MARKETING_VERSION", " = ", `[^;\r\n]*`, ";", versionOf),
		line("CURRENT_PROJECT_VERSION", " = ", `[^;\r\n]*`, ";", numberOf),
	}}
)

// ErrUnknownFile is a file that is neither a Godot preset file nor an Xcode
// project.
var ErrUnknownFile = errors.New("only export_presets.cfg and project.pbxproj are stamped")

func settingsOf(path string) ([][2]setting, error) {
	switch filepath.Base(path) {
	case "export_presets.cfg":
		return godot, nil
	case "project.pbxproj":
		return xcode, nil
	}
	return nil, fmt.Errorf("%s: %w", path, ErrUnknownFile)
}

// Stamped is one file with its new content, not yet written.
type Stamped struct {
	Path    string
	content []byte
	mode    fs.FileMode
	// Lines is how many lines hold the version or the number.
	Lines int
}

// Write replaces the file.
func (s Stamped) Write() error { return os.WriteFile(s.Path, s.content, s.mode) }

// Stamp puts the version and number of b into every place the file has for
// them, extensions and every preset included.
func Stamp(path string, b Build) (Stamped, error) {
	s := Stamped{Path: path}
	pairs, err := settingsOf(path)
	if err != nil {
		return s, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return s, err
	}
	s.mode = info.Mode().Perm()
	if s.content, err = os.ReadFile(path); err != nil {
		return s, err
	}
	for _, pair := range pairs {
		a, z := pair[0].line.Match(s.content), pair[1].line.Match(s.content)
		if a != z {
			present, missing := pair[0].name, pair[1].name
			if z {
				present, missing = missing, present
			}
			return s, fmt.Errorf("%s has %s but no %s", path, present, missing)
		}
		for _, one := range pair {
			s.content = one.line.ReplaceAllFunc(s.content, func(found []byte) []byte {
				s.Lines++
				m := one.line.FindSubmatch(found)
				return []byte(string(m[1]) + one.value(b) + string(m[2]))
			})
		}
	}
	if s.Lines == 0 {
		var names []string
		for _, pair := range pairs {
			names = append(names, pair[0].name, pair[1].name)
		}
		return s, fmt.Errorf("%s has none of %s", path, strings.Join(names, ", "))
	}
	return s, nil
}
