package ci

// The pool clones one folder of toolchains into every job's runner tool cache,
// so setup-go and setup-node download nothing for a version it holds.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Kept is the versions in the pool's kept toolchain folder, by tool and then by
// architecture. A nil Kept holds nothing.
type Kept map[string]map[string][]string

// The setup actions that look in the tool cache, and their tool's folder there,
// which is also the prefix of their version inputs.
var cachedTools = map[string]string{"actions/setup-go": "go", "actions/setup-node": "node"}

// poolArch is the pool's: its Mac is Apple silicon.
const poolArch = "arm64"

// ReadKept reads a folder laid out as a runner's tool cache:
// <tool>/<version>/<arch>, beside an <arch>.complete file.
func ReadKept(root string) (Kept, error) {
	if _, err := os.ReadDir(root); err != nil {
		return nil, err
	}
	kept := Kept{}
	for _, tool := range cachedTools {
		versions, err := os.ReadDir(filepath.Join(root, tool))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		kept[tool] = map[string][]string{}
		for _, v := range versions {
			if !v.IsDir() {
				continue
			}
			dir := filepath.Join(root, tool, v.Name())
			entries, err := os.ReadDir(dir)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				arch, marker := strings.CutSuffix(e.Name(), ".complete")
				if !marker {
					continue
				}
				// The runner ignores a marker with no folder, and a folder with no marker.
				if info, err := os.Stat(filepath.Join(dir, arch)); err == nil && info.IsDir() {
					kept[tool][arch] = append(kept[tool][arch], v.Name())
				}
			}
		}
	}
	return kept, nil
}

// holds is true when the step is sure to find its version kept. Whatever only
// the run can decide counts as not kept. read gives a file of the repository.
func (k Kept) holds(uses string, with map[string]any, read func(string) (string, bool)) bool {
	action, ref, _ := strings.Cut(uses, "@")
	tool, cached := cachedTools[action]
	if !cached {
		return false
	}
	input := func(name string) string {
		if v := with[name]; v != nil {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		return ""
	}
	// check-latest asks for the newest release, which may not be the kept one.
	if latest := input("check-latest"); latest != "" && latest != "false" {
		return false
	}
	arch := input("architecture")
	if arch == "" {
		arch = poolArch
	}
	versions := k[tool][arch]
	if len(versions) == 0 {
		return false
	}
	want := input(tool + "-version")
	if file := input(tool + "-version-file"); want == "" && file != "" {
		file = path.Clean(file)
		if strings.Contains(file, "${{") || !fs.ValidPath(file) {
			return false
		}
		text, ok := read(file)
		if !ok {
			return false
		}
		if tool == "go" {
			want = goFileVersion(file, ref, text)
		} else {
			want = nodeFileVersion(text)
		}
	}
	return anyMatches(versions, want)
}

var wanted = regexp.MustCompile(`^v?(\d+)(?:\.(\d+|x|\*))?(?:\.(\d+|x|\*))?$`)

// anyMatches is true when one of versions is what want asks for: a whole
// version, or a leading part of one. Other semver ranges are not read.
func anyMatches(versions []string, want string) bool {
	m := wanted.FindStringSubmatch(want)
	if m == nil {
		return false
	}
next:
	for _, v := range versions {
		have := strings.Split(v, ".")
		for i, part := range m[1:] {
			if part == "" || part == "x" || part == "*" {
				continue
			}
			if i >= len(have) || have[i] != part {
				continue next
			}
		}
		return true
	}
	return false
}

var (
	// setup-go read only the go directive before v6.
	beforeToolchain = regexp.MustCompile(`^v[1-5](\.|$)`)
	toolchainLine   = regexp.MustCompile(`(?m)^toolchain go(1\.\d+(?:\.\d+|rc\d+)?)`)
	goLine          = regexp.MustCompile(`(?m)^go (\d+(?:\.\d+)*)`)
	golangLine      = regexp.MustCompile(`(?m)^golang\s+([^\n#]+)`)
	nodeLine        = regexp.MustCompile(`(?m)^(?:node(?:js)?\s+)?v?([^\s]+)$`)
)

// goFileVersion is the version setup-go takes from a go-version-file.
func goFileVersion(file, ref, text string) string {
	first := func(r *regexp.Regexp) string {
		if m := r.FindStringSubmatch(text); m != nil {
			return strings.TrimSpace(m[1])
		}
		return ""
	}
	switch path.Base(file) {
	case "go.mod", "go.work":
		if v := first(toolchainLine); v != "" && !beforeToolchain.MatchString(ref) {
			return v
		}
		return first(goLine)
	case ".tool-versions":
		return first(golangLine)
	}
	return strings.TrimSpace(text)
}

// nodeFileVersion is the version setup-node takes from a node-version-file.
func nodeFileVersion(text string) string {
	var manifest struct {
		Volta, Engines struct {
			Node string `json:"node"`
		}
		DevEngines any `json:"devEngines"`
	}
	if strings.HasPrefix(strings.TrimSpace(text), "{") {
		switch {
		case json.Unmarshal([]byte(text), &manifest) != nil:
			return ""
		case manifest.Volta.Node != "":
			return manifest.Volta.Node
		// devEngines comes before engines and is not read.
		case manifest.DevEngines != nil:
			return ""
		}
		return manifest.Engines.Node
	}
	if m := nodeLine.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return strings.TrimSpace(text)
}
