// Real-product cases of DSH packages/subagent/subagent-codex/tests/
// (real-product.spec.ts, real-deepseek.e2e.ts, loader-composition.e2e.ts).
//
// They need the real `codex` app-server (DSH runs the package-local
// `@openai/codex` wrapper through Node) plus real DeepSeek/OpenAI credentials,
// and the real-product spec binds a fixture Responses endpoint to assert the
// exact answer text. None of that exists in this repository's test
// environment: the Go host resolves `codex` from PATH (HANDOFF §7 D7) and never
// downloads or ships one, and the suite runs without network access. The
// classification, lifecycle, and protocol behavior these cases assert is
// covered by the fake app-server suite (`codex_test.go`,
// `spec_more_test.go`, `spec_rollback_test.go`, `spec_order_test.go`), which
// re-executes this test binary as the app-server.

package subagentcodex_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	subagentcodex "github.com/zeokeel/zeokeel/packages/subagent/subagent-codex"
)

// TestRealCodexAppServer runs the provider against the real app-server when one
// is installed and real-product runs are explicitly enabled. Startup
// (initialize handshake plus ephemeral thread creation) is the assertion that
// does not depend on credentials; a configured machine can then drive a real
// turn, which is reported as-is because auth and model availability are
// operator state, not protocol behavior.
func TestRealCodexAppServer(t *testing.T) {
	if !realProductEnabled() {
		t.Skip("environment: real codex app-server runs need ZEOKEEL_REAL_CODEX=1 and the codex CLI (HANDOFF §7 D7: the host never downloads it)")
	}
	binary, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("environment: no `codex` executable on PATH (the host never downloads it, HANDOFF §7 D7)")
	}
	version, err := exec.Command(binary, "--version").Output()
	if err != nil {
		t.Skipf("environment: the real codex CLI is not runnable here: %v", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(version)), "codex-cli ") {
		t.Skipf("environment: unexpected codex version output %q", strings.TrimSpace(string(version)))
	}

	service := spawnRuntime(t)
	runSpec := subagentcodex.CodexRunSpec{
		Cwd:            t.TempDir(),
		PermissionMode: subagentcodex.DefaultPermissionMode,
		DisposeGraceMs: subagentcodex.DefaultDisposeGraceMs,
		Spawn:          service.Spawn,
	}
	run, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("Answer with the single word: ready")), runSpec)
	if err != nil {
		t.Fatalf("the real app-server must publish a run after thread creation: %v", err)
	}
	defer func() {
		if disposeErr := run.Dispose(); disposeErr != nil {
			t.Fatalf("dispose: %v", disposeErr)
		}
	}()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		// A categorized run failure is a legitimate real-product observation
		// (missing credentials, unavailable model); protocol failures are not.
		if strings.Contains(err.Error(), "unknown") {
			t.Fatalf("the real app-server run failed without a category: %v", err)
		}
		t.Logf("real codex run settled with a categorized failure: %v", err)
		return
	}
	t.Logf("real codex run: stop=%q output=%q diagnostic=%q", result.StopReason, outputText(result.Output), result.Diagnostic)
}

// realProductEnabled reports the opt-in for real-product runs.
func realProductEnabled() bool {
	return strings.TrimSpace(os.Getenv("ZEOKEEL_REAL_CODEX")) != ""
}
