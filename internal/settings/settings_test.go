package settings_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// write gives the test a HOME whose settings file holds content.
func write(t *testing.T, content string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "ft-axi")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// loaders names each section's loader.
var loaders = map[string]func() error{
	"browser":    func() error { _, err := settings.LoadBrowser(); return err },
	"cache":      func() error { _, err := settings.LoadCache(); return err },
	"nightly":    func() error { _, err := settings.LoadNightly(); return err },
	"testlab":    func() error { _, err := settings.LoadTestlab(); return err },
	"chat":       func() error { _, err := settings.LoadChat(); return err },
	"stores":     func() error { _, err := settings.LoadStores(); return err },
	"ci":         func() error { _, err := settings.LoadCI(); return err },
	"backup":     func() error { _, err := settings.LoadBackup(); return err },
	"codespace":  func() error { _, err := settings.LoadCodespace(); return err },
	"colab_test": func() error { _, err := settings.LoadColabTest(); return err },
}

// Intent: a timer or tool with no settings fails loudly, never runs on nothing.
func TestAbsentSettingsAreAnError(t *testing.T) {
	for section, load := range loaders {
		t.Setenv("HOME", t.TempDir())
		if err := load(); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s with no file: %v", section, err)
		}
		write(t, `{}`)
		if err := load(); err == nil || !strings.Contains(err.Error(), section) {
			t.Errorf("%s with no section: %v", section, err)
		}
	}
}

// Intent: the same, for a section that would leave a timer or a tool with
// nothing to do, and for a misspelt key.
func TestUnusableSettingsAreAnError(t *testing.T) {
	for name, c := range map[string]struct{ section, content string }{
		"misspelt key": {"cache", `{"cache":{},"gaurd":{"refuse_python":true}}`},
		// Intent (`colab test`): sends nothing without a repository list and an
		// account to ask first, and runs no unchecked download.
		"no test repos":   {"colab_test", `{"colab_test":{"first_account":"2","monthly_units":30,"account2_floor":25,"repos":[]}}`},
		"no first":        {"colab_test", `{"colab_test":{"monthly_units":30,"account2_floor":25,"repos":[{"repo":"a/b"}]}}`},
		"no cap":          {"colab_test", `{"colab_test":{"first_account":"2","account2_floor":25,"repos":[{"repo":"a/b"}]}}`},
		"tool unchecked":  {"colab_test", `{"colab_test":{"first_account":"2","monthly_units":30,"account2_floor":25,"repos":[{"repo":"a/b","tools":[{"name":"go","url":"https://example.com/go.tar.gz"}]}]}}`},
		"tool plain http": {"colab_test", `{"colab_test":{"first_account":"2","monthly_units":30,"account2_floor":25,"repos":[{"repo":"a/b","tools":[{"name":"go","url":"http://example.com/go.tar.gz","sha256":"0000000000000000000000000000000000000000000000000000000000000000"}]}]}}`},
		"no apps":         {"stores", `{"stores":{"apps":[]}}`},
		"app nowhere":     {"stores", `{"stores":{"apps":[{"name":"a"}]}}`},
		"unnamed app":     {"stores", `{"stores":{"apps":[{"play_package":"com.example.a"}]}}`},
		"no jobs":         {"nightly", `{"nightly":{"github_owner":"example","time_zone":"Europe/Dublin","jobs":[]}}`},
		"no time zone":    {"nightly", `{"nightly":{"github_owner":"example","jobs":[{"repo":"a","workflow":"ci.yml"}]}}`},
		"a day missing":   {"testlab", `{"testlab":{"github_owner":"example","rotation":{"sunday":"a"}}}`},
		"no small build":  {"chat", `{"chat":{"model":"m","loaded_mib":1,"builds":[{"min_gpu_mib":20000,"context":1,"files":["https://models.example/m"]}]}}`},
		"shared port":     {"browser", `{"browser":{"profiles":{"a":{"port":9301},"b":{"port":9301}}}}`},
		"shared label":    {"browser", `{"browser":{"profiles":{"a":{"port":1,"label":"x","colour":"#000001"},"b":{"port":2,"label":"x","colour":"#000002"}}}}`},
		"shared colour":   {"browser", `{"browser":{"profiles":{"a":{"port":1,"label":"x","colour":"#000001"},"b":{"port":2,"label":"y","colour":"#000001"}}}}`},
		"no repo owner":   {"codespace", `{"codespace":{"repo":"app"}}`},
		"budget no day":   {"codespace", `{"codespace":{"repo":"a/b","budget_checked":"yes"}}`},
		"no repos":        {"ci", `{"ci":{"github_owner":"example","repos":[]}}`},
		"no owner":        {"ci", `{"ci":{"repos":["a"]}}`},
		"reset day 31":    {"ci", `{"ci":{"github_owner":"example","repos":["a"],"circleci":{"org_id":"x","credits":1,"reset_day":31}}}`},
		// Intent (the daily record copy): no copy goes where the settings do
		// not place it on the drive, and none is dropped by a missing count.
		"folder outside":  {"backup", `{"backup":{"source":"~/r","drive":"/Volumes/Extra","folder":"../Backups","keep_days":7,"hour":5,"time_zone":"Europe/Dublin"}}`},
		"drive not whole": {"backup", `{"backup":{"source":"~/r","drive":"Extra","folder":"Backups","keep_days":7,"hour":5,"time_zone":"Europe/Dublin"}}`},
		"keeps no day":    {"backup", `{"backup":{"source":"~/r","drive":"/Volumes/Extra","folder":"Backups","hour":5,"time_zone":"Europe/Dublin"}}`},
		"no hour":         {"backup", `{"backup":{"source":"~/r","drive":"/Volumes/Extra","folder":"Backups","keep_days":7,"time_zone":"Europe/Dublin"}}`},
		"no backup zone":  {"backup", `{"backup":{"source":"~/r","drive":"/Volumes/Extra","folder":"Backups","keep_days":7,"hour":5}}`},
	} {
		write(t, c.content)
		if err := loaders[c.section](); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestACompleteFileLoads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingstest.Write(t, home, settingstest.Example())
	for section, load := range loaders {
		if err := load(); err != nil {
			t.Errorf("%s: %v", section, err)
		}
	}
}

// Intent: a cleanup limit below zero is refused rather than read as "delete
// everything" or as off (docs/settings.md).
func TestNegativeCleanupLimitsAreRefused(t *testing.T) {
	for _, key := range []string{"build_unused_hours", "temp_days", "free_floor_gb"} {
		write(t, `{"cache":{"`+key+`":-1}}`)
		if _, err := settings.LoadCache(); err == nil || !strings.Contains(err.Error(), "negative") {
			t.Errorf("%s: -1 was accepted: %v", key, err)
		}
	}
}
