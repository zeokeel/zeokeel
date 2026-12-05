// Remaining ordering cases of DSH
// packages/subagent/subagent-codex/tests/subagent-codex.spec.ts: which
// observation wins when a server request, an early item and the turn/start
// reply arrive out of the documented order, and which mismatched associations
// fail the run before they can contribute a diagnostic.
//
// DSH asserts these through the same in-memory protocol peer the Go harness
// already provides (`wirePeer`), so the ordering matrix is driven here through
// the public wire surface instead of `vi.spyOn` on wire internals: the arrival
// order is produced by the peer, not by mutating private fields.

package subagentcodex_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentcodex "github.com/zeokeel/zeokeel/packages/subagent/subagent-codex"
)

// turnOutcome is one settled wire turn.
type turnOutcome struct {
	result subagent.Result
	err    error
}

// beginTurn starts one wire turn on an already started thread.
func beginTurn(t *testing.T, wire *subagentcodex.CodexAppServerWire) <-chan turnOutcome {
	t.Helper()
	done := make(chan turnOutcome, 1)
	go func() {
		result, err := wire.RunTurn(context.Background(), []string{"do the task"})
		done <- turnOutcome{result: result, err: err}
	}()
	return done
}

// awaitServerResponse waits for the wire's reply (result or error) to one
// server request.
func (p *wirePeer) awaitServerResponse(t *testing.T, id string) map[string]any {
	t.Helper()
	return p.await(t, func(frame map[string]any) bool {
		_, hasResult := frame["result"]
		_, hasError := frame["error"]
		return frame["id"] == id && (hasResult || hasError)
	})
}

// approvalRequest builds one unattended approval request frame.
func approvalRequest(id, method, threadID, turnID string, decisions any) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method,
		"params": map[string]any{
			"threadId": threadID, "turnId": turnID, "availableDecisions": decisions,
		},
	}
}

// awaitTurnCommitted blocks until the wire has committed the turn id from the
// turn/start reply. Interrupt is a no-op before that commit and observable
// after it, so it doubles as the barrier DSH gets from `await nextTask()`.
func awaitTurnCommitted(t *testing.T, wire *subagentcodex.CodexAppServerWire, peer *wirePeer) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		wire.Interrupt()
		peer.mu.Lock()
		for index, frame := range peer.frames {
			if frame["method"] == "turn/interrupt" {
				peer.frames = append(peer.frames[:index], peer.frames[index+1:]...)
				peer.mu.Unlock()
				return
			}
		}
		peer.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the turn id never committed")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// completedTurn is the pair of frames that complete one turn legitimately.
func completedTurn(t *testing.T, peer *wirePeer) {
	t.Helper()
	peer.send(t,
		map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
			"threadId": "thread-1", "turnId": "turn-1",
			"item": map[string]any{"type": "agentMessage", "text": "answer", "phase": "final_answer"},
		}},
		map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
			"threadId": "thread-1", "turn": map[string]any{"id": "turn-1", "status": "completed"},
		}},
	)
}

// TestCodexKeepsTheNewestRequestDiagnosticOverAReplayedEarlyItem ports "keeps a
// newer request diagnostic after replaying an older early item": the early
// declined item has an older observation order than the later approval
// request, so replaying it after the turn id commits must not overwrite the
// newer fact.
func TestCodexKeepsTheNewestRequestDiagnosticOverAReplayedEarlyItem(t *testing.T) {
	wire, peer := startWire(t, subagentcodex.PermissionNever, "")
	startThread(t, wire, peer)
	done := beginTurn(t, wire)

	// The early declined item arrives before the turn/start reply, so the wire
	// records it as an early notification with its own order.
	turnStart := peer.awaitMethod(t, "turn/start")
	peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
		"threadId": "thread-1", "turnId": "turn-1",
		"item": map[string]any{"type": "fileChange", "status": "declined"},
	}})
	// A newer approval request also arrives while the turn id is provisional.
	peer.send(t, approvalRequest("newer-command-request",
		"item/commandExecution/requestApproval", "thread-1", "turn-1", []any{"cancel"}))
	peer.awaitServerResponse(t, "newer-command-request")

	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
		"turn": map[string]any{"id": "turn-1"},
	}})
	completedTurn(t, peer)

	settled := <-done
	if settled.err != nil {
		t.Fatalf("turn: %v", settled.err)
	}
	if settled.result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q", settled.result.StopReason)
	}
	diagnostic, ok := wire.CollectDiagnostic()
	if !ok || !strings.Contains(diagnostic, "request: command approval") {
		t.Fatalf("diagnostic = %q", diagnostic)
	}
}

