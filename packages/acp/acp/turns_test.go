// Port of DSH packages/acp/acp/tests/turns.spec.ts.
//
// One prompt's lifecycle: settlement, committed output ordering, failure
// mapping, single-flight admission, and cancellation.

package acp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	corepkg "github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// imageResponse is one committed image block followed by a clean stop.
func imageResponse(ref attachment.ImageAttachmentRef) []llm.StreamChunk {
	return []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockImage),
		llm.BlockEndChunk(0, llm.ImageBlock(ref)),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}
}

// TestPromptReportsMaxTokensWithoutLosingItsCommittedText is DSH's `reports a
// max-token turn without losing its committed text`.
func TestPromptReportsMaxTokensWithoutLosingItsCommittedText(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.MaxTokensResponse("cut off"))),
	})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	response, err := h.client.prompt(context.Background(), id, "go")
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if response["stopReason"] != StopMaxTokens {
		t.Fatalf("stopReason = %v", response["stopReason"])
	}
	waitFor(t, 5*time.Second, func() bool { return h.client.messageText() == "cut off" },
		func() string { return "assistant chunks = " + h.client.messageText() })
}

// TestPromptDeliversACommittedAssistantImage is DSH's `delivers a committed
// assistant image as verified ACP base64`.
func TestPromptDeliversACommittedAssistantImage(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(h *acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry(imageResponse(h.store.commit([]byte{1}, "image/png")))}
	}})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	if _, err := h.client.prompt(context.Background(), id, "show it"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	updates := h.client.snapshot()
	if len(updates) != 1 {
		t.Fatalf("updates = %+v", updates)
	}
	update := updates[0].Update
	if update["sessionUpdate"] != UpdateAgentMessageChunk {
		t.Fatalf("variant = %v", update["sessionUpdate"])
	}
	content := updateContent(update)
	if content["type"] != "image" || content["data"] != "AQ==" || content["mimeType"] != "image/png" {
		t.Fatalf("content = %v", content)
	}
	if messageID, _ := update["messageId"].(string); messageID == "" {
		t.Fatal("image update has no messageId")
	}
}

// TestPromptPreservesCommittedTextImageTextOrder is DSH's `preserves committed
// text/image/text order on the ACP wire`.
func TestPromptPreservesCommittedTextImageTextOrder(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(h *acpHarness) []agentlooptestkit.ScriptEntry {
		ref := h.store.commit([]byte{2}, "image/jpeg")
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry([]llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.BlockEndChunk(0, llm.TextBlock("before")),
			llm.BlockStartChunk(1, llm.BlockImage),
			llm.BlockEndChunk(1, llm.ImageBlock(ref)),
			llm.BlockStartChunk(2, llm.BlockText),
			llm.BlockEndChunk(2, llm.TextBlock("after")),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		})}
	}})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	if _, err := h.client.prompt(context.Background(), id, "show it"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	updates := h.client.snapshot()
	if len(updates) != 3 {
		t.Fatalf("updates = %+v", updates)
	}
	for _, update := range updates {
		if update.Update["sessionUpdate"] != UpdateAgentMessageChunk {
			t.Fatalf("variant = %v", update.Update["sessionUpdate"])
		}
	}
	first := updateContent(updates[0].Update)
	second := updateContent(updates[1].Update)
	third := updateContent(updates[2].Update)
	if first["text"] != "before" || second["data"] != "Ag==" || second["mimeType"] != "image/jpeg" || third["text"] != "after" {
		t.Fatalf("contents = %v / %v / %v", first, second, third)
	}
	messageIDs := map[string]bool{}
	for _, update := range updates {
		messageID, _ := update.Update["messageId"].(string)
		messageIDs[messageID] = true
	}
	if len(messageIDs) != 1 {
		t.Fatalf("messageIds = %v", messageIDs)
	}
}

