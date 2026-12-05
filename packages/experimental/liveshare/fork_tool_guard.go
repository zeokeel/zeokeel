// Port of DSH packages/experimental/liveshare/src/host/fork-tool-guard.ts.
//
// The guard a forked child's own scoped tool runtime runs before every
// dispatch. It is registered on one child's context, so it speaks for that
// child alone: it refuses anything the ceiling does not permit, and it decides
// paths through the host's real filesystem authorization rather than by
// comparing strings or trusting a tool name.

package liveshare

import (
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// ForkToolExecution is one tool execution as the runtime presents it to a
// guard.
type ForkToolExecution struct {
	// Name is the tool being dispatched.
	Name string
	// Arguments are the parsed arguments the tool will receive.
	Arguments any
	// Agent is the agent the call runs on behalf of, which identifies the
	// child.
	Agent any
	// Token is the runtime's per-execution identity.
	Token tools.ToolExecutionToken
	// Turn is the turn this execution serves (0 = none).
	Turn float64
}

// ForkToolGuardPorts are the host services the guard needs.
type ForkToolGuardPorts struct {
	// ChildOf is the child session one execution belongs to.
	ChildOf func(execution ForkToolExecution) string
	// EnforcementInstalled reports whether that child's limit is installed.
	EnforcementInstalled func(childSessionID string) bool
	// ToolIsTrusted reports whether the definition about to run is one this
	// host vouches for.
	ToolIsTrusted func(childSessionID string, tool string) bool
	// AuthorizeReadPath reports whether this exact execution already had that
	// path authorized.
	AuthorizeReadPath func(childSessionID string, path string, token tools.ToolExecutionToken) bool
}

// ForkToolGuardRequest is the ceiling decision for one tool name and its paths.
type ForkToolGuardRequest struct {
	ChildSessionID string
	Tool           string
	// Paths are the paths the arguments name; nil when they could not be
	// established.
	Paths []string
	// Known is false when the paths could not be established.
	Known bool
	// NoFileEffect reports that the tool declares it touches no filesystem.
	NoFileEffect bool
	// Token is the runtime handle of this exact execution.
	Token tools.ToolExecutionToken
}

// DecideForkToolUseOf decides one tool execution for one child.
func DecideForkToolUseOf(ceiling *ForkCeiling, request ForkToolGuardRequest,
	ports PickForkToolGuardPorts) ForkToolDecision {
	decision := ForkToolDecisionOf(ceiling, ForkToolRequest{ChildSessionID: request.ChildSessionID,
		SessionID: request.ChildSessionID, Tool: request.Tool})
	if !decision.OK {
		return decision
	}
	if !ports.ToolIsTrusted(request.ChildSessionID, request.Tool) {
		return ForkToolDecision{Code: ForkToolRefusalToolNotPermitted,
			Message: "a fork may not use " + request.Tool + ", which this host did not install"}
	}
	if !request.Known {
		return ForkToolDecision{Code: ForkToolRefusalPathsUnknown,
			Message: "a fork may not run a tool whose paths could not be established"}
	}
	if len(request.Paths) == 0 && !request.NoFileEffect {
		return ForkToolDecision{Code: ForkToolRefusalPathsUnknown,
			Message: "a fork may not run a tool whose filesystem effect could not be established"}
	}
	for _, path := range request.Paths {
		if !ports.AuthorizeReadPath(request.ChildSessionID, path, request.Token) {
			return ForkToolDecision{Code: ForkToolRefusalPathOutside,
				Message: "a fork may only read inside the workspace it was granted"}
		}
	}
	return ForkToolDecision{OK: true}
}

// PickForkToolGuardPorts is the two ports DecideForkToolUseOf reads.
type PickForkToolGuardPorts struct {
	ToolIsTrusted     func(childSessionID string, tool string) bool
	AuthorizeReadPath func(childSessionID string, path string, token tools.ToolExecutionToken) bool
}

// ForkToolGuard builds the guard one child's tool runtime registers.
func ForkToolGuard(ports ForkToolGuardPorts, ceilingOf func(childSessionID string) *ForkCeiling,
	describe func(execution ForkToolExecution) SharedToolPaths) func(execution ForkToolExecution) *ForkToolDenial {
	return func(execution ForkToolExecution) *ForkToolDenial {
		childSessionID := ports.ChildOf(execution)
		// An execution this guard cannot attribute to a child is refused.
		if childSessionID == "" {
			return ForkToolDenialOf("a fork may not act without a child session", ForkDeniedChildUnknown)
		}
		if !ports.EnforcementInstalled(childSessionID) {
			return ForkToolDenialOf("read-only execution limits are not installed for this fork", ForkDeniedLimitsUninstalled)
		}
		described := describe(execution)
		decision := DecideForkToolUseOf(ceilingOf(childSessionID), ForkToolGuardRequest{ChildSessionID: childSessionID,
			Tool: execution.Name, Paths: described.Paths, Known: described.Known, NoFileEffect: described.NoFileEffect,
			Token: execution.Token}, PickForkToolGuardPorts{ToolIsTrusted: ports.ToolIsTrusted,
			AuthorizeReadPath: ports.AuthorizeReadPath})
		if decision.OK {
			return nil
		}
		if decision.Code == ForkToolRefusalPathOutside {
			return OutsideWorkspaceDenial(decision.Message)
		}
		return ForkToolDenialOf(decision.Message, refusalCodeOf(decision.Code))
	}
}

// refusalCodeOf maps one tool refusal to the liveshare fork-denied code.
func refusalCodeOf(code string) string {
	switch code {
	case ForkToolRefusalCeilingUninstalled:
		return ForkDeniedLimitsUninstalled
	case ForkToolRefusalToolNotPermitted:
		return ForkDeniedToolNotPermitted
	case ForkToolRefusalChildMismatch:
		return ForkDeniedChildMismatch
	case ForkToolRefusalPathsUnknown:
		return ForkDeniedPathsUnknown
	}
	return ForkDeniedToolNotPermitted
}

// ChildEnforcementPorts are the host services one child-scoped guard
// installation needs.
type ChildEnforcementPorts[Context any] struct {
	ContextOf             func(childSessionID string) Context
	RegisterGuard         func(context Context, guard func(ForkToolExecution) *ForkToolDenial) func()
	RecordEnforcement     func(childSessionID string, ceiling ForkCeiling) bool
	ReleaseEnforcement    func(childSessionID string)
	RegisterVerdictSource func(context Context, source func(ForkToolExecution) error) func()
}

// InstallChildEnforcement installs one child's execution limit and returns its
// disposer.
func InstallChildEnforcement[Context comparable](input struct {
	ChildSessionID string
	Ceiling        ForkCeiling
	Guard          func(ForkToolExecution) *ForkToolDenial
	VerdictSource  func(ForkToolExecution) error
}, ports ChildEnforcementPorts[Context]) func() {
	context := ports.ContextOf(input.ChildSessionID)
	var zero Context
	if context == zero {
		return nil
	}
	disposeVerdicts := ports.RegisterVerdictSource(context, input.VerdictSource)
	if disposeVerdicts == nil {
		return nil
	}
	var installationState struct {
		guard   func(ForkToolExecution) *ForkToolDenial
		active  bool
		dispose func()
	}
	guardDisposer := ports.RegisterGuard(context, func(execution ForkToolExecution) *ForkToolDenial {
		if !installationState.active {
			return ForkToolDenialOf("read-only execution limits are not installed for this fork", ForkDeniedLimitsUninstalled)
		}
		return installationState.guard(execution)
	})
	if guardDisposer == nil {
		disposeVerdicts()
		return nil
	}
	if !ports.RecordEnforcement(input.ChildSessionID, input.Ceiling) {
		disposeVerdicts()
		guardDisposer()
		return nil
	}
	installationState.guard = input.Guard
	installationState.active = true
	installationState.dispose = func() {
		if !installationState.active {
			return
		}
		installationState.active = false
		disposeVerdicts()
		ports.ReleaseEnforcement(input.ChildSessionID)
	}
	return installationState.dispose
}