// TestCodexFailsTheRunOnUnknownRequestsOrWrongAssociation ports "fails the run
// on unknown requests or wrong request association": every unsupported,
// malformed, or misaddressed server request answers with -32603 and fails the
// run.
func TestCodexFailsTheRunOnUnknownRequestsOrWrongAssociation(t *testing.T) {
	cases := []struct {
		name        string
		frame       map[string]any
		detail      string
		afterCommit bool
	}{
		{"unknown method", map[string]any{
			"jsonrpc": "2.0", "id": "unknown", "method": "future/request",
			"params": map[string]any{"threadId": "thread-1", "turnId": "turn-1"},
		}, "unsupported app-server request", true},
		{"no offered decision", approvalRequest("approval",
			"item/commandExecution/requestApproval", "thread-1", "turn-1", []any{"accept"}),
			"offered no unattended approval decision", false},
		{"malformed decisions", approvalRequest("malformed-approval",
			"item/fileChange/requestApproval", "thread-1", "turn-1", "decline"),
			"offered no unattended approval decision", false},
		{"another thread", approvalRequest("thread",
			"item/fileChange/requestApproval", "thread-2", "turn-1", []any{"decline"}),
			"referenced another thread", false},
		{"another turn", approvalRequest("turn",
			"item/fileChange/requestApproval", "thread-1", "turn-2", []any{"decline"}),
			"referenced another turn", true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			wire, peer := startWire(t, subagentcodex.PermissionNever, "")
			startThread(t, wire, peer)
			done := beginTurn(t, wire)
			turnStart := peer.awaitMethod(t, "turn/start")
			peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
				"turn": map[string]any{"id": "turn-1"},
			}})
			if testCase.afterCommit {
				awaitTurnCommitted(t, wire, peer)
			}
			peer.send(t, testCase.frame)
			response := peer.awaitServerResponse(t, testCase.frame["id"].(string))
			errorFrame, ok := response["error"].(map[string]any)
			if !ok || errorFrame["code"] != float64(-32603) {
				t.Fatalf("response error = %v", response["error"])
			}
			if message, _ := errorFrame["message"].(string); !strings.Contains(message, testCase.detail) {
				t.Fatalf("response message = %q", message)
			}
			settled := <-done
			if settled.err == nil || !strings.Contains(settled.err.Error(), testCase.detail) {
				t.Fatalf("turn error = %v", settled.err)
			}
		})
	}
}

// TestCodexRejectsConflictingEarlyTurnIdentities ports "rejects conflicting
// early turn identities before accepting output": an early turn/started names
// one turn while the turn/start reply names another.
func TestCodexRejectsConflictingEarlyTurnIdentities(t *testing.T) {
	wire, peer := startWire(t, subagentcodex.PermissionNever, "")
	startThread(t, wire, peer)
	done := beginTurn(t, wire)
	turnStart := peer.awaitMethod(t, "turn/start")
	peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{
		"threadId": "thread-1", "turn": map[string]any{"id": "turn-early"},
	}})
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
		"turn": map[string]any{"id": "turn-response"},
	}})
	settled := <-done
	if settled.err == nil || !strings.Contains(settled.err.Error(), "did not match the active turn") {
		t.Fatalf("turn error = %v", settled.err)
	}
}

