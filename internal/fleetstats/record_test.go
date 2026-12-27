package fleetstats

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary stands in for infinitary-task-axi when this is set: it
// writes the arguments it got as the one row of its answer.
const standIn = "FLEETSTATS_STAND_IN"

func TestMain(m *testing.M) {
	mode := os.Getenv(standIn)
	if mode == "" {
		os.Exit(m.Run())
	}
	args := os.Args[1:]
	for i, a := range args {
		if a == "--out" {
			b, _ := json.Marshal(map[string]any{"args": strings.Join(args, "|"), "out": args[i+1]})
			if err := os.WriteFile(args[i+1], append(b, '\n'), 0o600); err != nil {
				os.Exit(1)
			}
		}
	}
	// The answer's summary lines are those the real command prints.
	fmt.Printf("row_count: 1\nengine_cut: %v\n", mode == "cut")
	if mode == "refuse" {
		fmt.Println("code: REFUSED")
		os.Exit(1)
	}
}

// Intent: fm-stats reads the record through the app's own command and leaves
// nothing behind.
func TestAppRecordPassesTheQueryAndRemovesItsFile(t *testing.T) {
	t.Setenv(standIn, "ok")
	scratch := t.TempDir()
	rows, err := AppRecord(os.Args[0], scratch)(Query{"q", "SELECT ?"}, "7", "DEMO")
	if err != nil {
		t.Fatal(err)
	}
	out := rows[0].Str("out")
	if want := "sql|--query|SELECT ?|--out|" + out + "|--param|7|--param|DEMO"; rows[0].Str("args") != want {
		t.Errorf("args = %q, want %q", rows[0].Str("args"), want)
	}
	if !filepath.IsAbs(out) || !strings.HasPrefix(out, scratch) {
		t.Errorf("rows file %q is not under %q", out, scratch)
	}
	if left, _ := os.ReadDir(scratch); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// Intent: figures come from whole answers or not at all.
func TestAppRecordFailsOnACutOrRefusedAnswer(t *testing.T) {
	for mode, say := range map[string]string{"cut": "cut the answer short", "refuse": "REFUSED"} {
		t.Setenv(standIn, mode)
		rows, err := AppRecord(os.Args[0], t.TempDir())(Query{"q", "SELECT 1"})
		if err == nil || !strings.Contains(err.Error(), say) || rows != nil {
			t.Errorf("%s: rows = %v err = %v", mode, rows, err)
		}
	}
}
