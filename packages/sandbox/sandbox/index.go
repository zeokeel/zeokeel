// Port of DSH packages/sandbox/sandbox/src/index.ts.
//
// Service Definition for the same-world process-confinement capability seam:
// wrap exact subprocess argv under a host-path file policy. Containers,
// microVMs, and remote execution replace the surrounding capability seam
// instead; this service shares the host kernel and filesystem.

package sandbox

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SandboxMode is the file-effect policy for confined processes. `read-only`
// permits only required sinks such as `/dev/null`; `workspace-write` also
// permits the workspace, explicit extra roots where supported, and
// backend-defined temp areas; `danger-full-access` bypasses confinement.
// Network and process visibility are outside this vocabulary.
type SandboxMode = string

// The three sandbox modes.
const (
	ModeReadOnly         SandboxMode = "read-only"
	ModeWorkspaceWrite   SandboxMode = "workspace-write"
	ModeDangerFullAccess SandboxMode = "danger-full-access"
)

// ConfinedSandboxMode is a confining (non-`danger-full-access`) mode — the
// modes a SandboxPolicy can carry.
type ConfinedSandboxMode = SandboxMode

// SandboxExecutionPolicy is the complete file-effect policy resolved for one
// capability call. The root is carried even under modes that do not consume
// it so callers can resolve policy once before choosing the enforcement path.
type SandboxExecutionPolicy struct {
	// Mode is the file-effect mode this execution runs under.
	Mode SandboxMode `json:"mode"`
	// WorkspaceRoot is the absolute root directory `workspace-write` may write under.
	WorkspaceRoot string `json:"workspaceRoot"`
	// AdditionalWritableRoots are extra physical absolute directories
	// `workspace-write` may also write under. Absence (nil) means none. The
	// enforcing host rejects missing, non-directory, and symlinked entries on
	// each call. Windows process confinement ignores these; harness
	// filesystem operations honor them. These grant nothing under
	// `read-only` or `danger-full-access`.
	AdditionalWritableRoots []string `json:"additionalWritableRoots,omitempty"`
	// SessionID is the opaque identity of the calling session (the branded
	// dsh-session SessionId); "" for agentless calls, which fall back to
	// per-call backend state.
	SessionID string `json:"sessionId,omitempty"`
}

// SandboxEnforcement is enforcement completeness for this host. `partial`
// means an active backend or older kernel ABI cannot govern every promised
// file effect; callers requiring an absolute boundary must not treat it as
// `full`.
type SandboxEnforcement = string

// The two enforcement levels.
const (
	EnforcementFull    SandboxEnforcement = "full"
	EnforcementPartial SandboxEnforcement = "partial"
)

// SandboxPolicy is what one confined execution is allowed to touch — carried
// PER CALL, not fixed on the provider. Its Mode is a ConfinedSandboxMode (DSH
// narrows the type; Go carries the same struct).
type SandboxPolicy = SandboxExecutionPolicy

// RunnerFailureRule is evidence that identifies a sandbox runner failing
// before it executes the wrapped command. A consumer first applies
// AllowedExitCodes when present, removes InformationalLines by
// case-insensitive exact line equality, then matches FatalSignatures
// case-insensitively within each remaining stderr line. Exit status alone
// never proves runner failure.
type RunnerFailureRule struct {
	// AllowedExitCodes are the nonzero exit codes on which this rule may
	// match; nil (omitted) permits any nonzero exit.
	AllowedExitCodes []int `json:"allowedExitCodes,omitempty"`
	// FatalSignatures are non-empty substrings identifying a fatal runner
	// diagnostic on one stderr line.
	FatalSignatures []string `json:"fatalSignatures"`
	// InformationalLines are benign stderr lines excluded by exact full-line
	// equality before fatal matching.
	InformationalLines []string `json:"informationalLines,omitempty"`
}

