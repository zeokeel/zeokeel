// Port of DSH packages/subagent/subagent/src/child-agent.ts.
//
// Shared in-process child composition: the delegation-depth budget, the durable
// session metadata, the resolved child AgentOptions, the delegated policy seed,
// and the scoped setup used by local activations.

package subagent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

// SubagentDepthError is thrown when starting a child would exceed the
// requested depth cap; Code is CodeDepthExceeded.
type SubagentDepthError struct {
	*SubagentError
	// AttemptedDepth is the resolved child depth.
	AttemptedDepth int
	// MaxDepth is the requested cap.
	MaxDepth int
}

// NewSubagentDepthError builds the failure.
func NewSubagentDepthError(attemptedDepth, maxDepth int) *SubagentDepthError {
	return &SubagentDepthError{
		SubagentError: NewSubagentError(
			"subagent depth "+itoa(attemptedDepth)+" exceeds maxDepth "+itoa(maxDepth), CodeDepthExceeded, nil),
		AttemptedDepth: attemptedDepth,
		MaxDepth:       maxDepth,
	}
}

// Unwrap exposes the embedded subagent failure so the code walk finds it.
func (e *SubagentDepthError) Unwrap() error { return e.SubagentError }

// ResolveChildDepth resolves the child's delegation depth from its parent and
// enforces an optional cap. The persisted parent header is the monotone floor,
// so a resumed parent cannot delegate as if it were top-level.
func ResolveChildDepth(parent coreagent.Agent, maxDepth *int) (int, error) {
	parentDepth, err := DelegationDepthOf(parent)
	if err != nil {
		return 0, err
	}
	childDepth := parentDepth + 1
	if !isSafeNonNegative(childDepth) {
		return 0, NewSubagentError("subagent child depth exceeds the safe-integer range", CodeInvalidDepth, nil)
	}
	if maxDepth != nil && childDepth > *maxDepth {
		return 0, NewSubagentDepthError(childDepth, *maxDepth)
	}
	return childDepth, nil
}

// ParentAgentOptionsForDelegation captures the parent's current model choice
// and configured output controls. A recorded choice applies even before the
// parent uses it in a request; adapter-defaulted effort remains unselected.
func ParentAgentOptionsForDelegation(parent coreagent.Agent) coreagent.AgentOptions {
	var created coreagent.AgentOptions
	if options := parent.Options(); options != nil {
		created = *options
	}
	created.Provider, created.Model, created.ReasoningEffort = "", "", ""
	if selection := parent.Model().Current(); selection != nil {
		created.Provider = selection.Provider
		created.Model = selection.Model
		created.ReasoningEffort = selection.ReasoningEffort
	}
	return created
}

// ResolveChildAgentOptions resolves the child's AgentOptions: the parent's
// provider/model, reasoning-effort, and maxTokens values unless the request
// overrides them, stamped with the child's own delegation depth. Changing the
// route without naming an effort clears the parent's route-owned effort so the
// selected model resolves its own default.
func ResolveChildAgentOptions(
	parent coreagent.Agent,
	requested *coreagent.AgentOptions,
	childDepth int,
) coreagent.AgentOptions {
	parentOptions := ParentAgentOptionsForDelegation(parent)
	resolved := coreagent.AgentOptions{
		Provider:        parentOptions.Provider,
		Model:           parentOptions.Model,
		ReasoningEffort: parentOptions.ReasoningEffort,
		MaxTokens:       parentOptions.MaxTokens,
	}
	if requested != nil {
		if requested.Provider != "" {
			resolved.Provider = requested.Provider
		}
		if requested.Model != "" {
			resolved.Model = requested.Model
		}
		if requested.ReasoningEffort != "" {
			resolved.ReasoningEffort = requested.ReasoningEffort
		}
		if requested.MaxTokens != nil {
			value := *requested.MaxTokens
			resolved.MaxTokens = &value
		}
		if requested.SubagentDepth != nil {
			value := *requested.SubagentDepth
			resolved.SubagentDepth = &value
		}
	}
	depth := childDepth
	resolved.SubagentDepth = &depth
	routeChanged := resolved.Provider != parentOptions.Provider || resolved.Model != parentOptions.Model
	if routeChanged && (requested == nil || requested.ReasoningEffort == "") {
		resolved.ReasoningEffort = ""
	}
	return resolved
}

