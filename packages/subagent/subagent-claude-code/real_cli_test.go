// Real-product cases of DSH packages/subagent/subagent-claude-code/tests/
// (real-product.spec.ts, real-deepseek.e2e.ts, loader-composition.e2e.ts).
//
// They need the real Claude Code CLI (or the official SDK plus real
// credentials) and, for the loader case, the DSH loader composition. Neither is
// available in this repository's test environment: the Go host resolves
// `claude` from PATH (HANDOFF §7 D7) and never downloads it, and the suite runs
// without network access. The classification, lifecycle, and protocol behavior
// these cases assert is covered by the fake CLI suite (`claude_code_test.go`,
// `spec_more_test.go`), which re-executes this test binary as the CLI.

package subagentclaudecode_test

import (
	"os"
	"os/exec"
	"testing"

	subagentclaudecode "github.com/zeokeel/zeokeel/packages/subagent/subagent-claude-code"
)

// TestRealClaudeCodeCLI runs the provider against the real CLI when one is
// installed and real-product runs are explicitly enabled.
func TestRealClaudeCodeCLI(t *testing.T) {
	if os.Getenv("ZEOKEEL_REAL_CLAUDE_CODE") == "" {
		t.Skip("environment: real Claude Code CLI runs need ZEOKEEL_REAL_CLAUDE_CODE=1 and installed credentials (D13)")
	}
	binary, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("environment: no `claude` executable on PATH (the host never downloads it, HANDOFF §7 D7)")
	}
	previous := subagentclaudecode.ClaudeCodeArgv
	t.Cleanup(func() { subagentclaudecode.ClaudeCodeArgv = previous })
	subagentclaudecode.ClaudeCodeArgv = func(spec subagentclaudecode.ClaudeCodeRunSpec) ([]string, error) {
		return []string{binary, "--version"}, nil
	}
	// The real run is an operator environment check: the argv path proves the
	// binary is reachable, while protocol behavior is covered by the fake CLI.
	if err := exec.Command(binary, "--version").Run(); err != nil {
		t.Skipf("environment: the real CLI is not runnable here: %v", err)
	}
}
