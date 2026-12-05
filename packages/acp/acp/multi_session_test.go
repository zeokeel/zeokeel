// Port of DSH packages/acp/acp/tests/multi-session.spec.ts.
//
// Independent prompt admission, cancellation, and teardown per ACP session.

package acp

import (
	"context"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// TestMultiSessionDemultiplexesConcurrentAnswers is DSH's `demultiplexes
// concurrent answers by session id`.
func TestMultiSessionDemultiplexesConcurrentAnswers(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer-A")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer-B")),
	)})
	h.client.initialize()
	a := h.client.newSession(h.workspace)
	b := h.client.newSession(h.workspace)

	type settled struct {
		response map[string]any
		err      error
	}
	results := make(chan settled, 2)
	for _, id := range []string{a, b} {
		go func(id string) {
			response, err := h.client.prompt(context.Background(), id, "go "+id)
			results <- settled{response: response, err: err}
		}(id)
	}
	for range 2 {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatalf("prompt: %v", result.err)
			}
			if result.response["stopReason"] != StopEndTurn {
				t.Fatalf("stopReason = %v", result.response["stopReason"])
			}
		case <-time.After(15 * time.Second):
			t.Fatal("a concurrent prompt never settled")
		}
	}
	// Both prompts share one script, so either answer may belong to either
	// session; each session must receive exactly one distinct committed answer.
	waitFor(t, 5*time.Second, func() bool {
		texts := []string{h.client.messageTextFor(a), h.client.messageTextFor(b)}
		return (texts[0] == "answer-A" && texts[1] == "answer-B") ||
			(texts[0] == "answer-B" && texts[1] == "answer-A")
	}, func() string {
		return "answers = " + h.client.messageTextFor(a) + " / " + h.client.messageTextFor(b)
	})
}

// TestMultiSessionCancelsOneWithoutAffectingAnother is DSH's `cancels one
// session without affecting another`.
func TestMultiSessionCancelsOneWithoutAffectingAnother(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(
		agentlooptestkit.HangEntry(),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("B done")),
	)})
	h.client.initialize()
	a := h.client.newSession(h.workspace)
	b := h.client.newSession(h.workspace)

	pending := make(chan map[string]any, 1)
	go func() {
		response, err := h.client.prompt(context.Background(), a, "hang A")
		if err == nil {
			pending <- response
		}
	}()
	h.waitForStatus(a, coreagent.StatusRunning)
	h.waitForRequests(1)
	h.client.cancel(a)
	select {
	case response := <-pending:
		if response["stopReason"] != StopCancelled {
			t.Fatalf("stopReason = %v", response["stopReason"])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled prompt never settled")
	}
	response, err := h.client.prompt(context.Background(), b, "go B")
	if err != nil {
		t.Fatalf("prompt B: %v", err)
	}
	if response["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v", response["stopReason"])
	}
	waitFor(t, 5*time.Second, func() bool { return h.client.messageTextFor(b) == "B done" },
		func() string { return "B chunks = " + h.client.messageTextFor(b) })
}

// TestMultiSessionEnforcesOnePromptPerSessionIndependently is DSH's `enforces
// one in-flight prompt independently for each session`.
func TestMultiSessionEnforcesOnePromptPerSessionIndependently(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(
		agentlooptestkit.HangEntry(), agentlooptestkit.HangEntry(),
	)})
	h.client.initialize()
	a := h.client.newSession(h.workspace)
	b := h.client.newSession(h.workspace)

	settled := make(chan map[string]any, 2)
	for _, id := range []string{a, b} {
		go func(id string) {
			response, err := h.client.prompt(context.Background(), id, id)
			if err == nil {
				settled <- response
			}
		}(id)
	}
	h.waitForStatus(a, coreagent.StatusRunning)
	h.waitForStatus(b, coreagent.StatusRunning)
	h.waitForRequests(2)

	_, err := h.client.prompt(context.Background(), a, "again")
	requireRequestError(t, err, "already in flight")

	h.client.cancel(a)
	h.client.cancel(b)
	for range 2 {
		select {
		case response := <-settled:
			if response["stopReason"] != StopCancelled {
				t.Fatalf("stopReason = %v", response["stopReason"])
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a cancelled prompt never settled")
		}
	}
}

// TestMultiSessionDrainsEveryLiveSessionOnBridgeDisposal is DSH's `drains every
// live session on bridge disposal`.
func TestMultiSessionDrainsEveryLiveSessionOnBridgeDisposal(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(
		agentlooptestkit.HangEntry(), agentlooptestkit.HangEntry(),
	)})
	h.client.initialize()
	a := h.client.newSession(h.workspace)
	b := h.client.newSession(h.workspace)
	go func() { _, _ = h.client.prompt(context.Background(), a, "A") }()
	go func() { _, _ = h.client.prompt(context.Background(), b, "B") }()
	h.waitForStatus(a, coreagent.StatusRunning)
	h.waitForStatus(b, coreagent.StatusRunning)
	h.waitForRequests(2)

	if err := h.plugin.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	for _, id := range []string{a, b} {
		waitFor(t, 5*time.Second, func() bool { return !h.agentLive(id) },
			func() string { return "session " + id + " stayed live after disposal" })
	}
}
