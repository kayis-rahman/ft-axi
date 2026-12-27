package cachetrim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func idle(Cache) (bool, error) { return false, nil }

// linuxCache picks one of the Linux catalog's rules, with its folder under root.
func linuxCache(t *testing.T, root, name string) Cache {
	t.Helper()
	for _, c := range ForLinux(root) {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("the Linux catalog has no %s", name)
	return Cache{}
}

func account(t *testing.T, name string, uid int) Account {
	t.Helper()
	return Account{Name: name, Home: t.TempDir(), UID: uid, GID: uid}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func linksTo(t *testing.T, path, target string) {
	t.Helper()
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Errorf("%s links to %q (%v), want %s", path, got, err, target)
	}
}

// Intent, the user's ask: "same one global cache configure we need to do here
// as well". Every account's default folder leads to one shared folder, and what
// each already held is there, the newer copy where two held the same file.
func TestSetupGivesEveryAccountOneCache(t *testing.T) {
	root := t.TempDir()
	uv := linuxCache(t, root, "uv")
	// The tests run unprivileged, so both accounts' files are this user's.
	me, other := account(t, "alice", os.Getuid()), account(t, "bob", os.Getuid())
	me.GID, other.GID = os.Getgid(), os.Getgid()
	writeFile(t, filepath.Join(me.Home, ".cache/uv/wheels/a.whl"), 300, now.Add(-time.Hour))
	writeFile(t, filepath.Join(me.Home, ".cache/uv/CACHEDIR.TAG"), 10, now.Add(-48*time.Hour))
	writeFile(t, filepath.Join(me.Home, ".hermes/cache/uv/wheels/b.whl"), 200, now)
	writeFile(t, filepath.Join(me.Home, ".hermes/cache/uv/CACHEDIR.TAG"), 20, now)
	// A link inside a cache, as uv makes, moves as a link.
	if err := os.Symlink("a.whl", filepath.Join(me.Home, ".cache/uv/wheels/latest")); err != nil {
		t.Fatal(err)
	}

	opt := SetupOptions{Root: root, Busy: idle, SetACL: func(...string) error { return nil }}
	steps, err := Setup([]Cache{uv}, []Account{me, other}, opt)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []Account{me, other} {
		for _, rel := range []string{".cache/uv", ".hermes/cache/uv"} {
			linksTo(t, filepath.Join(a.Home, rel), uv.Path)
		}
	}
	for path, size := range map[string]int{"wheels/a.whl": 300, "wheels/b.whl": 200, "CACHEDIR.TAG": 20, "wheels/latest": 300} {
		if got := len(read(t, filepath.Join(uv.Path, path))); got != size {
			t.Errorf("shared %s holds %d bytes, want %d", path, got, size)
		}
	}
	// What one account downloads from now on, the other reads.
	writeFile(t, filepath.Join(other.Home, ".cache/uv/new.whl"), 5, now)
	if len(read(t, filepath.Join(me.Home, ".hermes/cache/uv/new.whl"))) != 5 {
		t.Error("the second account's download is not the first's")
	}
	if len(steps) != 4 || steps[1].Result != "moved and linked, 1 duplicates kept once" || steps[1].Bytes != 220 {
		t.Errorf("steps = %+v", steps)
	}

	again, err := Setup([]Cache{uv}, []Account{me, other}, opt)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range again {
		if s.Result != "already linked" {
			t.Errorf("a second run: %+v", s)
		}
	}
}

// Intent: what one account cached, another can use. bun links each version to
// its package by full path, so a link naming an account's home is followed only
// by accounts that can open it. The layout is the one bun 1.3 writes.
func TestSetupPointsACachesOwnLinksAtTheSharedFolder(t *testing.T) {
	root := t.TempDir()
	bun := linuxCache(t, root, "bun")
	me := account(t, "alice", os.Getuid())
	me.GID = os.Getgid()
	cache := filepath.Join(me.Home, ".bun/install/cache")
	version := func(dir, v string) {
		t.Helper()
		writeFile(t, filepath.Join(dir, "is-number@"+v+"@@@1", "package.json"), 30, now)
		if err := os.MkdirAll(filepath.Join(dir, "is-number"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(cache, "is-number@"+v+"@@@1"), filepath.Join(dir, "is-number", v+"@@@1")); err != nil {
			t.Fatal(err)
		}
	}
	version(cache, "7.0.0")
	opt := SetupOptions{Root: root, Busy: idle, SetACL: func(...string) error { return nil }}
	if _, err := Setup([]Cache{bun}, []Account{me}, opt); err != nil {
		t.Fatal(err)
	}
	linksTo(t, filepath.Join(bun.Path, "is-number/7.0.0@@@1"), filepath.Join(bun.Path, "is-number@7.0.0@@@1"))

	// A link left by a setup that moved the folder without rewriting it.
	version(bun.Path, "6.0.0")
	// One naming a package the shared folder does not hold stays as it is.
	gone := filepath.Join(cache, "gone@1.0.0@@@1")
	if err := os.Symlink(gone, filepath.Join(bun.Path, "is-number/1.0.0@@@1")); err != nil {
		t.Fatal(err)
	}
	if _, err := Setup([]Cache{bun}, []Account{me}, opt); err != nil {
		t.Fatal(err)
	}
	linksTo(t, filepath.Join(bun.Path, "is-number/6.0.0@@@1"), filepath.Join(bun.Path, "is-number@6.0.0@@@1"))
	linksTo(t, filepath.Join(bun.Path, "is-number/1.0.0@@@1"), gone)
}

// Intent: every account can write the shared caches without a running service
// restarting, so access is an entry for each account and its new files; root
// needs none.
func TestSetupGrantsEachAccountButRootByACL(t *testing.T) {
	root := t.TempDir()
	alice := account(t, "alice", 1000)
	admin := account(t, "root", 0)
	var calls []string
	_, err := Setup(nil, []Account{alice, admin}, SetupOptions{Root: root, SetACL: func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := "-R -P -m u:alice:rwX,d:u:alice:rwX " + root
	if len(calls) != 2 || calls[0] != want || calls[1] != want {
		t.Errorf("setfacl ran with %q, want %q before and after the moves", calls, want)
	}
}

// Intent: nothing changes in a dry run, and a cache a tool is using is left
// where it is.
func TestSetupDryRunAndBusyCacheChangeNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "shared")
	me := account(t, "alice", os.Getuid())
	me.GID = os.Getgid()
	cargo := linuxCache(t, root, "cargo")
	crate := filepath.Join(me.Home, ".cargo/registry/crate")
	writeFile(t, crate, 100, now)
	unchanged := func() {
		t.Helper()
		if info, err := os.Lstat(filepath.Dir(crate)); err != nil || !info.IsDir() || !exists(crate) {
			t.Errorf("the account's folder changed: %v", err)
		}
		if exists(filepath.Join(cargo.Path, "crate")) {
			t.Error("the crate moved to the shared folder")
		}
	}
	acl := func(...string) error { return nil }

	steps, err := Setup([]Cache{cargo}, []Account{me}, SetupOptions{Root: root, DryRun: true, Busy: idle, SetACL: func(args ...string) error {
		t.Errorf("a dry run ran setfacl %v", args)
		return nil
	}})
	if err != nil || len(steps) != 1 || steps[0].Result != "would move and link" || steps[0].Bytes != 100 {
		t.Errorf("dry run: %+v, %v", steps, err)
	}
	unchanged()
	if exists(root) {
		t.Error("a dry run made the shared root")
	}

	steps, err = Setup([]Cache{cargo}, []Account{me}, SetupOptions{Root: root, SetACL: acl, Busy: func(Cache) (bool, error) { return true, nil }})
	if err != nil || len(steps) != 1 || steps[0].Result != "skipped: in use by cargo/rustc; run setup again" {
		t.Errorf("busy: %+v, %v", steps, err)
	}
	unchanged()
}

// Intent: each Linux cache has a cap, and no shared location takes in a tool's
// home, which holds its sign-in token.
func TestLinuxCatalogCapsEachCacheAndLeavesSignInsAlone(t *testing.T) {
	names := map[string]bool{}
	for _, c := range ForLinux("/var/cache/fm-cache") {
		names[c.Name] = true
		if c.Cap <= 0 {
			t.Errorf("%s: no size cap", c.Name)
		}
		if (c.Strategy == GoBuild || c.Strategy == Files || c.Strategy == Entries) && (c.Trim >= c.Cap || c.MinAge <= 0) {
			t.Errorf("%s: trim %d, cap %d, minimum age %s", c.Name, c.Trim, c.Cap, c.MinAge)
		}
		if c.Strategy == ClearIdle && len(c.Busy) == 0 {
			t.Errorf("%s: cleared with no process to wait for", c.Name)
		}
		for _, rel := range c.Home {
			// Where these tools keep tokens: ~/.cargo/credentials.toml,
			// ~/.cache/huggingface/token, ~/.npmrc, ~/.gradle/gradle.properties,
			// ~/.m2/settings.xml.
			for _, secretAbove := range []string{".cargo", ".cache/huggingface", ".npm", ".gradle", ".m2", ".cache", ".bun", ".hermes"} {
				if rel == secretAbove {
					t.Errorf("%s shares %s whole", c.Name, rel)
				}
			}
		}
	}
	for _, want := range []string{"npm", "bun", "uv", "pip", "cargo", "huggingface", "docker-build"} {
		if !names[want] {
			t.Errorf("the Linux catalog is missing %s", want)
		}
	}
}

// Intent: an account that does not share the caches still has each of its own
// under a cap, and a folder that leads elsewhere is not trimmed through it.
func TestForHomeCapsOnlyAnAccountsOwnFolders(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".cache/pip/wheel"), 100, now)
	writeFile(t, filepath.Join(home, ".hermes/cache/uv/wheel"), 100, now)
	if err := os.Symlink(t.TempDir(), filepath.Join(home, ".cache/go-build")); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range ForHome(home) {
		if c.Cap <= 0 {
			t.Errorf("%s: no size cap", c.Name)
		}
		got = append(got, c.Name+" "+strings.TrimPrefix(c.Path, home+"/"))
	}
	want := "uv:.hermes/cache/uv .hermes/cache/uv, pip .cache/pip"
	if strings.Join(got, ", ") != want {
		t.Errorf("ForHome = %q, want %q", strings.Join(got, ", "), want)
	}
}

