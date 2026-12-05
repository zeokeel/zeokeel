// Port of DSH packages/sandbox/sandbox-policy/src/session-mode.ts.
//
// Per-session sandbox-mode override: the session log as the store. A runtime
// switch (a UI policy control or test scenario) is recorded as one
// `sandbox/mode` event on the session it applies to; effective = projection
// state ?? the deployment default, so an override survives restart by
// replay, two sessions can never see each other's state, and there is no
// external config store. The event is log-only (the `approval/*` precedent);
// EXECUTION honors the same fold through SandboxPolicyService.Resolve.

package sandboxpolicy

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// EventMode is the log-only `sandbox/mode` Session event: the LAST such
// event is the session's override.
const EventMode = "sandbox/mode"

// ModeData is the `sandbox/mode` payload. Source "delegation" marks an
// override seeded into a child; "" is a runtime switch.
type ModeData struct {
	Mode   sandbox.SandboxMode `json:"mode"`
	Source string              `json:"source,omitempty"`
}

// SANDBOX_MODES is every SandboxMode, for option advertisement and runtime
// validation of untrusted mode strings.
var SANDBOX_MODES = []sandbox.SandboxMode{sandbox.ModeReadOnly, sandbox.ModeWorkspaceWrite, sandbox.ModeDangerFullAccess}

// SetSandboxMode is THE write path for a session's sandbox-mode override:
// it appends exactly one `sandbox/mode` event. It takes effect on the
// session's next confined call. The error is the append failure.
func SetSandboxMode(s *session.Session, mode sandbox.SandboxMode) error {
	_, err := s.Append(EventMode, ModeData{Mode: mode}, nil)
	return err
}
