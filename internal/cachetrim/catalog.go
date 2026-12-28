package cachetrim

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// Layout is where a Mac keeps its extra drives and its per-user folders. An
// empty WorkDrive or ToolsDrive means the Mac has no such drive, or it is not
// mounted, and the standard per-user cache folders are used instead.
type Layout struct {
	Home       string
	WorkDrive  string
	ToolsDrive string
	// UserCache and UserTemp are macOS's per-user cache and temporary folders
	// under /var/folders, where clang and Node put their compile caches.
	UserCache string
	UserTemp  string
}

// System reads this Mac's layout, with the drives the settings name, and returns
// its cache catalog.
func System(drives settings.Cache) []Cache {
	home, _ := os.UserHomeDir()
	// Asked from the system, not TMPDIR: a task or launch job may set that to
	// another folder, which would hide the shared cache from the timer.
	l := Layout{Home: home, UserCache: getconf("DARWIN_USER_CACHE_DIR"), UserTemp: getconf("DARWIN_USER_TEMP_DIR")}
	if isDir(drives.WorkDrive) {
		l.WorkDrive = drives.WorkDrive
	}
	if isDir(drives.ToolsDrive) {
		l.ToolsDrive = drives.ToolsDrive
	}
	return For(l)
}

// getconf returns a macOS configuration value, or empty when it cannot be read,
// which leaves the caches under it out of the catalog.
func getconf(name string) string {
	out, err := exec.Command("getconf", name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// For returns the cache catalog for a layout. Every regenerable shared cache
// belongs here; a tool that adds a cache adds it here and to docs/cache.md so
// the hourly timer bounds it.
func For(l Layout) []Cache {
	first := func(parts ...string) string {
		for _, p := range parts {
			if p != "" {
				return p
			}
		}
		return ""
	}
	home := l.Home
	work := l.WorkDrive
	tools := l.ToolsDrive
	var cs []Cache
	add := func(c Cache) {
		if c.Path != "" {
			cs = append(cs, c)
		}
	}

	// Where a drive is used, the shell's settings and the default links must name
	// these same folders. Go refreshes an entry's modification time on use at most once an hour, so
	// a two-hour minimum age keeps anything used in the last hour.
	goCap, goTrim := 25*GiB, 15*GiB
	if work == "" && tools == "" {
		// The internal disk has less room to spare, and a lower cap costs only
		// some recompiles.
		goCap, goTrim = 8*GiB, 4*GiB
	}
	add(Cache{
		Name: "go-build", Path: first(pathIf(work, "cache/go-build"), pathIf(home, "Library/Caches/go-build")),
		Strategy: GoBuild, Cap: goCap, Trim: goTrim, MinAge: 2 * time.Hour,
	})
	goMod := first(pathIf(work, "cache/go-mod"), pathIf(home, "go/pkg/mod"))
	add(Cache{
		Name: "go-mod", Path: goMod, Strategy: ClearIdle, Cap: 8 * GiB,
		Busy: []string{"go", "gopls", "golangci-lint", "staticcheck", "dlv"},
	})

	// With the tools drive, ~/.npm links to its offload/npm, so every shell uses
	// that target.
	npmRoot := first(pathIf(tools, "offload/npm"), pathIf(work, "cache/npm"), pathIf(home, ".npm"))
	add(Cache{Name: "npm", Path: pathIf(npmRoot, "_cacache"), Strategy: Files, Cap: 3 * GiB, Trim: 3 * GiB / 2, MinAge: time.Hour})
	add(Cache{Name: "npx", Path: pathIf(npmRoot, "_npx"), Strategy: Entries, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour})

	// Likewise ~/Library/Caches/Homebrew links to its offload/homebrew-cache.
	brew := first(pathIf(tools, "offload/homebrew-cache"), pathIf(work, "cache/homebrew"), pathIf(home, "Library/Caches/Homebrew"))
	add(Cache{Name: "homebrew", Path: brew, Strategy: Files, Cap: 4 * GiB, Trim: 2 * GiB, MinAge: time.Hour})

	yarn := first(pathIf(tools, "BuildCache/home/Yarn/v6"), pathIf(home, "Library/Caches/Yarn/v6"))
	add(Cache{Name: "yarn", Path: yarn, Strategy: Entries, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour})

	if work != "" {
		add(Cache{Name: "clang", Path: pathIf(work, "offload/clang-cache/ModuleCache"), Strategy: Entries, Cap: 3 * GiB, Trim: 3 * GiB / 2, MinAge: time.Hour})
		add(Cache{Name: "node", Path: pathIf(work, "tmp/node-compile-cache"), Strategy: Files, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour})
		// pnpm keeps a store on each volume it installs on, so the internal
		// disk's and the tools drive's are links to this one. Its index cannot be
		// merged, and an install from another volume copies instead of linking.
		var also []string
		if tools != "" {
			also = []string{pathIf(tools, ".pnpm-store")}
		}
		add(Cache{
			Name: "pnpm", Path: pathIf(work, "offload/.pnpm-store"), Default: pathIf(home, "Library/pnpm/store"), Also: also, Replace: true,
			Strategy: Files, Cap: 3 * GiB, Trim: 3 * GiB / 2, MinAge: time.Hour,
		})
	} else if tools == "" {
		// The standard folders of a Mac with no extra drive.
		add(Cache{Name: "clang", Path: pathIf(l.UserCache, "clang/ModuleCache"), Strategy: Entries, Cap: 3 * GiB, Trim: 3 * GiB / 2, MinAge: time.Hour})
		add(Cache{Name: "node", Path: pathIf(l.UserTemp, "node-compile-cache"), Strategy: Files, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour})
		add(Cache{Name: "pnpm", Path: pathIf(home, "Library/pnpm/store"), Strategy: Files, Cap: 3 * GiB, Trim: 3 * GiB / 2, MinAge: time.Hour})
	}

	// pip, uv, CocoaPods and Xcode take no setting here: each uses its default
	// folder, which on a Mac with extra drives is a link to Path.
	pipHome := pathIf(home, "Library/Caches/pip")
	add(Cache{
		Name: "pip", Path: first(pathIf(tools, "offload/pip-cache"), pipHome), Default: pipHome,
		Strategy: Files, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour,
	})
	// uv's cache links its own entries to one another, and a pod or a
	// DerivedData project is only usable whole. Where ~/.cache already links to
	// the work drive's offload/dot-cache, uv's folder is in place.
	uvHome := pathIf(home, ".cache/uv")
	add(Cache{
		Name: "uv", Path: first(pathIf(work, "offload/dot-cache/uv"), uvHome), Default: uvHome,
		Strategy: ClearIdle, Cap: 3 * GiB, Busy: []string{"uv", "uvx"},
	})
	// CocoaPods is a Ruby script, so its process is named ruby.
	podsHome := pathIf(home, "Library/Caches/CocoaPods")
	add(Cache{
		Name: "cocoapods", Path: first(pathIf(tools, "offload/cocoapods-cache"), podsHome), Default: podsHome,
		Strategy: ClearIdle, Cap: 3 * GiB, Busy: []string{"pod", "ruby", "xcodebuild"},
	})
	derivedHome := pathIf(home, "Library/Developer/Xcode/DerivedData")
	add(Cache{
		Name: "derived-data", Path: first(pathIf(work, "Xcode/DerivedData"), derivedHome), Default: derivedHome,
		Strategy: ClearIdle, Cap: 10 * GiB, Busy: []string{"xcodebuild", "Xcode"},
	})

	lint := first(pathIf(tools, "BuildCache/home/golangci-lint"), pathIf(home, "Library/Caches/golangci-lint"))
	add(Cache{Name: "golangci-lint", Path: lint, Strategy: GoBuild, Cap: 2 * GiB, Trim: GiB, MinAge: 2 * time.Hour})

	playwright := first(pathIf(tools, "BuildCache/home/ms-playwright"), pathIf(home, "Library/Caches/ms-playwright"))
	add(Cache{Name: "playwright", Path: playwright, Strategy: Entries, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour})

	remotion := first(pathIf(tools, "BuildCache/home/remotion-chrome"), pathIf(home, "Library/Caches/remotion-chrome"))
	add(Cache{Name: "remotion", Path: remotion, Strategy: Entries, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour})

	swiftpm := first(pathIf(tools, "offload/swiftpm-cache"), pathIf(home, "Library/Caches/org.swift.swiftpm"))
	add(Cache{Name: "swiftpm", Path: swiftpm, Strategy: ClearIdle, Cap: 4 * GiB, Busy: []string{"swift", "xcodebuild"}})

	cargo := first(pathIf(tools, "offload/cargo-registry"), pathIf(home, ".cargo/registry"))
	add(Cache{Name: "cargo", Path: cargo, Strategy: ClearIdle, Cap: 2 * GiB, Busy: []string{"cargo", "rustc"}})

	// These tools keep settings, some with credentials, beside their downloads
	// (gradle.properties, settings.xml, NuGet.Config), so each rule names a
	// download folder and never the tool's home. They have no safe per-entry age
	// rule, so each is cleared only while its tools are not running.
	gradle := first(pathIf(tools, "offload/gradle"), pathIf(home, ".gradle"))
	jvm := []string{"java", "gradle"}
	add(Cache{Name: "gradle", Path: pathIf(gradle, "caches"), Strategy: ClearIdle, Cap: 8 * GiB, Busy: jvm})
	add(Cache{Name: "gradle-dists", Path: pathIf(gradle, "wrapper/dists"), Strategy: ClearIdle, Cap: 2 * GiB, Busy: jvm})
	add(Cache{Name: "gradle-jdks", Path: pathIf(gradle, "jdks"), Strategy: ClearIdle, Cap: 3 * GiB, Busy: jvm})
	m2 := first(pathIf(tools, "offload/m2"), pathIf(home, ".m2"))
	add(Cache{Name: "m2", Path: pathIf(m2, "repository"), Strategy: ClearIdle, Cap: 5 * GiB, Busy: []string{"java", "mvn"}})
	nuget := first(pathIf(tools, "offload/nuget"), pathIf(home, ".nuget"))
	add(Cache{Name: "nuget", Path: pathIf(nuget, "packages"), Strategy: ClearIdle, Cap: 5 * GiB, Busy: []string{"dotnet"}})

	// go-rod downloads a browser per revision and, unless told otherwise, gives
	// every launch a new profile under os.TempDir that stays when the test dies.
	// A browser is downloaded again when it is missing. Both are spared while a
	// running process names them.
	rodHome := pathIf(home, ".cache/rod/browser")
	add(Cache{
		Name: "rod-browser", Path: first(pathIf(work, "offload/dot-cache/rod/browser"), rodHome), Default: rodHome,
		Strategy: Entries, Cap: 2 * GiB, Trim: GiB, MinAge: time.Hour, Busy: []string{"Chromium"}, SpareNamed: true,
	})
	profiles := func(name, path string) {
		add(Cache{Name: name, Path: path, Strategy: Entries, Cap: GiB, Trim: GiB / 2, MinAge: time.Hour, SpareNamed: true})
	}
	// Shells on a Mac with a work drive set TMPDIR to its tmp folder, and
	// launch jobs keep the system's, so profiles collect in both.
	profiles("rod-profiles", pathIf(l.UserTemp, "rod/user-data"))
	profiles("rod-profiles-work", pathIf(work, "tmp/rod/user-data"))

	return cs
}

// pathIf joins a volume root with a relative path, or returns empty when the
// root is missing.
func pathIf(root, rel string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}
