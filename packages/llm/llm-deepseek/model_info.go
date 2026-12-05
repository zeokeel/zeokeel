// Port of DSH packages/llm/llm-deepseek/src/model-info.ts.
//
// Protocol-independent model capabilities and reasoning choices.

package llmdeepseek

import "github.com/zeokeel/zeokeel/packages/llm/llm"

const (
	offReasoningEffort  llm.ReasoningEffortID = "off"
	lowReasoningEffort  llm.ReasoningEffortID = "low"
	highReasoningEffort llm.ReasoningEffortID = "high"
	maxReasoningEffort  llm.ReasoningEffortID = "max"
)

func reasoningEfforts() []llm.LlmReasoningEffortInfo {
	return []llm.LlmReasoningEffortInfo{
		{ID: offReasoningEffort, Name: "Off", Description: "Use for simple tasks that do not need reasoning."},
		{ID: lowReasoningEffort, Name: "Low", Description: "Prefer for routine or latency-sensitive tasks."},
		{ID: highReasoningEffort, Name: "High", Description: "The default balance for most tasks."},
		{ID: maxReasoningEffort, Name: "Max", Description: "Reserve for the hardest quality-first tasks."},
	}
}

func offOnlyReasoningEfforts() []llm.LlmReasoningEffortInfo {
	return []llm.LlmReasoningEffortInfo{
		{ID: offReasoningEffort, Name: "Off", Description: "Use for simple tasks that do not need reasoning."},
	}
}

// CatalogModelInfo advertises one catalog entry; badge may be nil.
func CatalogModelInfo(provider string, model DeepSeekCatalogModel, badge *llm.LlmModelBadge) llm.LlmModelInfo {
	info := llm.LlmModelInfo{Provider: provider, ID: model.ID, Name: model.ID}
	if model.Name != nil {
		info.Name = *model.Name
	}
	if model.Description != nil {
		info.Description = *model.Description
	}
	if model.InputModalities != nil {
		info.InputModalities = append([]llm.ModelModality{}, model.InputModalities...)
	} else {
		info.InputModalities = []llm.ModelModality{llm.ModalityText}
	}
	if badge != nil {
		copied := *badge
		info.Badge = &copied
	}
	return info
}

// ModelInfo resolves model capabilities against one configuration generation.
func ModelInfo(connection *DeepSeekConnectionOptions, provider, model string) llm.LlmResolvedModelInfo {
	configured := connection.model(model)
	contextWindow := connection.DefaultContextWindow
	if configured != nil && configured.ContextWindow != nil {
		contextWindow = *configured.ContextWindow
	}
	var resolved llm.LlmResolvedModelInfo
	if configured == nil {
		// An uncatalogued endpoint is safely treated as text-only. Declaring an
		// unverified image capability would let the host persist input that the
		// endpoint may reject on every later turn.
		resolved.LlmModelInfo = llm.LlmModelInfo{Provider: provider, ID: model, Name: model, InputModalities: []llm.ModelModality{llm.ModalityText}}
	} else {
		resolved.LlmModelInfo = CatalogModelInfo(provider, *configured, nil)
	}
	resolved.Context = &llm.LlmModelContext{ContextWindow: int(contextWindow)}
	maxTokens := connection.MaxTokens
	if configured != nil && configured.MaxTokens != nil {
		maxTokens = *configured.MaxTokens
	}
	resolved.DefaultMaxTokens = ptr(int(maxTokens))
	if configured != nil {
		resolved.SystemPromptUpdate = configured.SystemPromptUpdate
		resolved.ToolUpdate = configured.ToolUpdate
	}
	if connection.Defaults.Thinking == "disabled" {
		resolved.Reasoning = &llm.LlmModelReasoningInfo{Efforts: offOnlyReasoningEfforts(), DefaultEffort: offReasoningEffort}
	} else {
		effort := highReasoningEffort
		switch connection.Defaults.ReasoningEffort {
		case "off":
			effort = offReasoningEffort
		case "low":
			effort = lowReasoningEffort
		case "max":
			effort = maxReasoningEffort
		}
		resolved.Reasoning = &llm.LlmModelReasoningInfo{Efforts: reasoningEfforts(), DefaultEffort: effort}
	}
	return resolved
}
