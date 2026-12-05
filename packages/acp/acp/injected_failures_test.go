// Port of the injected-failure cases of DSH
// packages/acp/acp/tests/turns.spec.ts that patch live internals: DSH spies on
// `session.append` to fail one event type; the Go peer is the Session's append
// veto (`Session.AddAppendVeto`), which refuses exactly one publication before
// it commits. The `edges.spec.ts` warning assertion also lives here: DSH spies
// on `ctx.logger.warn`, the Go peer is the kernel logger's exporter.

package acp

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// warnLog records warning messages from the kernel logger.
type warnLog struct {
	mu       sync.Mutex
	messages []string
}

// Export implements cordis.LogExporter.
func (w *warnLog) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.messages = append(w.messages, record.Message)
}

// contains reports whether one warning carries text.
func (w *warnLog) contains(text string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, message := range w.messages {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// TestEdgesWarnsWhenAnOutputConversionFailsOutsideAPrompt is the
// `vi.spyOn(harness.ctx.logger, 'warn')` half of DSH's `contains output
// conversion failure outside an ACP prompt`: the bridge reports the contained
// failure through the logger.
func TestEdgesWarnsWhenAnOutputConversionFailsOutsideAPrompt(t *testing.T) {
	missing := llm.ImageBlock(llm.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
		MediaType:    "image/png",
		Bytes:        1, Width: 1, Height: 1,
	})
	h := newACPHarness(t, harnessOptions{script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry([]llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockImage),
			llm.BlockEndChunk(0, missing),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		})}
	}})
	logs := &warnLog{}
	h.root.LoggerService().Exporter(logs)
	h.client.initialize()
	sessionID := h.client.newSession(h.workspace)
	agent := h.agent(sessionID)
	if err := agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: "test"})); err != nil {
		t.Fatalf("followup: %v", err)
	}
	if err := agent.WhenIdle(context.Background()); err != nil {
		t.Fatalf("when idle: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool { return logs.contains("output conversion failed") },
		func() string { return "the conversion-failure warning never arrived" })
	if updates := h.client.snapshot(); len(updates) != 0 {
		t.Fatalf("contained conversion failure still delivered %v", updateKinds(updates))
	}
}

// TestRejectsATurnStartFailureBeforeThePromptIsClaimed is DSH's `rejects a
// turn-start failure before the prompt is claimed`: the Session refuses the
// `turn/start` publication, and the prompt fails with the wrapped message
// instead of settling silently.
func TestRejectsATurnStartFailureBeforeThePromptIsClaimed(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run"))}
	}})
	sessionID := h.client.newSession(h.workspace)
	agent := h.agent(sessionID)
	remove := agent.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == "turn/start" {
			return &turnStartRefusal{}
		}
		return nil
	})
	defer remove()

	_, err := h.client.prompt(context.Background(), sessionID, "go")
	if err == nil {
		t.Fatal("a refused turn/start must fail the prompt")
	}
	responseError, ok := errRequestError(err)
	if !ok || !strings.Contains(responseError.Message, "turn failed: turn start unavailable") {
		t.Fatalf("unexpected failure: %v", err)
	}
	if requests := len(h.adapter.Requests()); requests != 0 {
		t.Fatalf("the model ran %d times for a refused turn", requests)
	}
}

// turnStartRefusal is DSH's `turn start unavailable` failure.
type turnStartRefusal struct{}

// Error implements error.
func (*turnStartRefusal) Error() string { return "turn start unavailable" }

// TestReportsDurableImageWriteFailuresAsInternalPromptFailures is DSH's
// `reports durable image write failures as internal prompt failures`: a
// refused durable write fails the prompt as an internal error instead of
// answering with a turn that lost the image.
func TestReportsDurableImageWriteFailuresAsInternalPromptFailures(t *testing.T) {
	h := newACPHarness(t, harnessOptions{imageCapable: true,
		script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
			return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run"))}
		}})
	h.client.initialize()
	sessionID := h.client.newSession(h.workspace)
	h.store.mu.Lock()
	h.store.failNextSave = attachment.NewAttachmentError("disk failed", "ATTACHMENT_WRITE_FAILED", nil)
	h.store.mu.Unlock()
	_, err := h.client.promptBlocks(context.Background(), sessionID, []any{
		map[string]any{"type": "image", "data": "AQ==", "mimeType": "image/png"},
	})
	responseError, ok := errRequestError(err)
	if !ok || !strings.Contains(responseError.Message, "unable to persist the prompt image batch") {
		t.Fatalf("unexpected failure: %v", err)
	}
	if h.store.savedCount() != 0 {
		t.Fatalf("a refused batch was recorded as saved")
	}
	// The session stays usable for the next prompt.
	if _, err := h.client.prompt(context.Background(), sessionID, "retry"); err != nil {
		t.Fatalf("the session did not recover: %v", err)
	}
}