// TestPromptWaitsForOrderedOutputDelivery is DSH's `does not settle a prompt
// before ordered output delivery drains`.
func TestPromptWaitsForOrderedOutputDelivery(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(h *acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry(imageResponse(h.store.commit([]byte{3}, "image/png")))}
	}})
	readStarted := make(chan struct{})
	release := make(chan struct{})
	h.store.beforeRead = func() error {
		select {
		case <-readStarted:
		default:
			close(readStarted)
		}
		<-release
		return nil
	}
	h.client.initialize()
	id := h.client.newSession(h.workspace)

	settled := make(chan struct{})
	result := make(chan map[string]any, 1)
	go func() {
		response, err := h.client.prompt(context.Background(), id, "go")
		if err == nil {
			result <- response
		}
		close(settled)
	}()
	select {
	case <-readStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the assistant image read never started")
	}
	select {
	case <-settled:
		t.Fatal("the prompt settled before its output drained")
	default:
	}
	close(release)
	select {
	case <-settled:
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt never settled after delivery drained")
	}
	select {
	case response := <-result:
		if response["stopReason"] != StopEndTurn {
			t.Fatalf("stopReason = %v", response["stopReason"])
		}
	default:
		t.Fatal("the prompt failed")
	}
}

// TestPromptFailsWhenACommittedImageIsMissing is DSH's `fails prompt delivery
// when a committed image attachment is missing`.
func TestPromptFailsWhenACommittedImageIsMissing(t *testing.T) {
	missing := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + repeatString("a", 64)),
		MediaType:    "image/png", Bytes: 1, Width: 1, Height: 1,
	}
	h := newACPHarness(t, harnessOptions{script: fixedScript(agentlooptestkit.ChunksEntry(imageResponse(missing)))})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	_, err := h.client.prompt(context.Background(), id, "show it")
	requireRequestError(t, err, "assistant output delivery failed")
	if updates := h.client.snapshot(); len(updates) != 0 {
		t.Fatalf("updates = %+v", updates)
	}
}

// TestPromptRejectsAFailedTurnWithoutPartialChunks is DSH's `rejects a failed
// turn and never publishes its partial chunks`.
func TestPromptRejectsAFailedTurnWithoutPartialChunks(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.ErrorResponse("PROVIDER_ERROR", "provider boom"))),
	})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	_, err := h.client.prompt(context.Background(), id, "go")
	requireRequestError(t, err, "turn failed: provider boom")
	if text := h.client.messageText(); text != "" {
		t.Fatalf("assistant chunks = %q", text)
	}
}

// TestPromptRejectsAPreStepFailure is DSH's `rejects a prompt when pre-step
// fails inside its open turn`.
func TestPromptRejectsAPreStepFailure(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run"))),
	})
	disposer, err := coreagent.OnWaterfall(h.root, coreagent.EventPreStep,
		func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{}, errors.New("pre-step exploded")
		})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	_, promptErr := h.client.prompt(context.Background(), id, "go")
	requireRequestError(t, promptErr, "turn failed: pre-step exploded")
}

// TestPromptSettlesWhenPreStepRejects is DSH's `a pre-step-rejected prompt
// settles instead of hanging`.
func TestPromptSettlesWhenPreStepRejects(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	disposer, err := coreagent.OnWaterfall(h.root, coreagent.EventPreStep,
		func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	response, promptErr := h.client.prompt(context.Background(), id, "go")
	if promptErr != nil {
		t.Fatalf("prompt: %v", promptErr)
	}
	if response["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v", response["stopReason"])
	}
	if text := h.client.messageText(); text != "" {
		t.Fatalf("assistant chunks = %q", text)
	}
}

// TestPermitsOnlyOneInFlightPromptPerSession is DSH's `permits only one
// in-flight prompt per session`.
func TestPermitsOnlyOneInFlightPromptPerSession(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(agentlooptestkit.HangEntry())})
	h.client.initialize()
	id := h.client.newSession(h.workspace)

	first := make(chan map[string]any, 1)
	go func() {
		response, err := h.client.prompt(context.Background(), id, "one")
		if err == nil {
			first <- response
		}
	}()
	h.waitForStatus(id, coreagent.StatusRunning)
	h.waitForRequests(1)

	_, err := h.client.prompt(context.Background(), id, "two")
	requireRequestError(t, err, "already in flight")

	h.client.cancel(id)
	select {
	case response := <-first:
		if response["stopReason"] != StopCancelled {
			t.Fatalf("stopReason = %v", response["stopReason"])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled prompt never settled")
	}
}