// ConfinedArgv is a SandboxProvider.Confine result: the argv to spawn in
// place of the caller's own, plus the enforcement completeness the selected
// backend achieves for it.
type ConfinedArgv struct {
	// Argv is the wrapped argv (runner, profile, separator, then the caller's argv).
	Argv []string `json:"argv"`
	// Enforcement is how completely the selected backend enforces the
	// policy's file effects.
	Enforcement SandboxEnforcement `json:"enforcement"`
	// DenialSignatures is the selected backend's denial DIALECT: the
	// case-insensitive stderr substrings a file effect denied by THIS backend
	// produces.
	DenialSignatures []string `json:"denialSignatures"`
	// RunnerFailureRules are structured runner-failure evidence rules.
	RunnerFailureRules []RunnerFailureRule `json:"runnerFailureRules"`
}

// SANDBOX_UNAVAILABLE is the error code for a requested confined mode when
// no backend is usable.
const SANDBOX_UNAVAILABLE = "SANDBOX_UNAVAILABLE"

// SandboxUnavailableError is returned when Confine cannot enforce the
// requested mode. It carries SANDBOX_UNAVAILABLE.
type SandboxUnavailableError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SandboxUnavailableError) Unwrap() error { return e.HarnessError }

// NewSandboxUnavailableError builds the fail-closed error (DSH `new
// SandboxUnavailableError(mode, detail?)`); detail "" means absent.
func NewSandboxUnavailableError(mode ConfinedSandboxMode, detail string) *SandboxUnavailableError {
	message := `sandbox mode "` + mode + `" is requested but no sandbox backend is usable on this host; ` +
		"refusing to run the command unconfined. Install bubblewrap or run a Landlock-enforcing " +
		"kernel (Linux), ensure sandbox-exec is usable (macOS), or ensure the ACL " +
		"restricted-token runner can start (Windows) — otherwise switch the consumer to " +
		"danger-full-access."
	if detail != "" {
		message += " Runner failure: " + detail
	}
	return &SandboxUnavailableError{dsherror.Named("SandboxUnavailableError", message, SANDBOX_UNAVAILABLE, nil)}
}

// SandboxPreparationErrorCode is one code from SANDBOX_PREPARATION_ERROR_CODES.
type SandboxPreparationErrorCode = string

// Every SandboxPreparationError code:
//   - SANDBOX_PREPARATION_FAILED — the provider could not set up host state the
//     confined process needs, such as a Windows ACL grant or a private temp
//     directory; the cause holds the platform failure.
//   - SANDBOX_INVALID_TEMP_ROOT — the host temp root lies inside the
//     workspace, so a private temp directory would inherit the workspace
//     grant; move the temp root or the workspace.
var SANDBOX_PREPARATION_ERROR_CODES = []SandboxPreparationErrorCode{"SANDBOX_PREPARATION_FAILED", "SANDBOX_INVALID_TEMP_ROOT"}

// SandboxPreparationError is returned by Confine when host preparation for
// an enforceable mode fails. The provider rolls back what it prepared before
// returning, and the command never runs.
type SandboxPreparationError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SandboxPreparationError) Unwrap() error { return e.HarnessError }

// NewSandboxPreparationError builds a SandboxPreparationError; cause is the
// platform failure (or an aggregate of it and its cleanup failures).
func NewSandboxPreparationError(message string, code SandboxPreparationErrorCode, cause error) *SandboxPreparationError {
	return &SandboxPreparationError{dsherror.Named("SandboxPreparationError", message, code, cause)}
}

// ServiceName is the Cordis service name (`ctx.sandbox`).
const ServiceName = "sandbox"

// Key is the typed handle of the `sandbox` service.
var Key = cordis.NewServiceKey[SandboxProvider](ServiceName)

// SandboxProvider is the abstract process-sandbox service. Confine must
// return enforcing argv or fail closed at wrap or runner-execution time;
// silent unconfined passthrough is forbidden. Functional probes arbitrate
// multi-runner chains and may be skipped for a sole candidate, whose own
// refusal remains the fail-closed end.
type SandboxProvider interface {
	// Confine wraps argv (the exact argv the caller is about to spawn, NOT a
	// shell string) so it executes confined under policy on this host; the
	// caller spawns the returned argv in place of its own. ctx carries
	// cancellation while the provider resolves the policy and runner.
	Confine(ctx context.Context, argv []string, policy SandboxPolicy) (ConfinedArgv, error)
}
