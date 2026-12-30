// Package settingstest writes a settings file for a test. Its values name
// nobody's real accounts, repositories, drives or models.
package settingstest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// Example returns a complete settings file.
func Example() settings.Settings {
	model := "https://models.example/m/"
	hour := 5
	return settings.Settings{
		Browser: &settings.Browser{Profiles: map[string]settings.Profile{
			"work": {Port: 9301, Label: "Example - Work", Colour: "#F29900", ColourName: "orange"},
			"play": {Port: 9302, Label: "Example - Play", Colour: "#188038", ColourName: "green"},
		}},
		Cache: &settings.Cache{},
		Nightly: &settings.Nightly{GitHubOwner: "example", TimeZone: "Europe/Dublin", Jobs: []settings.Job{
			{Repo: "alpha", Workflow: "ci.yml"},
			{Repo: "beta", Workflow: "nightly.yml"},
		}},
		Testlab: &settings.Testlab{GitHubOwner: "example", Rotation: map[string]string{
			"sunday": "alpha", "monday": "alpha", "tuesday": "beta", "wednesday": "gamma",
			"thursday": "alpha", "friday": "beta", "saturday": "gamma",
		}},
		Chat: &settings.Chat{Model: "example-model", LoadedMiB: 10000, ServerArgs: []string{"--temp", "1.0"},
			Builds: []settings.Build{
				{MinGPUMiB: 35000, Context: 131072, Files: []string{model + "large-00001-of-00002.gguf", model + "large-00002-of-00002.gguf"}},
				{MinGPUMiB: 20000, Context: 65536, Files: []string{model + "middle-00001-of-00002.gguf", model + "middle-00002-of-00002.gguf"}},
				{MinGPUMiB: 0, Context: 16384, Files: []string{model + "small-00001-of-00002.gguf", model + "small-00002-of-00002.gguf"}},
			}},
		ColabTest: &settings.ColabTest{FirstAccount: "2", MonthlyUnits: 30, Account2Floor: 25,
			Repos: []settings.ColabRepo{{Repo: "example/alpha", Apt: []string{"libfontconfig1"},
				Tools: []settings.ColabTool{{Name: "go", URL: "https://example.com/go.tar.gz", SHA256: strings.Repeat("0", 64)}},
				Env:   map[string]string{"PATH": "$TOOLS/go/go/bin:$PATH"}}}},
		Stores: &settings.Stores{TimeZone: "Europe/Dublin", Apps: []settings.App{
			{Name: "Alpha", AppStoreID: "1000000001", PlayPackage: "com.example.alpha"},
			{Name: "Beta", AppStoreID: "1000000002", PlayPackage: "com.example.beta", ItchURL: "https://example.itch.io/beta"},
			{Name: "Gamma", AppStoreID: "1000000003", PlayPackage: "com.example.gamma", TapTapID: "1000000003"},
		}},
		Backup: &settings.Backup{Source: "~/Library/Application Support/example", Drive: "/Volumes/Extra", Folder: "Backups/example",
			KeepDays: 7, Hour: &hour, TimeZone: "Europe/Dublin"},
		Codespace: &settings.Codespace{Repo: "example/alpha", BudgetChecked: "2026-01-02"},
		CI: &settings.CI{GitHubOwner: "example", Repos: []string{"alpha", "beta"}, GitHubMinutes: 2000,
			CircleCI: &settings.CircleCI{OrgID: "00000000-0000-0000-0000-000000000001", Credits: 30000, ResetDay: 5}},
	}
}

// Write puts s where a program with the home folder home reads it.
func Write(t testing.TB, home string, s settings.Settings) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config", "ft-axi")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}