// TestRequestSignalCancelsTheRunningTurn is DSH's `routes JSON-RPC request
// cancellation through the prompt cancellation path`. DSH reaches the request
// lifetime through the ACP SDK's in-process cancellation signal; Go's wire
// transport does not implement `$/cancelRequest`, so the same path is exercised
// through the exported AcpSession.Prompt signal (the `session/cancel`
// notification covers the wire; see PARITY).
func TestRequestSignalCancelsTheRunningTurn(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(agentlooptestkit.HangEntry())})
	session, _ := newInProcessSession(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	settled := make(chan promptOutcome, 1)
	go func() {
		_, err := session.Prompt(PromptRequest{
			SessionID: string(session.Agent().Session().ID()),
			Prompt:    []ACPContentBlock{{Type: "text", Text: "one"}},
		}, false, ctx)
		settled <- promptOutcome{err: err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for session.Agent().Status() != coreagent.StatusRunning && time.Now().Before(deadline) {
		select {
		case outcome := <-settled:
			t.Fatalf("the prompt settled before it ran: %v", outcome.err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if session.Agent().Status() != coreagent.StatusRunning {
		t.Fatal("the agent never started running")
	}
	// The request stream really started, so cancelling aborts a live request.
	waitFor(t, 5*time.Second, func() bool { return len(h.adapter.Requests()) == 1 },
		func() string { return "the model request never started" })
	cancel()

	select {
	case outcome := <-settled:
		if outcome.err != nil {
			t.Fatalf("prompt: %v", outcome.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled prompt never settled")
	}
	waitFor(t, 5*time.Second, func() bool { return session.Agent().Status() == coreagent.StatusIdle },
		func() string { return "the agent never returned to idle" })
	requests := h.adapter.Requests()
	if len(requests) != 1 || requests[0].Signal == nil || requests[0].Signal.Err() == nil {
		t.Fatalf("the model request was not aborted: %d requests", len(requests))
	}
	// The prompt slot was released, so a later prompt is admitted.
	h.adapter.AppendScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("later")))
	response, err := session.Prompt(PromptRequest{
		SessionID: string(session.Agent().Session().ID()),
		Prompt:    []ACPContentBlock{{Type: "text", Text: "second"}},
	}, false, nil)
	if err != nil {
		t.Fatalf("second prompt: %v", err)
	}
	if response.StopReason != StopEndTurn {
		t.Fatalf("stopReason = %v", response.StopReason)
	}
}

// TestAnAlreadyAbortedRequestSettlesWithoutAModelCall is DSH's `cancels a
// prompt request whose JSON-RPC signal is already aborted`.
func TestAnAlreadyAbortedRequestSettlesWithoutAModelCall(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("later"))),
	})
	session, _ := newInProcessSession(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response, err := session.Prompt(PromptRequest{
		SessionID: string(session.Agent().Session().ID()),
		Prompt:    []ACPContentBlock{{Type: "text", Text: "never admitted"}},
	}, false, ctx)
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if response.StopReason != StopCancelled {
		t.Fatalf("stopReason = %v", response.StopReason)
	}
	if requests := h.adapter.Requests(); len(requests) != 0 {
		t.Fatalf("model requests = %d", len(requests))
	}
	for _, event := range session.Agent().Session().Events() {
		if event.Type == "user/message" || event.Type == "turn/start" {
			t.Fatalf("the cancelled prompt admitted content: %s", event.Type)
		}
	}
	h.waitForStatus(string(session.Agent().Session().ID()), coreagent.StatusIdle)
	// The prompt slot was freed, so the next prompt runs on the scripted entry.
	response, err = session.Prompt(PromptRequest{
		SessionID: string(session.Agent().Session().ID()),
		Prompt:    []ACPContentBlock{{Type: "text", Text: "second"}},
	}, false, nil)
	if err != nil {
		t.Fatalf("second prompt: %v", err)
	}
	if response.StopReason != StopEndTurn {
		t.Fatalf("stopReason = %v", response.StopReason)
	}
}

// TestCancelRunningTurnRecordsTheAbortedOutcome is DSH's `cancels a running
// turn and records the aborted outcome`.
func TestCancelRunningTurnRecordsTheAbortedOutcome(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(agentlooptestkit.HangEntry())})
	h.client.initialize()
	id := h.client.newSession(h.workspace)

	result := make(chan map[string]any, 1)
	go func() {
		response, err := h.client.prompt(context.Background(), id, "go")
		if err == nil {
			result <- response
		}
	}()
	h.waitForStatus(id, coreagent.StatusRunning)
	h.waitForRequests(1)
	h.client.cancel(id)
	select {
	case response := <-result:
		if response["stopReason"] != StopCancelled {
			t.Fatalf("stopReason = %v", response["stopReason"])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled prompt never settled")
	}
	ended := false
	for _, event := range h.agent(id).Session().Events() {
		if event.Type == "turn/end" {
			ended = true
		}
	}
	if !ended {
		t.Fatal("the aborted turn was not recorded")
	}
}

// TestAnIdleCancelDoesNotAffectTheFollowingPrompt is DSH's `an idle cancel does
// not affect the following prompt`.
func TestAnIdleCancelDoesNotAffectTheFollowingPrompt(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer"))),
	})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	h.client.cancel(id)
	response, err := h.client.prompt(context.Background(), id, "go")
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if response["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v", response["stopReason"])
	}
	waitFor(t, 5*time.Second, func() bool { return h.client.messageText() == "answer" },
		func() string { return "assistant chunks = " + h.client.messageText() })
}

