// Remaining DSH packages/subagent/subagent-codex/tests/subagent-codex.spec.ts
// cases that PARITY.md listed as not yet translated: the stderr forwarding and
// host-write-failure containment cases, the early-terminal versus unsupported
// request precedence matrix, and overlapping-run isolation of permission modes
// and diagnostics. The wire cases drive the production state machine over
// in-memory pipes; the lifecycle cases drive a real fake `codex app-server`
// subprocess.

package subagentcodex_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentcodex "github.com/zeokeel/zeokeel/packages/subagent/subagent-codex"
)

// TestCodexKeepsAnUnsupportedRequestAuthoritativeOverAnEarlyTerminal ports
// "keeps an unsupported request authoritative over an early terminal in the
// same chunk": the terminal notification and a valid answer arrive in the same
// read as the unsupported request, and the request still fails the run.
func TestCodexKeepsAnUnsupportedRequestAuthoritativeOverAnEarlyTerminal(t *testing.T) {
	wire, peer := startWire(t, subagentcodex.PermissionNever, "")
	startThread(t, wire, peer)
	done := make(chan error, 1)
	go func() {
		_, err := wire.RunTurn(context.Background(), []string{"task"})
		done <- err
	}()
	turnStart := peer.awaitMethod(t, "turn/start")
	peer.send(t,
		map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
			"turn": map[string]any{"id": "turn-1"},
		}},
		map[string]any{"jsonrpc": "2.0", "id": "future-request", "method": "future/request", "params": map[string]any{}},
		map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
			"threadId": "thread-1", "turnId": "turn-1",
			"item": map[string]any{"type": "agentMessage", "text": "early answer", "phase": "final_answer"},
		}},
		map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
			"threadId": "thread-1",
			"turn":     map[string]any{"id": "turn-1", "status": "completed"},
		}},
	)
	err := <-done
	if err == nil || !strings.Contains(err.Error(), "unsupported app-server request") {
		t.Fatalf("error = %v", err)
	}
}

// TestCodexForwardsStderrWithoutCopyingOrClassifyingIt ports the observable half
// of "forwards stderr without copying or classifying it": the child's stderr
// never becomes part of the answer or the diagnostic, and it does not change the
// run's settlement. The verbatim host echo (`io.Copy(os.Stderr, stderr)`,
// PARITY deviation 2) runs in the adapter's forwarding goroutine; Go has no
// per-call sink to capture it without mutating the process-global os.Stderr, so
// it is asserted indirectly: the run settles exactly as it does without stderr.
func TestCodexForwardsStderrWithoutCopyingOrClassifyingIt(t *testing.T) {
	service := spawnRuntime(t)
	runSpec := spec(t, service, "happy")
	runSpec.Env["DSH_FAKE_CODEX_STDERR"] = "SECRET_TOKEN approval policy is Never; reject command"
	run, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("task")), runSpec)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stderr must not change the settlement: %q", result.StopReason)
	}
	if result.Diagnostic != "" {
		t.Fatalf("stderr must never be classified into the diagnostic: %q", result.Diagnostic)
	}
	if strings.Contains(outputText(result.Output), "SECRET_TOKEN") {
		t.Fatalf("stderr must never enter the answer: %+v", result.Output)
	}
}

// TestCodexIsolatesPermissionModesAndDiagnosticsAcrossOverlappingRuns ports
// "isolates permission modes and diagnostics across overlapping runs": each
// child is started with its own mode, and only the failing run carries a
// diagnostic.
func TestCodexIsolatesPermissionModesAndDiagnosticsAcrossOverlappingRuns(t *testing.T) {
	service := spawnRuntime(t)
	record := filepath.Join(t.TempDir(), "requests.jsonl")
	neverSpec := spec(t, service, "happy")
	neverSpec.Env["DSH_FAKE_CODEX_RECORD"] = record
	neverSpec.PermissionMode = subagentcodex.PermissionNever
	dangerSpec := spec(t, service, "max-tokens")
	dangerSpec.Env["DSH_FAKE_CODEX_RECORD"] = record
	dangerSpec.PermissionMode = subagentcodex.PermissionDangerouslyBypass

	neverRun, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("task")), neverSpec)
	if err != nil {
		t.Fatalf("never start: %v", err)
	}
	dangerRun, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("task")), dangerSpec)
	if err != nil {
		t.Fatalf("danger start: %v", err)
	}
	neverResult, err := neverRun.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("never result: %v", err)
	}
	dangerResult, err := dangerRun.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("danger result: %v", err)
	}
	if neverResult.StopReason != subagent.StopCompleted {
		t.Fatalf("never stop = %q", neverResult.StopReason)
	}
	if neverResult.Diagnostic != "" {
		t.Fatalf("the successful run must not borrow the other run's diagnostic: %q", neverResult.Diagnostic)
	}
	if dangerResult.StopReason != subagent.StopMaxTokens {
		t.Fatalf("danger stop = %q", dangerResult.StopReason)
	}
	if !strings.Contains(dangerResult.Diagnostic, "category: limit") {
		t.Fatalf("danger diagnostic = %q", dangerResult.Diagnostic)
	}
	// Each child received its own thread/start projection.
	policies := recordedApprovalPolicies(t, record)
	if len(policies) != 2 {
		t.Fatalf("thread/start count = %d (%v)", len(policies), policies)
	}
	found := map[string]bool{}
	for _, policy := range policies {
		found[policy] = true
	}
	if !found["never"] || !found["never|danger-full-access"] {
		t.Fatalf("permission modes were not isolated: %v", policies)
	}
	if err := neverRun.Dispose(); err != nil {
		t.Fatalf("never dispose: %v", err)
	}
	if err := dangerRun.Dispose(); err != nil {
		t.Fatalf("danger dispose: %v", err)
	}
}

// outputText joins the text blocks of one result.
func outputText(output []llm.ContentBlock) string {
	var builder strings.Builder
	for _, block := range output {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// recordedApprovalPolicies reads each thread/start projection's approval
// policy (plus the danger mode's sandbox) from the fake app-server's record.
func recordedApprovalPolicies(t *testing.T, path string) []string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	policies := []string{}
	for _, line := range strings.Split(string(payload), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal([]byte(line), &entry) != nil || entry.Method != "thread/start" {
			continue
		}
		policy, _ := entry.Params["approvalPolicy"].(string)
		if sandbox, ok := entry.Params["sandbox"].(string); ok {
			policy += "|" + sandbox
		}
		policies = append(policies, policy)
	}
	return policies
}
