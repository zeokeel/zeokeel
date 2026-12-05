// Port of DSH packages/llm/llm-deepseek/src/models.ts.
//
// Default DeepSeek model catalog.

package llmdeepseek

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// officialContextWindow is the context window of both official models, as
// the official `/models` listing declares it.
const officialContextWindow = 1_048_576

// DefaultModels returns the advisory official model entries; deployments may
// replace the catalog.
func DefaultModels() []DeepSeekCatalogModel {
	return []DeepSeekCatalogModel{
		{
			ID:                 "deepseek-flash",
			Name:               ptr("DeepSeek-V4.1-Flash"),
			ContextWindow:      ptr(float64(officialContextWindow)),
			InputModalities:    []llm.ModelModality{llm.ModalityText, llm.ModalityImage},
			SystemPromptUpdate: llm.SystemPromptUpdateInHistory,
			ToolUpdate:         llm.ToolUpdateAdditionOnly,
		},
		{
			ID:            "deepseek-v4-pro",
			Name:          ptr("DeepSeek-V4-Pro"),
			Description:   ptr("Stronger agentic coding, knowledge, and difficult reasoning; suited to complex or quality-critical tasks at higher cost."),
			ContextWindow: ptr(float64(officialContextWindow)),
		},
	}
}

// defaultModelsValue is DEFAULT_MODELS as the JSON-shaped schema default (key
// order of the DSH literal).
func defaultModelsValue() []any {
	// Ordered objects: the schema's `meta.default` is what the browser renders,
	// and DSH's literal keeps its own member order (D12).
	return []any{
		sf.NewObject(
			"id", "deepseek-flash", "name", "DeepSeek-V4.1-Flash", "contextWindow", float64(officialContextWindow),
			"inputModalities", []any{"text", "image"}, "systemPromptUpdate", "in-history", "toolUpdate", "addition-only",
		),
		sf.NewObject(
			"id", "deepseek-v4-pro", "name", "DeepSeek-V4-Pro",
			"description", "Stronger agentic coding, knowledge, and difficult reasoning; suited to complex or quality-critical tasks at higher cost.",
			"contextWindow", float64(officialContextWindow),
		),
	}
}