// ChildSessionMeta builds the child session's durable creation metadata: the
// parent's workspace, its direct lineage, coarse product origin, the recursion
// budget that must survive persistence, and the composition the child runs
// under.
//
// selectedPreset "" uses the parent's live composition.
func ChildSessionMeta(
	parent coreagent.Agent,
	childDepth int,
	isSeeded bool,
	selectedPreset string,
) coreagent.CreateAgentMeta {
	parentHeader := parent.Session().Header()
	agentPreset := selectedPreset
	if agentPreset == "" {
		if presets, ok := cordis.Get(parent.Ctx(), agentpresetregistry.Key); ok && presets != nil {
			if composed, ok := presets.ComposedPreset(parent.Ctx()); ok {
				agentPreset = composed
			}
		}
	}
	depth := childDepth
	return coreagent.CreateAgentMeta{
		Cwd:             parentHeader.Cwd,
		ParentSession:   parentHeader.ID,
		IsSeeded:        isSeeded,
		Origin:          session.OriginSubagent,
		DelegationDepth: &depth,
		AgentPreset:     agentPreset,
	}
}

// ChildComposition is the scoped composition a child agent's creation window
// applies.
type ChildComposition struct {
	// AgentPreset is the preset to mount ("" shares a supplied creator or uses
	// host composition).
	AgentPreset string
	// Persona is the historical descriptor persona ("" = absent).
	Persona string
	// ToolFilter is the historical descriptor tool restriction (nil =
	// absent).
	ToolFilter *tools.ToolRestriction
}

// SUBAGENT_DELEGATION_CONTEXT is the model-facing delegation-scope and
// message-authorship statement for every in-process child, delivered as
// runtime context rather than a system-prompt section.
const SUBAGENT_DELEGATION_CONTEXT = "You are a delegated subagent: your permission scope was fixed when you were started and cannot be " +
	"widened from inside this session — operations that require approval are rejected automatically. " +
	"When the task needs access beyond that scope, do not retry the denied operation; state the " +
	"limitation in your reply so the delegating agent can handle it. Messages from other agents begin with " +
	"\"Agent <name> sent a message:\". Other user messages come from the human user, who reads this conversation " +
	"directly. You can still message other agents to coordinate, but answer the human user in your reply."

// ApplyChildComposition composes a child before publication and restores
// historical descriptor overrides. Explicit selection mounts the named preset;
// omission joins a supplied creator's current generation; a restored child
// without a saved preset uses host composition. Registrations belong to the
// child's scope.
func ApplyChildComposition(
	childCtx cordis.Context,
	parent coreagent.Agent,
	composition ChildComposition,
) error {
	presets, hasPresets := cordis.Get(childCtx, agentpresetregistry.Key)
	if composition.AgentPreset != "" {
		if !hasPresets || presets == nil {
			return NewSubagentError("selecting a child agent preset requires the agent-presets service", CodePresetUnavailable, nil)
		}
		if _, err := presets.Mount(childCtx, composition.AgentPreset); err != nil {
			return err
		}
		return applyChildOverrides(childCtx, composition)
	}
	if parent != nil && hasPresets && presets != nil {
		// ok=false means the parent has no mounted generation to inherit, so
		// the child keeps host composition.
		if _, _, err := presets.ComposeFrom(childCtx, parent.Ctx()); err != nil {
			return err
		}
	}
	return applyChildOverrides(childCtx, composition)
}

