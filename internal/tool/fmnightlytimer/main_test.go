package fmnightlytimer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
)

// Intent: a mistyped dry-run flag never runs live.
func TestAMistypedDryRunStartsNothing(t *testing.T) {
	home := t.TempDir()
	settingstest.Write(t, home, settingstest.Example())
	t.Setenv("HOME", home)
	var requests []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	client := &testlab.Client{BaseURL: s.URL, HTTP: s.Client(), Token: func(context.Context) (string, error) { return "token", nil }}
	for _, line := range []string{
		"tick --dryrun", "tick -dry-run", "tick --dry-run=true", "tick --dry-run=false",
		"tick dry-run", "--dry-run tick", "tick --dry-run --dry-run",
	} {
		var out strings.Builder
		if code := run(strings.Fields(line), client, &out); code != 2 || !strings.HasPrefix(out.String(), "error: ") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
	// Close waits for the handlers, so requests is complete and safe to read.
	s.Close()
	if len(requests) > 0 {
		t.Errorf("requests %v, want none", requests)
	}
}

// Intent: a timer with no settings fails loudly, never runs nothing in silence.
func TestNoSettingsFailsLoudly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	for _, line := range []string{"plan", "tick", "tick --dry-run", "install"} {
		var out strings.Builder
		client := &testlab.Client{BaseURL: "http://127.0.0.1:0", HTTP: http.DefaultClient, Token: func(context.Context) (string, error) { return "token", nil }}
		if code := run(strings.Fields(line), client, &out); code != 1 || !strings.Contains(out.String(), "no settings file") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
}
