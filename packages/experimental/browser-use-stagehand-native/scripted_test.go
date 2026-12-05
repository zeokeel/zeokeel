// Test-only: a scripted llm adapter and shared fixtures.

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// scriptedAdapter plays canned chunk scripts in order and records requests.
type scriptedAdapter struct {
	mu       sync.Mutex
	requests []*llm.GenerateOptions
	script   [][]llm.StreamChunk
}

// Stream implements llm.LlmAdapter.
func (a *scriptedAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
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
func (*scriptedAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{
		Provider: provider, ID: model, Name: model,
		InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage},
	}}, nil
}

// Requests lists the model calls, oldest first.
func (a *scriptedAdapter) Requests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.requests...)
}

// toolTurn builds one model reply that calls one tool.
func toolTurn(id, name, arguments string) []llm.StreamChunk {
	return []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock(llm.ToolCallID(id), name, arguments)),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
}

// textTurn builds one model reply that answers with text.
func textTurn(text string) []llm.StreamChunk {
	return []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}
}

// mountLLM mounts the llm service on a fresh root and registers one adapter
// under provider.
func mountLLM(t *testing.T, provider string, adapter llm.LlmAdapter) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok {
		t.Fatal("the llm service is unavailable")
	}
	if _, err := runtime.RegisterAdapter(ctx, []string{provider}, adapter); err != nil {
		t.Fatal(err)
	}
	return ctx
}

// fixtureNativeConfig is one attach configuration against the fake browser.
func fixtureNativeConfig(endpoint string) NativeBrowserConfig {
	return NativeBrowserConfig{
		Model:              StagehandModelConfig{ModelName: "stagehand/fixture", APIKey: "fixture-model-key"},
		Mode:               ModeAttach,
		CDPEndpoint:        endpoint,
		Headless:           true,
		OperationTimeoutMs: 5000,
		ShutdownGraceMs:    1000,
	}
}

// resultText reads one MCP text result's text.
func resultText(t *testing.T, value any) string {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("result = %T", value)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("content = %v", result["content"])
	}
	block, ok := content[0].(map[string]any)
	if !ok || block["type"] != "text" {
		t.Fatalf("block = %v", content[0])
	}
	text, _ := block["text"].(string)
	return text
}

// decodeTextResult decodes one MCP text result's JSON payload.
func decodeTextResult(t *testing.T, value any) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(resultText(t, value)), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// mustArguments encodes tool arguments.
func mustArguments(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
