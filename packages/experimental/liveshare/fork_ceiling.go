// Port of DSH packages/experimental/liveshare/src/host/fork-ceiling.ts.
//
// What a forked child may actually do, decided per request rather than per
// session. A ceiling that is only a list of settings is not a limit: this
// decides each attempted tool use against the installed ceiling.

package liveshare

// ForkToolRequest is one tool use a child is attempting.
type ForkToolRequest struct {
	ChildSessionID string
	// SessionID is the session the requesting page holds.
	SessionID string
	Tool      string
}

// The stable refusals a child's tool use can receive.
const (
	ForkToolRefusalCeilingUninstalled = "fork-ceiling-uninstalled"
	ForkToolRefusalToolNotPermitted   = "fork-tool-not-permitted"
	ForkToolRefusalChildMismatch      = "fork-child-mismatch"
	ForkToolRefusalPathOutside        = "fork-path-outside-workspace"
	ForkToolRefusalPathsUnknown       = "fork-paths-unknown"
)

// ForkToolDecision is the outcome of one tool-use decision.
type ForkToolDecision struct {
	OK      bool
	Code    string
	Message string
}

// ForkToolDecisionOf decides one tool use by a forked child.
func ForkToolDecisionOf(ceiling *ForkCeiling, request ForkToolRequest) ForkToolDecision {
	if ceiling == nil {
		return ForkToolDecision{Code: ForkToolRefusalCeilingUninstalled,
			Message: "read-only execution limits are not installed on this host"}
	}
	if request.SessionID != request.ChildSessionID {
		return ForkToolDecision{Code: ForkToolRefusalChildMismatch,
			Message: "this session is not the fork this tool use came from"}
	}
	allowed := false
	for _, name := range ceiling.AllowedTools {
		if name == request.Tool {
			allowed = true
			break
		}
	}
	denied := false
	for _, name := range ceiling.DeniedCapabilities {
		if name == request.Tool {
			denied = true
			break
		}
	}
	if !allowed || denied {
		return ForkToolDecision{Code: ForkToolRefusalToolNotPermitted,
			Message: "a fork may not use " + request.Tool}
	}
	return ForkToolDecision{OK: true}
}
