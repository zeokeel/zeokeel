// Port of DSH
// packages/experimental/computer-use-cua-driver-mcp/tests/composition.spec.ts:
// a real stdio driver child, a real Agent, and a scripted model. The driver
// child is this test binary's fixture (see index_test.go).

package computerusecuadrivermcp

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// scriptedVisualAdapter plays canned chunks and declares image input.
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

// TestKeepsUpstreamSchemasAndStoresScreenshotHistoryAsDurableImages is the DSH
// composition journey: the installed driver's schemas reach the model, the
// screenshot becomes a durable attachment, and the next request carries the
// reference instead of raw base64.
func TestKeepsUpstreamSchemasAndStoresScreenshotHistoryAsDurableImages(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_CUA_DRIVER_LOG", home+"/driver.ndjson")
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(attachmentlocal.Plugin{}, map[string]any{"dshHome": home}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(computeruse.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := ctx.Plugin(&Plugin{}, map[string]any{
		"command":   executable,
		"args":      []any{"cua-driver-fixture", "", home + "/driver.ndjson"},
		"reconnect": map[string]any{"initialDelayMs": float64(20), "maxDelayMs": float64(40), "maxAttempts": float64(2)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.AwaitSettled(); err != nil {
		t.Fatalf("provider activation: %v", err)
	}
	registry, _ := cordis.Get(ctx, computeruse.Key)
	if name, ok := registry.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name = %q, %v", name, ok)
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(ctx, llm.Key)
	adapter := &scriptedVisualAdapter{script: [][]llm.StreamChunk{
		{
			llm.BlockStartChunk(0, llm.BlockToolCall),
			llm.BlockEndChunk(0, llm.ToolCallBlock("screenshot-call", "mcp__cua-driver-mcp__screenshot", `{"display":0}`)),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
		},
		{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.BlockEndChunk(0, llm.TextBlock("The display is visible.")),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		},
	}}
	if _, err := runtime.RegisterAdapter(ctx, []string{"visual"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("computer-use-composition", &coreagent.AgentOptions{Provider: "visual", Model: "vision"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Inspect display zero.")},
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
	// The driver's own schema reached the model unchanged.
	var screenshot *llm.ToolSchema
	for index, schema := range requests[0].Tools {
		if schema.Name == "mcp__cua-driver-mcp__screenshot" {
			screenshot = &requests[0].Tools[index]
		}
	}
	if screenshot == nil {
		t.Fatalf("tools = %v", requests[0].Tools)
	}
	if screenshot.Description != "Capture the selected display." {
		t.Fatalf("description = %q", screenshot.Description)
	}
	var parameters, want map[string]any
	if err := json.Unmarshal(screenshot.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(`{"type":"object","properties":{"display":{"type":"integer","minimum":0}},"required":["display"],"additionalProperties":false}`), &want)
	if !reflect.DeepEqual(parameters, want) {
		t.Fatalf("parameters = %s", screenshot.Parameters)
	}

	// The tool result carries the durable image reference.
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
	store, _ := cordis.Get(ctx, attachment.Key)
	stored, err := store.ReadImage(context.Background(), *image)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Data) == 0 || image.MediaType != "image/png" || image.Width != 1 || image.Height != 1 {
		t.Fatalf("image ref = %+v", image)
	}
	second := string(mustJSON(t, requests[1].Messages))
	if !strings.Contains(second, string(mustJSON(t, image))) {
		t.Fatal("the second request does not carry the durable image reference")
	}
	if strings.Contains(second, fixturePNG) {
		t.Fatal("raw base64 leaked into the next model request")
	}
	for _, event := range agent.Session().Events() {
		if event.Type != session.EventToolResult {
			continue
		}
		if strings.Contains(string(mustJSON(t, event.Data)), fixturePNG) {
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
