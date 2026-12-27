package fmstats

import (
	"strings"
	"testing"
	"time"
)

// Intent: asking fm-stats for help prints the usage and exits 0, so a crew or
// script does not read it as a failure.
func TestHelpPrintsTheUsageAndExitsZero(t *testing.T) {
	for line, want := range map[string]string{
		"--help":        "Usage: fm-stats",
		"tokens --help": "Usage: fm-stats tokens",
		"review --help": "Usage: fm-stats review",
	} {
		t.Run(line, func(t *testing.T) {
			var stdout strings.Builder
			if status := cli(strings.Fields(line), &stdout); status != 0 {
				t.Errorf("exit status = %d", status)
			}
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("stdout = %q", stdout.String())
			}
		})
	}
}

// Intent: an unknown option or column is named and exits 2 before the record
// is read.
func TestRefusesAnUnknownOptionOrColumn(t *testing.T) {
	for line, want := range map[string]string{
		"tokens --nope":          "unknown flag --nope",
		"tokens --fields colour": `unknown field \"colour\" for tokens`,
		"review":                 "review needs --project",
	} {
		var stdout strings.Builder
		if status := cli(strings.Fields(line), &stdout); status != 2 {
			t.Errorf("%s: exit status = %d", line, status)
		}
		if !strings.HasPrefix(stdout.String(), "error: ") || !strings.Contains(stdout.String(), want) {
			t.Errorf("%s: stdout = %q", line, stdout.String())
		}
	}
}

// Intent: fm-stats gives the same figures for the same window, so a review can
// name one by its end and length.
func TestWindowEndsAtUntilAndReachesBackTheDays(t *testing.T) {
	w, err := window(7, "2026-12-26", time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	from, to := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	if !w.Since.Equal(from) || !w.Until.Equal(to) {
		t.Errorf("window = %v to %v", w.Since, w.Until)
	}
}
