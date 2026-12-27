package oldnames

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinkReplacesAProgramAndRemovesAStaleRetiredLink(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, filepath.Join(dir, "ft-axi"), "ft-axi")
	writeProgram(t, filepath.Join(dir, "fm-sim"), "an earlier build")
	if err := os.Symlink("ft-axi", filepath.Join(dir, "colabjobs")); err != nil {
		t.Fatal(err)
	}
	if err := Link(dir, "ft-axi", []string{"fm-sim"}); err != nil {
		t.Fatal(err)
	}
	if to, err := filepath.EvalSymlinks(filepath.Join(dir, "fm-sim")); err != nil || to != resolved(t, filepath.Join(dir, "ft-axi")) {
		t.Errorf("fm-sim leads to %q, %v", to, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "colabjobs")); !os.IsNotExist(err) {
		t.Errorf("the stale colabjobs link remained: %v", err)
	}
}

func TestLinkKeepsARealProgramOrAnotherLinkUnderARetiredName(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, filepath.Join(dir, "ft-axi"), "ft-axi")
	helper := filepath.Join(dir, "other-app-helper")
	writeProgram(t, helper, "other app helper")
	path := filepath.Join(dir, "colabjobs")
	writeProgram(t, path, "other app helper")
	if err := Link(dir, "ft-axi", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "other app helper" {
		t.Errorf("the real colabjobs program became %q, %v", got, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(helper, path); err != nil {
		t.Fatal(err)
	}
	if err := Link(dir, "ft-axi", nil); err != nil {
		t.Fatal(err)
	}
	if to, err := filepath.EvalSymlinks(path); err != nil || to != resolved(t, helper) {
		t.Errorf("the colabjobs link to the other app's helper became %q, %v", to, err)
	}
}

func writeProgram(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// resolved follows a temp folder's own symlinks, such as /var to /private/var on macOS.
func resolved(t *testing.T, path string) string {
	t.Helper()
	to, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return to
}
