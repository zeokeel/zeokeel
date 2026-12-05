// Port of DSH packages/llm/llm-pi-ai/src/models.ts. createModels is the Go
// piModels collection (pi_runtime.go); createProvider is buildProvider's
// single-protocol branch (provider.go).

package llmpiai

import "github.com/zeokeel/zeokeel/packages/llm/llm"

// getSupportedThinkingLevels is models.ts getSupportedThinkingLevels.
func getSupportedThinkingLevels(model *piModel) []string {
	if !model.Reasoning {
		return []string{"off"}
	}
	var out []string
	for _, level := range thinkingLevels {
		mapped, present := model.ThinkingLevelMap[level]
		if present && mapped == nil {
			continue
		}
		if (level == "xhigh" || level == "max") && !present {
			continue
		}
		out = append(out, level)
	}
	return out
}

// conversationUpdates is models.ts conversationUpdates.
func conversationUpdates(model *piModel) (systemPromptUpdate, toolUpdate string) {
	if !model.compatTrue("supportsMidConvoSystemMessages") {
		return "", ""
	}
	systemPromptUpdate = llm.SystemPromptUpdateInHistory
	switch {
	case model.API == "anthropic-messages" && model.compatTrue("supportsMidConvoToolChanges"):
		toolUpdate = llm.ToolUpdateInHistory
	case model.API == "openai-completions" && model.compatTrue("supportsMidConvoToolAdditions"):
		toolUpdate = llm.ToolUpdateAdditionOnly
	case (model.API == "openai-responses" || model.API == "azure-openai-responses" || model.API == "openai-codex-responses") &&
		(model.compatTrue("supportsAdditionalTools") || model.compatTrue("supportsToolSearch")):
		toolUpdate = llm.ToolUpdateAdditionOnly
	}
	return systemPromptUpdate, toolUpdate
}