// piDockerDF is `docker system df --format '{{.Type}}\t{{.Size}}'` as a
// Raspberry Pi with Docker 29 printed it, with the build cache line at what the
// same computer held before it was pruned.
const piDockerDF = "Images\t7.789GB\nContainers\t226.9MB\nLocal Volumes\t3.745GB\nBuild Cache\t2.5GB\n"

// Intent: Docker's build cache has a cap, kept by pruning the build cache only.
func TestDockerBuildCacheIsPrunedToItsTrimLevel(t *testing.T) {
	var calls []string
	listing := piDockerDF
	c := linuxCache(t, t.TempDir(), "docker-build")
	c.Docker = func(args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "builder" {
			listing = strings.Replace(listing, "2.5GB", "900MB", 1)
		}
		return listing, nil
	}
	if r := Trim(c, Options{Now: now}); r.OverCap || r.Before != 2_500_000_000 || len(calls) != 1 {
		t.Fatalf("under the cap: %+v after %q", r, calls)
	}

	c.Cap, c.Trim = 2*GiB, GiB
	if r := Trim(c, Options{Now: now, DryRun: true}); !r.WouldTrimNow || len(calls) != 2 {
		t.Fatalf("dry run: %+v after %q", r, calls)
	}
	calls = nil
	r := Trim(c, Options{Now: now})
	if r.Error != "" || r.After != 900_000_000 || r.Freed != 1_600_000_000 {
		t.Errorf("trim: %+v", r)
	}
	if len(calls) != 3 || calls[1] != "builder prune --all --force --max-used-space 1073741824" {
		t.Errorf("docker ran %q", calls)
	}
}
