package fmguard

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// Intent, from the approved goal for fm-guard: a tool-call hook that refuses
// long sleeps and, where the settings file asks, kept Python runs, and allows
// everything when it fails. The
// input is the shape Claude Code sends a PreToolUse hook, and the answer is the
// shape it reads.

func answer(t *testing.T, in io.Reader, wait time.Duration) string {
	t.Helper()
	var out strings.Builder
	run(in, &out, wait)
	return out.String()
}

func TestDeniesInTheHookAnswerShape(t *testing.T) {
	out := answer(t, strings.NewReader(`{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"sleep 600","description":"Wait for CI"}}`), limit)
	var got struct {
		Hook struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("answer %q: %v", out, err)
	}
	if got.Hook.Event != "PreToolUse" || got.Hook.Decision != "deny" || !strings.Contains(got.Hook.Reason, "sleep") {
		t.Errorf("answer = %+v, want a PreToolUse deny naming the sleep", got.Hook)
	}
}

func TestSaysNothingWhenItCannotJudge(t *testing.T) {
	for name, input := range map[string]string{
		"empty":            "",
		"not JSON":         "python3 x.py",
		"cut short":        `{"tool_name":"Bash","tool_input":{"command":"python3`,
		"wrong type":       `{"tool_name":"Bash","tool_input":{"command":["python3"]}}`,
		"another tool":     `{"tool_name":"Monitor","tool_input":{"command":"sleep 600"}}`,
		"background sleep": `{"tool_name":"Bash","tool_input":{"command":"sleep 600","run_in_background":true}}`,
		"allowed shell":    `{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}`,
	} {
		if out := answer(t, strings.NewReader(input), limit); out != "" {
			t.Errorf("%s: answer = %q, want none", name, out)
		}
	}
}

func TestReadsTheWorkingDirectoryForKeptPython(t *testing.T) {
	home := t.TempDir()
	rules := settingstest.Example()
	rules.Guard.RefusePython = true
	settingstest.Write(t, home, rules)
	t.Setenv("HOME", home)
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	call := func(command string) string {
		return `{"tool_name":"Bash","cwd":` + strconv.Quote(repo) +
			`,"tool_input":{"command":` + strconv.Quote(command) + `}}`
	}
	if out := answer(t, strings.NewReader(call(`python3 -c 'print(1)'`)), limit); out != "" {
		t.Errorf("inline Python = %q, want it allowed", out)
	}
	out := answer(t, strings.NewReader(call(`python3 scripts/tally.py`)), limit)
	if !strings.Contains(out, "Python that would be kept") {
		t.Errorf("kept Python = %q, want the Python refusal", out)
	}
	oneoff := filepath.Join(t.TempDir(), "oneoff.py")
	if out := answer(t, strings.NewReader(call("python3 "+oneoff)), limit); out != "" {
		t.Errorf("script outside the repo = %q, want it allowed", out)
	}
}

func TestGivesUpWhenItsInputStalls(t *testing.T) {
	in, writer := io.Pipe()
	defer writer.Close()
	done := make(chan string, 1)
	go func() { done <- answer(t, in, 10*time.Millisecond) }()
	select {
	case out := <-done:
		if out != "" {
			t.Errorf("answer = %q, want none", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not give up on a stalled input")
	}
}

// Intent: a Mac with no settings file keeps the sleep rule and has no Python rule.
func TestNoSettingsKeepsTheOtherRules(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if out := answer(t, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"python3 -m pytest"}}`), limit); out != "" {
		t.Errorf("kept Python with no settings = %q, want it allowed", out)
	}
	if out := answer(t, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"sleep 600"}}`), limit); !strings.Contains(out, "deny") {
		t.Errorf("a long sleep with no settings = %q, want a deny", out)
	}
}