// TestPromptForAnUnknownSessionIsRejected is DSH's `rejects prompts for unknown
// sessions and ignores unknown cancellation`.
func TestPromptForAnUnknownSessionIsRejected(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	_, err := h.client.prompt(context.Background(), "missing", "go")
	requireRequestError(t, err, "unknown session: missing")
	// Unknown cancellation is a notification and is silently ignored.
	h.client.cancel("missing")
}

// newInProcessSession composes one ACP session module without the JSON-RPC
// bridge, so specs can address the exported session API directly (DSH's
// session.spec.ts does the same through the plugin's session module).
func newInProcessSession(t *testing.T, h *acpHarness) (*AcpSession, *[]SessionNotification) {
	t.Helper()
	notifications := &[]SessionNotification{}
	var mu sync.Mutex
	session, err := CreateAcpSession(h.root, CreateAcpSessionOptions{
		AcpSessionBuildOptions: AcpSessionBuildOptions{
			Cwd:          h.workspace,
			AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
			Signal:       context.Background(),
			Notify: func(update SessionNotification) error {
				mu.Lock()
				*notifications = append(*notifications, update)
				mu.Unlock()
				return nil
			},
		},
		SessionID: "in-process-session",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	// The bridge installs the correlation listeners; an in-process session needs
	// them too (see index.go subscribe).
	disposer, err := corepkg.OnEvent(h.root, func(current *corepkg.Session, event corepkg.SessionEvent) {
		if session.OwnsSession(current) {
			session.OnSessionEvent(current, event)
		}
	})
	if err != nil {
		t.Fatalf("session listener: %v", err)
	}
	t.Cleanup(disposer.Dispose)
	claimed, err := coreagent.OnInboxClaimed(h.root, func(payload coreagent.InboxClaimedPayload) error {
		if session.Owns(payload.Agent) {
			session.OnInboxClaimed(payload.Message, payload.Turn)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("inbox listener: %v", err)
	}
	t.Cleanup(claimed.Dispose)
	failed, err := coreagent.OnError(h.root, func(payload coreagent.ErrorPayload) error {
		if session.Owns(payload.Agent) {
			session.OnAgentError(payload.Error)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("error listener: %v", err)
	}
	t.Cleanup(failed.Dispose)
	status, err := coreagent.OnStatus(h.root, func(payload coreagent.StatusPayload) error {
		if session.Owns(payload.Agent) {
			session.OnAgentStatus(payload.Status)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("status listener: %v", err)
	}
	t.Cleanup(status.Dispose)
	return session, notifications
}

// fixedScript returns a script builder that ignores the harness.
func fixedScript(entries ...agentlooptestkit.ScriptEntry) func(*acpHarness) []agentlooptestkit.ScriptEntry {
	return func(*acpHarness) []agentlooptestkit.ScriptEntry { return entries }
}

// repeatString repeats a single character.
func repeatString(value string, count int) string {
	out := ""
	for range count {
		out += value
	}
	return out
}
