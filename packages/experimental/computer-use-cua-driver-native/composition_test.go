// Port of DSH
// packages/experimental/computer-use-cua-driver-native/tests/loader-composition.spec.ts:
// the native provider through a real AgentLoop and a scripted model. The native
// SDK is the only external implementation; the desktop is the scripted
// backend.

package computerusecuadrivernative

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// scriptedVisualAdapter plays canned chunks and declares image input, so the
// screenshot goes through the real durable-attachment path.
type scriptedVisualAdapter struct {
	mu       sync.Mutex
	requests []*llm.GenerateOptions
	script   [][]llm.StreamChunk
}

// Stream implements llm.LlmAdapter.
func (a *scriptedVisualAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	var chunks []llm.StreamChunk
	if len(a.script) > 0 {
		chunks = a.script[0]
		a.script = a.script[1:]
	}
	a.mu.Unlock()
	return llm.ChunksOf(chunks...)
}

// ResolveModel implements llm.ModelResolverAdapter.
func (*scriptedVisualAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{
		Provider: provider, ID: model, Name: model,
		InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage},
	}}, nil
}

// Requests returns the recorded model calls, oldest first.
func (a *scriptedVisualAdapter) Requests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.requests...)
}

// TestTheAgentSeesTheToolCatalogAndLogsTheScreenshotBeforeTheNextRequest is the
// DSH composition journey: the first request carries the provider guidance and
// the tool schemas, the tool call produces a durable screenshot, and the second
// request carries the image reference instead of raw base64.
func TestTheAgentSeesTheToolCatalogAndLogsTheScreenshotBeforeTheNextRequest(t *testing.T) {
	fake := installFakeBackend(t, newFakeBackend())
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(attachmentlocal.Plugin{}, map[string]any{"dshHome": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(computeruse.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(&Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(ctx, llm.Key)
	adapter := &scriptedVisualAdapter{script: [][]llm.StreamChunk{
		{
			llm.BlockStartChunk(0, llm.BlockToolCall),
			llm.BlockEndChunk(0, llm.ToolCallBlock("native-window", "cua_driver_native__get_window_state", `{"pid":9,"window_id":7}`)),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
		},
		{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.BlockEndChunk(0, llm.TextBlock("Observed the fixture window.")),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		},
	}}
	if _, err := runtime.RegisterAdapter(ctx, []string{"visual"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("native-composition", &coreagent.AgentOptions{Provider: "visual", Model: "vision"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Observe the fixture window.")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(idle); err != nil {
		t.Fatalf("agent did not settle: %v", err)
	}

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d", len(requests))
	}
	first := requests[0]
	offered := make(map[string]bool, len(first.Tools))
	for _, schema := range first.Tools {
		offered[schema.Name] = true
	}
	if !offered["cua_driver_native__get_window_state"] {
		t.Fatalf("first request tools = %v", first.Tools)
	}
	guidance := false
	if first.System != nil && strings.Contains(*first.System, "Cua Driver native computer-use tools operate the host desktop.") {
		guidance = true
	}
	for _, message := range first.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && strings.Contains(block.Text, "Cua Driver native computer-use tools operate the host desktop.") {
				guidance = true
			}
		}
	}
	if !guidance {
		t.Fatal("the provider guidance did not reach the first request")
	}
	// The tool call reached the scripted desktop with the model's arguments.
	record, ok := fake.lastCall()
	if !ok || record.Name != "capture" {
		t.Fatalf("backend calls = %+v", fake.calls)
	}

	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	var image *llm.ImageAttachmentRef
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage {
				image = block.Image
			}
		}
	}
	if image == nil {
		t.Fatal("the screenshot did not reach the model-facing messages")
	}
	if image.MediaType != "image/png" || image.Width != 1 || image.Height != 1 {
		t.Fatalf("image ref = %+v", image)
	}
	second := requests[1]
	encoded := string(mustJSON(t, second.Messages))
	if !strings.Contains(encoded, string(mustJSON(t, image))) {
		t.Fatal("the second request does not carry the durable image reference")
	}
	if strings.Contains(encoded, fixturePNG) {
		t.Fatal("raw base64 leaked into the next model request")
	}
	// The tool result event carries the admitted content, not the raw bytes.
	for _, event := range agent.Session().Events() {
		if event.Type != session.EventToolResult {
			continue
		}
		payload := string(mustJSON(t, event.Data))
		if strings.Contains(payload, fixturePNG) {
			t.Fatal("raw base64 leaked into the durable tool result")
		}
	}
}

// mustJSON encodes one value for substring assertions.
func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
