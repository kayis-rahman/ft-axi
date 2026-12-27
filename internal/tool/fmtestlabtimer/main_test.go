package fmtestlabtimer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
)

// Intent: any argument the command does not know exits 2, only an exact
// --dry-run is a dry run, and no typo dispatches a Test Lab rotation.
func TestOnlyKnownArgumentsAct(t *testing.T) {
	// A wrongly accepted install or uninstall must not reach this computer's
	// launchd job.
	home := t.TempDir()
	settingstest.Write(t, home, settingstest.Example())
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())

	cases := []struct {
		args     string
		exit     int
		requests string
	}{
		{"tick", 0, "GET POST"},
		{"tick --dry-run", 0, "GET"},
		{"dispatch alpha", 0, "POST"},
		{"tick --dryrun", 2, ""},
		{"tick -dry-run", 2, ""},
		{"tick --dry-run=true", 2, ""},
		{"tick dry-run", 2, ""},
		{"tick --dry-run --verbose", 2, ""},
		{"--dry-run tick", 2, ""},
		{"dispatch", 2, ""},
		{"dispatch alpha --dry-run", 2, ""},
		{"dispatch --dry-run", 2, ""},
		{"plan --dry-run", 2, ""},
		{"plist --dry-run", 2, ""},
		{"install --dry-run", 2, ""},
		{"uninstall --dry-run", 2, ""},
		{"tik", 2, ""},
		{"dispatch delta", 2, ""},
		// Nothing at all is the status view.
		{"", 0, ""},
	}
	// A Sunday after the daily start, so a live tick has a rotation to dispatch.
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	for _, c := range cases {
		t.Run(c.args, func(t *testing.T) {
			var requests []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method)
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				w.Write([]byte(`{"total_count":0}`))
			}))
			client := &testlab.Client{BaseURL: s.URL, HTTP: s.Client(), Token: func(context.Context) (string, error) { return "token", nil }}
			exit := run(strings.Fields(c.args), client, now, io.Discard)
			// Close waits for the handlers, so requests is complete and safe to read.
			s.Close()
			if exit != c.exit {
				t.Errorf("exit %d, want %d", exit, c.exit)
			}
			if want := strings.Fields(c.requests); !slices.Equal(requests, want) {
				t.Errorf("requests %v, want %v", requests, want)
			}
		})
	}
}

// Intent: a timer with no settings fails loudly, never runs nothing in silence.
func TestNoSettingsFailsLoudly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	for _, line := range []string{"plan", "tick", "tick --dry-run", "dispatch alpha", "install"} {
		var out strings.Builder
		client := &testlab.Client{BaseURL: "http://127.0.0.1:0", HTTP: http.DefaultClient, Token: func(context.Context) (string, error) { return "token", nil }}
		code := run(strings.Fields(line), client, time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC), &out)
		if code != 1 || !strings.Contains(out.String(), "no settings file") {
			t.Errorf("%q exited %d with %q", line, code, out.String())
		}
	}
}
