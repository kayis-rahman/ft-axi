// The intent under test: the walk is a command of ft-axi that carries no
// account, model or price of its own, and spends only what it is told it may.
package ftflowwalk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/invocation"
)

func command(t *testing.T, wantCode int, args ...string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	invocation.Set(false, []string{"flow", "walk"})
	t.Cleanup(func() { invocation.Set(false, nil) })
	var out, warn strings.Builder
	if code := run(context.Background(), args, &out, &warn); code != wantCode {
		t.Fatalf("%v exited %d, want %d; printed: %s", args, code, wantCode, out.String())
	}
	return out.String()
}

func file(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "walk.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSpendingNeedsALimitAndAnOwner(t *testing.T) {
	// Refused before the job file is read or a browser started.
	for args, says := range map[string]string{
		"clips none.json --owner KEY-1":    "--max-credits is required",
		"clips none.json --max-credits 24": "--owner is required",
		"stills none.json":                 "--owner is required",
	} {
		if out := command(t, 2, strings.Fields(args)...); !strings.Contains(out, says) {
			t.Errorf("%s: %s", args, out)
		}
	}
}

func TestAJobFileHoldsEverythingAndNothingUnknown(t *testing.T) {
	const flow = `"flow":{"profile":"work","project":"https://flow.google.com/project/p","image_model":"i","video_model":"v","clip_credits":12}`
	for content, says := range map[string]string{
		`{"video":"a.mp4","out":"b.mp4",` + flow + `,"still":[]}`:           `unknown field \"still\"`,
		`{"video":"a.mp4",` + flow + `}`:                                    `\"out\" is required`,
		`{"video":"a.mp4","out":"b.mp4","flow":{"profile":"work"}}`:         `\"flow.project\" is required`,
		`{"video":"a.mp4","out":"b.mp4",` + flow + `,"rooms":[{"from":1}]}`: "rooms need a name",
	} {
		if out := command(t, 1, "plan", file(t, content)); !strings.Contains(out, says) {
			t.Errorf("%s: %s", content, out)
		}
	}
}
