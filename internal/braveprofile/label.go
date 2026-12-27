package braveprofile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

func argb(c uint32) int64 { return int64(int32(c)) }

func readJSON(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

func sub(m map[string]any, key string) map[string]any {
	if s, ok := m[key].(map[string]any); ok {
		return s
	}
	s := map[string]any{}
	m[key] = s
	return s
}

func writeJSON(path string, m map[string]any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp := path + ".fm-label"
	if err := os.WriteFile(tmp, b, st.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ApplyLabel writes the profile's label and colour into its Preferences and
// Local State: the name next to the avatar button, the toolbar colour and the
// avatar silhouette, which Brave tints with the profile colour. Brave resets any
// avatar icon index written here on exit, so none is written.
// Brave rewrites both files from memory on exit, so a running profile would
// lose the change (or race it); the caller must not use it on a locked one.
// Only name and colour keys are touched: cookies, logins and the rest
// of both files are carried over unchanged.
func ApplyLabel(dir string, l settings.Profile) error {
	if ProfileLocked(dir) {
		return fmt.Errorf("%s is open in a running Brave; label it after that Brave closes", dir)
	}
	rgb, err := l.RGB()
	if err != nil {
		return err
	}
	colour := argb(0xFF000000 | rgb)
	prefsPath := filepath.Join(dir, "Default", "Preferences")
	prefs, err := readJSON(prefsPath)
	if err != nil {
		return err
	}
	p := sub(prefs, "profile")
	p["name"] = l.Label
	p["using_default_name"] = false
	th := sub(sub(prefs, "browser"), "theme")
	th["user_color2"] = colour
	th["color_variant2"] = 1
	th["is_grayscale2"] = false

	statePath := filepath.Join(dir, "Local State")
	state, err := readJSON(statePath)
	if err != nil {
		return err
	}
	e := sub(sub(sub(state, "profile"), "info_cache"), "Default")
	e["name"] = l.Label
	e["is_using_default_name"] = false
	e["profile_color_seed"] = colour
	e["default_avatar_fill_color"] = colour
	e["profile_highlight_color"] = colour

	if err := writeJSON(prefsPath, prefs); err != nil {
		return err
	}
	return writeJSON(statePath, state)
}
