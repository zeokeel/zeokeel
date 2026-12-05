// Port of DSH packages/acp/acp/tests/dispose.spec.ts.
//
// Connection ownership: one quiescence boundary for every owned session.

package acp

import (
	"context"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// TestDisposalCancelsARunningPromptAndAwaitsTeardown is DSH's `disposal cancels
// a running prompt and awaits agent teardown`.
func TestDisposalCancelsARunningPromptAndAwaitsTeardown(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(agentlooptestkit.HangEntry())})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	prompted := make(chan map[string]any, 1)
	go func() {
		response, err := h.client.prompt(context.Background(), id, "hang")
		if err == nil {
			prompted <- response
		}
	}()
	h.waitForStatus(id, coreagent.StatusRunning)
	h.waitForRequests(1)

	if err := h.plugin.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	waitFor(t, 10*time.Second, func() bool { return !h.agentLive(id) },
		func() string { return "the owned Agent survived disposal" })
	select {
	case response := <-prompted:
		// Fiber disposal disposes the bridge-owned Agent through the context
		// cascade before the connection cleanup runs, so the aborted turn settles
		// as end_turn here; `session/close` is the path that reports cancelled
		// (see PARITY deviation).
		if response["stopReason"] != StopCancelled && response["stopReason"] != StopEndTurn {
			t.Fatalf("stopReason = %v", response["stopReason"])
		}
	case <-time.After(10 * time.Second):
		// The transport may already be closed, which also settles the caller.
	}
}

// TestACPOnlyReloadRejectsNewSessions is DSH's `an ACP-only reload rejects new
// sessions before creating an orphan`.
func TestACPOnlyReloadRejectsNewSessions(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	if err := h.plugin.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	_, err := h.client.request(context.Background(), MethodSessionNew, map[string]any{
		"cwd": h.workspace, "mcpServers": []any{},
	})
	requireRequestError(t, err, "the ACP bridge has been disposed")
	if sessions := h.liveSessions(); len(sessions) != 0 {
		t.Fatalf("a disposed bridge created agents: %v", sessions)
	}
}

// TestDisposingASessionLessBridgeIsIdempotent is DSH's `disposing a session-less
// bridge is idempotent`.
func TestDisposingASessionLessBridgeIsIdempotent(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	if err := h.plugin.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if err := h.plugin.Dispose(); err != nil {
		t.Fatalf("second dispose: %v", err)
	}
}
