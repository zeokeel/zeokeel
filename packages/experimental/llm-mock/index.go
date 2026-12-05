// Port of DSH packages/experimental/llm-mock/src/index.ts.
//
// Keyless mock model route: registers provider `mock` with one model `mock`,
// whose every call streams the configured reply as one text block and stops. It
// makes no network request and reads no credential.

package llmmock

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "llm-mock"

// Inject is DSH's `inject`.
var Inject = []string{llm.ServiceName}

// MockProvider is the single provider route the mock adapter owns.
const MockProvider = "mock"

// MockModel is the single model the mock provider advertises.
const MockModel = "mock"

// DefaultReply is the reply used when the configuration sets none.
const DefaultReply = "This is a mock model reply."

// Config is the mock route settings.
type Config struct {
	// Reply is the text every model call returns.
	Reply string `json:"reply"`
}

// ConfigSchema is the runtime configuration schema (DSH `export const Config`).
var ConfigSchema = schemastery.Object(
	schemastery.Field("reply", schemastery.String().Min(1).Default(DefaultReply).
		Description("Text every model call returns.")),
)

// mockAdapter answers every call on the mock route with one fixed text block.
type mockAdapter struct {
	reply string
}

// ProviderInfo describes the owned route (`{id: provider, name: 'Mock'}`).
func (a *mockAdapter) ProviderInfo(provider string) llm.LlmProviderInfo {
	return llm.LlmProviderInfo{ID: provider, Name: "Mock"}
}

// ListModels advertises the single mock model.
func (a *mockAdapter) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	return []llm.LlmModelInfo{{
		Provider:        provider,
		ID:              MockModel,
		Name:            "Mock model",
		InputModalities: []llm.ModelModality{llm.ModalityText},
	}}, nil
}

// Stream yields the fixed reply as one text block and stops.
func (a *mockAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		if signal := options.Signal; signal != nil && signal.Err() != nil {
			// DSH `options.signal?.throwIfAborted()`: a pre-aborted call fails.
			yield(llm.StreamChunk{}, context.Cause(signal))
			return
		}
		chunks := []llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.TextDeltaChunk(0, a.reply),
			llm.BlockEndChunk(0, llm.TextBlock(a.reply)),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		}
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// Plugin is the Loader row `@deepseek-ai/dsh-llm-mock`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the Cordis inject declaration.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the mock route for this plugin's lifetime.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	runtime, err := ctx.Require(llm.Key)
	if err != nil {
		return err
	}
	_, err = runtime.RegisterAdapter(ctx, []string{MockProvider}, &mockAdapter{reply: config.Reply})
	return err
}
