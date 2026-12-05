// Port of DSH packages/experimental/llm-mock/tests/llm-mock.spec.ts.

package llmmock_test

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/llm-mock"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// boot activates the real LLM runtime on a fresh root context.
func boot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatalf("activate llm: %v", err)
	}
	return root
}

// collect drains one chunk stream.
func collect(t *testing.T, stream llm.ChunkStream) []llm.StreamChunk {
	t.Helper()
	chunks := []llm.StreamChunk{}
	for chunk, err := range stream {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

func TestRegistersOneMockModelThatStreamsTheConfiguredReplyUntilDisposed(t *testing.T) {
	root := boot(t)
	fiber, err := root.Plugin(&llmmock.Plugin{}, map[string]any{"reply": "Configured reply."})
	if err != nil {
		t.Fatalf("activate llm-mock: %v", err)
	}
	runtime, err := root.Require(llm.Key)
	if err != nil {
		t.Fatalf("llm service: %v", err)
	}

	found := false
	for _, provider := range runtime.ListProviders() {
		if provider == (llm.LlmProviderInfo{ID: "mock", Name: "Mock"}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("providers = %v", runtime.ListProviders())
	}

	models, err := runtime.ListModels("mock")
	if err != nil {
		t.Fatalf("list models: %v", err)
	}
	wantModels := []llm.LlmModelInfo{{
		Provider: "mock", ID: "mock", Name: "Mock model",
		InputModalities: []llm.ModelModality{llm.ModalityText},
	}}
	if !reflect.DeepEqual(models, wantModels) {
		t.Fatalf("models = %+v", models)
	}

	chunks := collect(t, runtime.Stream(&llm.GenerateOptions{Provider: "mock", Model: "mock", Messages: []llm.Message{}}))
	wantChunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, "Configured reply."),
		llm.BlockEndChunk(0, llm.TextBlock("Configured reply.")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}
	if len(chunks) != len(wantChunks) {
		t.Fatalf("chunks = %+v", chunks)
	}
	for index, want := range wantChunks {
		if !reflect.DeepEqual(chunks[index], want) {
			t.Fatalf("chunk %d = %+v, want %+v", index, chunks[index], want)
		}
	}

	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	for _, provider := range runtime.ListProviders() {
		if provider.ID == "mock" {
			t.Fatalf("provider still registered after disposal: %v", provider)
		}
	}
}

func TestStreamsTheDefaultReplyWithoutConfiguration(t *testing.T) {
	root := boot(t)
	if _, err := root.Plugin(&llmmock.Plugin{}, nil); err != nil {
		t.Fatalf("activate llm-mock: %v", err)
	}
	runtime, err := root.Require(llm.Key)
	if err != nil {
		t.Fatalf("llm service: %v", err)
	}
	texts := []string{}
	for _, chunk := range collect(t, runtime.Stream(&llm.GenerateOptions{Provider: "mock", Model: "mock", Messages: []llm.Message{}})) {
		if chunk.Type == llm.ChunkTextDelta {
			texts = append(texts, chunk.Text)
		}
	}
	if !reflect.DeepEqual(texts, []string{"This is a mock model reply."}) {
		t.Fatalf("texts = %v", texts)
	}
}