// applyChildOverrides contributes the delegation context and any historical
// descriptor overrides to the child's own scope.
func applyChildOverrides(childCtx cordis.Context, composition ChildComposition) error {
	prompt, ok := cordis.Get(childCtx, systemprompt.Key)
	if !ok || prompt == nil {
		return NewSubagentError("local subagents require the system-prompt service", CodeWorkingDirectoryUnavailable, nil)
	}
	interpolate := false
	if _, err := prompt.Context(childCtx, systemprompt.PromptContext{
		Name:        "subagent:delegation",
		Order:       prompt.GetContextOrder("SUBAGENT_DELEGATION"),
		Text:        SUBAGENT_DELEGATION_CONTEXT,
		Interpolate: &interpolate,
	}); err != nil {
		return err
	}
	if composition.Persona != "" {
		if _, err := prompt.Section(childCtx, systemprompt.PromptSection{
			Name:        systemprompt.PersonaPrefixSection,
			Order:       prompt.GetSectionOrder("DEPLOYMENT_PERSONA_PREFIX"),
			Text:        composition.Persona,
			Interpolate: &interpolate,
		}); err != nil {
			return err
		}
	}
	if composition.ToolFilter != nil {
		service, ok := cordis.Get(childCtx, tools.Key)
		if !ok || service == nil {
			return NewSubagentError("local subagents require the tools service", CodeWorkingDirectoryUnavailable, nil)
		}
		if _, err := service.Restrict(childCtx, *composition.ToolFilter); err != nil {
			return err
		}
	}
	return nil
}

// DelegatedPolicyOverrides is the policy seeded onto a child session's log at
// the delegation boundary.
type DelegatedPolicyOverrides struct {
	// PermissionPreset is the parent's current preset identity when it runs in
	// Auto or Full access ("" = none).
	PermissionPreset string
	// SandboxMode is the parent session's explicit sandbox-mode override
	// ("" = none).
	SandboxMode sandbox.SandboxMode
	// ApprovalPolicy is `never` whenever the approval capability is composed
	// ("" = none).
	ApprovalPolicy userapproval.ApprovalPolicy
}

// CaptureDelegatedPolicyOverrides captures the permission state to seed into
// one delegation. Call synchronously before the child start's first await.
func CaptureDelegatedPolicyOverrides(parent coreagent.Agent) DelegatedPolicyOverrides {
	var overrides DelegatedPolicyOverrides
	if presets, ok := cordis.Get(parent.Ctx(), permissionpresets.Key); ok && presets != nil {
		if preset, err := presets.Current(parent.Session()); err == nil {
			if preset == permissionpresets.AUTO_PRESET || preset == "danger-full-access" {
				overrides.PermissionPreset = preset
			}
		}
	}
	if policy, ok := cordis.Get(parent.Ctx(), sandboxpolicy.Key); ok && policy != nil {
		if mode, ok := policy.OverrideOf(parent.Session()); ok {
			overrides.SandboxMode = mode
		}
	}
	if _, ok := cordis.Get(parent.Ctx(), userapproval.Key); ok {
		overrides.ApprovalPolicy = userapproval.PolicyNever
	}
	return overrides
}

// AppendDelegatedPolicyOverrides appends the captured delegation policy onto
// the child's own log as `source: 'delegation'` events. Appends land after any
// fork seed, so fresh policy wins stale seed state.
func AppendDelegatedPolicyOverrides(
	childSession *session.Session,
	overrides DelegatedPolicyOverrides,
) error {
	if overrides.SandboxMode != "" {
		if _, err := childSession.Append(sandboxpolicy.EventMode, sandboxpolicy.ModeData{
			Mode: overrides.SandboxMode, Source: "delegation",
		}, nil); err != nil {
			return err
		}
	}
	if overrides.ApprovalPolicy != "" {
		if _, err := childSession.Append(userapproval.EventPolicy, userapproval.PolicyData{
			Policy: overrides.ApprovalPolicy, Source: "delegation",
		}, nil); err != nil {
			return err
		}
	}
	if overrides.PermissionPreset != "" {
		if _, err := childSession.Append(permissionpresets.EventPreset, permissionpresets.PresetData{
			Preset: overrides.PermissionPreset,
		}, nil); err != nil {
			return err
		}
	}
	return nil
}
