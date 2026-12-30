package colabgpu

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Intent (Colab test copies get the files a Linux run needs, never keys): a
// *.env file is sent when every assignment is plainly harmless, such as an
// engine version and checksum, and left out when it holds or may hold a key.
func TestEnvFileContentDecidesWhetherItIsSent(t *testing.T) {
	checksum := strings.Repeat("0123456789abcdef", 8)
	for _, tc := range []struct {
		name, file, body string
		holdsKey         bool
	}{
		{"version and checksum", "tools/ci/godot-version.env",
			"# Engine build used by CI.\n# SHA512 comes from the release sums.\nGODOT_VERSION=4.7.2\nGODOT_SHA512=" + checksum + "\n", false},
		{"listing config", "fastlane/play.env",
			"PLAY_APP_NAME=example\nPLAY_PACKAGE_NAME=com.example.app\nPLAY_METADATA_PATH=fastlane/metadata/android\nPLAY_TRACK=internal\n", false},
		{"quoted harmless value", "deploy/app.env", "APP_NAME=\"Example App\" # display name\n", false},
		{"empty or comments", "deploy/notes.env", "# Nothing here yet.\n\n", false},
		{"export line", "tools/ci/version.env", "export ENGINE_VERSION=1.2.3\n", false},
		{"checksum under another name", "tools/ci/sums.env", "HASH=" + checksum + "\n", false},
		{"key field", "config/api.env", "API_KEY=not-a-real-key\n", true},
		{"token field", "config/service.env", "SERVICE_TOKEN=not-a-real-token\n", true},
		{"camel case secret", "config/app.env", "clientSecret=not-a-real-secret\n", true},
		{"empty key field", "config/empty.env", "API_KEY=\n", true},
		{"url with password", "config/db.env", "DATABASE_URL=postgres://user:not-a-real-pass@db.example/app\n", true},
		{"provider token under another name", "config/token.env", "GREETING=ghp_" + strings.Repeat("a", 36) + "\n", true},
		{"unknown random hex", "config/random.env", "SOME_VALUE=" + checksum + "\n", true},
		{"unknown random mixed value", "config/random.env", "SOME_VALUE=" + strings.Repeat("Ab3", 16) + "\n", true},
		{"key in a comment", "config/comment.env", "# old: ghp_" + strings.Repeat("b", 36) + "\nAPP_NAME=example\n", true},
		{"private key value", "config/private.env", "SIGNING_BLOCK=\"-----BEGIN PRIVATE KEY-----\\nabc\\n-----END PRIVATE KEY-----\"\n", true},
		{"not an assignment", "config/script.env", "echo hello\n", true},
		{"shell expansion", "config/path.env", "PATH=$TOOLS/bin:$PATH\n", true},
		{"placeholder", "config/placeholder.env", "SOME_VALUE=<put value here>\n", true},
		{"unquoted whitespace", "config/command.env", "COMMAND=go test ./...\n", true},
		{"quoted value with trailing text", "config/quote.env", "SOME_VALUE=\"abc\" trailing\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := envHoldsKey([]byte(tc.body)); got != tc.holdsKey {
				t.Errorf("envHoldsKey(%q) = %t, want %t", tc.file+" "+tc.body, got, tc.holdsKey)
			}
		})
	}
}

// Intent: .env and .env.* are never sent, while *.env names are judged by content.
func TestEnvFileNames(t *testing.T) {
	for name, want := range map[string][2]bool{
		".env":                {true, true},
		".env.example":        {true, false},
		".env.local":          {true, false},
		".envrc":              {false, false},
		"godot-version.env":   {false, true},
		"fastlane/play.env":   {false, true}, // checked by its base name
		"play.env":            {false, true},
		"config/settings.env": {false, true},
	} {
		base := filepath.Base(name)
		if got := dotEnvName(base); got != want[0] {
			t.Errorf("dotEnvName(%q) = %t, want %t", name, got, want[0])
		}
		if got := envName(base); got != want[1] {
			t.Errorf("envName(%q) = %t, want %t", name, got, want[1])
		}
	}
}

// Intent: through pack, a tracked *.env file holding only a version and
// checksum reaches the archive, a *.env file holding a key and a harmless .env
// do not, and the left-out list names them.
func TestPackSendsSafeEnvAndLeavesSecretEnvOut(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	checksum := strings.Repeat("0123456789abcdef", 8)
	write(".env", "APP_ENV=production\n")
	write(".env.example", "SERVICE_TOKEN=\n")
	write("tools/ci/godot-version.env", "GODOT_VERSION=4.7.2\nGODOT_SHA512="+checksum+"\n")
	write("config/secrets.env", "API_KEY=not-a-real-key\n")
	write("pkg/code.go", "package pkg\n")
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	dst := filepath.Join(t.TempDir(), "code.tar.gz")
	leftOut, err := pack(context.Background(), dir, dst)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(leftOut)
	if want := []string{".env", ".env.example", "config/secrets.env"}; !slices.Equal(leftOut, want) {
		t.Errorf("left out %v, want %v", leftOut, want)
	}
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zip, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	sent := map[string]string{}
	for r := tar.NewReader(zip); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		sent[h.Name] = string(body)
	}
	want := map[string]string{
		"tools/ci/godot-version.env": "GODOT_VERSION=4.7.2\nGODOT_SHA512=" + checksum + "\n",
		"pkg/code.go":                "package pkg\n",
	}
	if len(sent) != len(want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
	for name, body := range want {
		if sent[name] != body {
			t.Errorf("sent %q, want %q", sent, want)
		}
	}
}
