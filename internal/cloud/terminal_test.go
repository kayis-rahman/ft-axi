package cloud

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

const terminalHelperEnv = "FT_AXI_TERMINAL_TEST_HELPER"

// The helper prints the answer and exits at once, as claude can after a session
// is created; the answer must still arrive, including when a session is real.
func TestRunTerminalKeepsTheAnswerOfAProgramThatExitsAtOnce(t *testing.T) {
	if os.Getenv(terminalHelperEnv) == "1" {
		_, _ = os.Stdout.WriteString("Created cloud session: Test\nView: https://claude.ai/code/session_01Test\nResume with: claude --teleport session_01Test\n")
		os.Exit(0)
	}
	for i := 0; i < 40; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRunTerminalKeepsTheAnswerOfAProgramThatExitsAtOnce$")
		cmd.Env = append(os.Environ(), terminalHelperEnv+"=1")
		said, err := runTerminal(cmd)
		if err != nil {
			t.Fatalf("run %d: %v: %q", i, err, said)
		}
		if !strings.Contains(said, "Resume with: claude --teleport session_01Test") {
			t.Fatalf("run %d lost the answer: %q", i, said)
		}
	}
}