// TestCodexDropsDiagnosticsFromMismatchedEarlyObservations ports "does not
// retain a diagnostic from a mismatched early item" and "... mismatched
// provisional request": observations for a turn identity that loses the
// conflict never contribute a diagnostic.
func TestCodexDropsDiagnosticsFromMismatchedEarlyObservations(t *testing.T) {
	cases := []struct {
		name  string
		frame map[string]any
	}{
		{"early item", map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
			"threadId": "thread-1", "turnId": "turn-early",
			"item": map[string]any{"type": "fileChange", "status": "declined"},
		}}},
		{"provisional request", approvalRequest("provisional-approval",
			"item/commandExecution/requestApproval", "thread-1", "turn-early", []any{"cancel"})},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			wire, peer := startWire(t, subagentcodex.PermissionNever, "")
			startThread(t, wire, peer)
			done := beginTurn(t, wire)
			turnStart := peer.awaitMethod(t, "turn/start")
			peer.send(t, testCase.frame)
			if id, ok := testCase.frame["id"].(string); ok {
				peer.awaitServerResponse(t, id)
			}
			peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
				"turn": map[string]any{"id": "turn-response"},
			}})
			settled := <-done
			if settled.err == nil || !strings.Contains(settled.err.Error(), "did not match the active turn") {
				t.Fatalf("turn error = %v", settled.err)
			}
			if diagnostic, ok := wire.CollectDiagnostic(); ok {
				t.Fatalf("a mismatched observation retained a diagnostic: %q", diagnostic)
			}
		})
	}
}

// TestCodexRejectsEarlyRequestsAndConflictingNotifications ports "rejects
// conflicting early notifications and requests before turn/start": a request
// that precedes turn/start is fatal, and two early identities in one chunk
// conflict.
func TestCodexRejectsEarlyRequestsAndConflictingNotifications(t *testing.T) {
	t.Run("request before turn/start", func(t *testing.T) {
		wire, peer := startWire(t, subagentcodex.PermissionNever, "")
		startThread(t, wire, peer)
		peer.send(t, approvalRequest("too-early",
			"item/fileChange/requestApproval", "thread-1", "turn-1", []any{"decline"}))
		response := peer.awaitServerResponse(t, "too-early")
		errorFrame, ok := response["error"].(map[string]any)
		if !ok || errorFrame["code"] != float64(-32603) {
			t.Fatalf("response error = %v", response["error"])
		}
		_, err := wire.RunTurn(context.Background(), []string{"do the task"})
		if err == nil || !strings.Contains(err.Error(), "before turn/start") {
			t.Fatalf("turn error = %v", err)
		}
	})
	t.Run("conflicting early notifications", func(t *testing.T) {
		wire, peer := startWire(t, subagentcodex.PermissionNever, "")
		startThread(t, wire, peer)
		done := beginTurn(t, wire)
		peer.awaitMethod(t, "turn/start")
		peer.send(t,
			map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{
				"threadId": "thread-1", "turn": map[string]any{"id": "turn-1"},
			}},
			map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
				"threadId": "thread-1", "turnId": "turn-2",
				"item": map[string]any{"type": "agentMessage", "text": "wrong", "phase": "final_answer"},
			}},
		)
		settled := <-done
		if settled.err == nil || !strings.Contains(settled.err.Error(), "conflicting turns") {
			t.Fatalf("turn error = %v", settled.err)
		}
	})
}

// TestCodexRecordsUnattendedDiagnosticAcrossTheCommitBoundary guards the
// request-handler/commit race: the association check and the diagnostic record
// are two separate lock acquisitions, so a request that arrives exactly as the
// turn id commits must still contribute its fixed fact. DSH's synchronous
// handler makes the check and the record atomic, so losing the fact there would
// be a port-only divergence.
func TestCodexRecordsUnattendedDiagnosticAcrossTheCommitBoundary(t *testing.T) {
	for iteration := 0; iteration < 100; iteration++ {
		wire, peer := startWire(t, subagentcodex.PermissionNever, "")
		startThread(t, wire, peer)
		done := beginTurn(t, wire)
		turnStart := peer.awaitMethod(t, "turn/start")
		peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
			"turn": map[string]any{"id": "turn-1"},
		}})
		// No barrier: the approval request races the turn-id commit.
		peer.send(t, approvalRequest("srv-1", "item/commandExecution/requestApproval",
			"thread-1", "turn-1", []any{"decline"}))
		peer.awaitServerResponse(t, "srv-1")
		completedTurn(t, peer)
		settled := <-done
		if settled.err != nil {
			t.Fatalf("iteration %d: %v", iteration, settled.err)
		}
		diagnostic, ok := wire.CollectDiagnostic()
		if !ok || !strings.Contains(diagnostic, "request: command approval") {
			t.Fatalf("iteration %d: diagnostic = %q", iteration, diagnostic)
		}
		wire.Close()
	}
}
