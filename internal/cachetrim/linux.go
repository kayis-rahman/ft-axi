package cachetrim

import (
	"os"
	"path/filepath"
	"time"
)

// SharedRoot holds the one copy of each cache on a Linux computer. It is
// root-owned, which pip requires before it will use a cache as root.
const SharedRoot = "/var/cache/fm-cache"

// linuxCaches lists each cache a Linux computer keeps: its folder under the
// shared root, and where its tool looks under an account's home.
func linuxCaches() []Cache {
	jvm := []string{"java", "gradle", "mvn"}
	return []Cache{
		{Name: "npm", Path: "npm/_cacache", Home: []string{".npm/_cacache"}, Strategy: Files, Cap: 2 * GiB, Trim: 3 * GiB / 2, MinAge: time.Hour, Busy: []string{"npm", "npx"}},
		{Name: "npx", Path: "npm/_npx", Home: []string{".npm/_npx"}, Strategy: Entries, Cap: GiB, Trim: GiB / 2, MinAge: time.Hour, Busy: []string{"npm", "npx"}},
		{Name: "bun", Path: "bun", Home: []string{".bun/install/cache"}, Strategy: Entries, Cap: GiB, Trim: 3 * GiB / 4, MinAge: time.Hour, Busy: []string{"bun"}},
		{Name: "yarn", Path: "yarn/v6", Home: []string{".cache/yarn/v6"}, Strategy: Entries, Cap: GiB, Trim: GiB / 2, MinAge: time.Hour, Busy: []string{"yarn"}},
		// uv links its own entries to one another. Hermes keeps a uv cache of
		// its own, which shares the one folder.
		{Name: "uv", Path: "uv", Home: []string{".cache/uv", ".hermes/cache/uv"}, Strategy: ClearIdle, Cap: 2 * GiB, Busy: []string{"uv", "uvx"}},
		{Name: "pip", Path: "pip", Home: []string{".cache/pip"}, Strategy: Files, Cap: GiB, Trim: GiB / 2, MinAge: time.Hour, Busy: []string{"pip", "pip3"}},
		// Only the registry: ~/.cargo also holds sign-in tokens and installed
		// programs.
		{Name: "cargo", Path: "cargo-registry", Home: []string{".cargo/registry"}, Strategy: ClearIdle, Cap: GiB, Busy: []string{"cargo", "rustc"}},
		// Only the hub and xet folders: ~/.cache/huggingface also holds the
		// account's sign-in token. A model is removed whole.
		{Name: "huggingface", Path: "huggingface/hub", Home: []string{".cache/huggingface/hub"}, Strategy: Entries, Cap: 8 * GiB, Trim: 6 * GiB, MinAge: time.Hour, Busy: []string{"hf", "huggingface-cli", "llama-server"}},
		{Name: "huggingface-xet", Path: "huggingface/xet", Home: []string{".cache/huggingface/xet"}, Strategy: ClearIdle, Cap: 2 * GiB, Busy: []string{"hf", "huggingface-cli"}},
		{Name: "go-build", Path: "go-build", Home: []string{".cache/go-build"}, Strategy: GoBuild, Cap: 2 * GiB, Trim: GiB, MinAge: 2 * time.Hour, Busy: []string{"go", "gopls"}},
		{Name: "go-mod", Path: "go-mod", Home: []string{"go/pkg/mod"}, Strategy: ClearIdle, Cap: 2 * GiB, Busy: []string{"go", "gopls"}},
		{Name: "gradle", Path: "gradle/caches", Home: []string{".gradle/caches"}, Strategy: ClearIdle, Cap: 2 * GiB, Busy: jvm},
		{Name: "m2", Path: "m2/repository", Home: []string{".m2/repository"}, Strategy: ClearIdle, Cap: GiB, Busy: jvm},
	}
}

// ForLinux returns a Linux computer's catalog with its folders under root, and
// Docker's build cache, which the daemon already keeps in one place.
func ForLinux(root string) []Cache {
	cs := linuxCaches()
	for i := range cs {
		cs[i].Path = filepath.Join(root, filepath.FromSlash(cs[i].Path))
	}
	return append(cs, Cache{Name: "docker-build", Path: "docker build cache", Strategy: DockerBuild, Cap: 4 * GiB, Trim: 3 * GiB})
}

// ForHome returns the same rules for the caches of an account that does not
// share them, where its tools keep them. A folder that is a link is left out:
// its contents are kept by the rule of wherever it leads.
func ForHome(home string) []Cache {
	var cs []Cache
	for _, c := range linuxCaches() {
		for i, rel := range c.Home {
			one := c
			one.Path = filepath.Join(home, filepath.FromSlash(rel))
			one.Home = nil
			if i > 0 {
				one.Name += ":" + rel
			}
			if info, err := os.Lstat(one.Path); err == nil && info.IsDir() {
				cs = append(cs, one)
			}
		}
	}
	return cs
}
