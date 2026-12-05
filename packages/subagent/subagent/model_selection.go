// Port of DSH packages/subagent/subagent/src/model-selection.ts.
//
// Model selection resolved before a local child is created or restored.

package subagent

import (
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// requireInitialModel requires the complete initial selection before
// publishing a child. It returns the detached model selection, excluding
// activation controls, and fails with CodeModelUnavailable when the provider
// or model is absent.
func requireInitialModel(options *coreagent.AgentOptions) (coreagent.ModelSelection, error) {
	var provider, model string
	var effort llm.ReasoningEffortID
	if options != nil {
		provider, model, effort = options.Provider, options.Model, options.ReasoningEffort
	}
	if provider == "" || model == "" {
		return coreagent.ModelSelection{}, NewSubagentError(
			"subagent startup requires a provider and model; select both before creating a child", CodeModelUnavailable, nil)
	}
	return coreagent.ModelSelection{Provider: provider, Model: model, ReasoningEffort: effort}, nil
}

// restorationOptions builds the Agent options for restoring a saved child.
// The restored Agent reads its recorded choice from the child's own log first;
// a historical descriptor route applies only when that log records neither a
// choice nor a request.
//
// recorded nil means the observed log has no next choice; selecting non-nil is
// the choice a maintenance restore is about to record and supplies the route
// only when neither source has one. It fails with CodeNotResumable when no
// source supplies a complete model.
func restorationOptions(
	descriptor ContinuableSubagentDescriptorData,
	recorded *coreagent.ModelSelection,
	selecting *coreagent.ModelSelection,
) (*coreagent.AgentOptions, error) {
	provider, model := descriptor.AgentProvider, descriptor.AgentModel
	if recorded == nil && (provider == "" || model == "") {
		if selecting != nil {
			return &coreagent.AgentOptions{
				Provider:        selecting.Provider,
				Model:           selecting.Model,
				ReasoningEffort: selecting.ReasoningEffort,
			}, nil
		}
		return nil, NewSubagentError(
			"subagent has no complete saved model selection and cannot be resumed; select its model or create a new child",
			CodeNotResumable, nil)
	}
	return &coreagent.AgentOptions{
		Provider:        provider,
		Model:           model,
		ReasoningEffort: descriptor.AgentReasoningEffort,
	}, nil
}
