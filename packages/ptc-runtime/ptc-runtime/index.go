// Port of DSH packages/ptc-runtime/ptc-runtime/src/index.ts.
//
// Service Definition for the PTC execution capability seam that runs one
// model-written program against host async bindings. Runtimes know nothing
// about tools or sessions; consumers own those concerns.

package ptcruntime

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ServiceName is the Cordis service name (`ctx.ptcRuntime`).
const ServiceName = "ptcRuntime"

// Key is the typed handle of the `ptcRuntime` service.
var Key = cordis.NewServiceKey[PtcRuntime](ServiceName)

func set(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		out[value] = true
	}
	return out
}

// RESERVED_BINDING_GLOBALS_ORDER lists the output globals reserved for the
// runtime's console, inspection function, and image constructor, in DSH's
// insertion order.
var RESERVED_BINDING_GLOBALS_ORDER = []string{"console", "inspect", "Image"}

// RESERVED_BINDING_GLOBALS is the set form of RESERVED_BINDING_GLOBALS_ORDER.
var RESERVED_BINDING_GLOBALS = set(RESERVED_BINDING_GLOBALS_ORDER...)

// RESERVED_ERROR_MEMBERS_ORDER lists the Error fields unavailable as
// PtcBindingErrorClass.MemberNameProperty.
var RESERVED_ERROR_MEMBERS_ORDER = []string{"name", "message", "stack"}

// RESERVED_ERROR_MEMBERS is the set form of RESERVED_ERROR_MEMBERS_ORDER.
var RESERVED_ERROR_MEMBERS = set(RESERVED_ERROR_MEMBERS_ORDER...)

// RESERVED_BINDING_WORDS are ECMAScript keywords and strict-mode names
// unavailable as binding globals or error class names.
var RESERVED_BINDING_WORDS = set(
	"await", "break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete", "do",
	"else", "enum", "export", "extends", "false", "finally", "for", "function", "if", "import", "in",
	"instanceof", "new", "null", "return", "super", "switch", "this", "throw", "true", "try", "typeof",
	"var", "void", "while", "with", "yield", "let", "static", "implements", "interface", "package",
	"private", "protected", "public", "arguments", "eval",
)

// PtcRuntimeErrorCode is one PtcRuntimeError code.
type PtcRuntimeErrorCode = string

// Every PtcRuntimeError code:
//   - PTC_RUNTIME_UNAVAILABLE: the runtime was disposed, or a retained
//     environment's cleanup is incomplete.
//   - PTC_RUNTIME_CONFLICT: a program is already running for the same state
//     owner, or the owner's retained environment used another sandbox policy.
//   - PTC_RUNTIME_INVALID_ARGUMENT: a request or spec violates the contract.
const (
	PTC_RUNTIME_UNAVAILABLE      PtcRuntimeErrorCode = "PTC_RUNTIME_UNAVAILABLE"
	PTC_RUNTIME_CONFLICT         PtcRuntimeErrorCode = "PTC_RUNTIME_CONFLICT"
	PTC_RUNTIME_INVALID_ARGUMENT PtcRuntimeErrorCode = "PTC_RUNTIME_INVALID_ARGUMENT"
)

// PTC_RUNTIME_ERROR_CODES lists every PtcRuntimeError code.
var PTC_RUNTIME_ERROR_CODES = []PtcRuntimeErrorCode{PTC_RUNTIME_UNAVAILABLE, PTC_RUNTIME_CONFLICT, PTC_RUNTIME_INVALID_ARGUMENT}

// PtcRuntimeError is contract misuse a PtcRuntime rejects (name `PtcRuntimeError`).
type PtcRuntimeError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError.
func (e *PtcRuntimeError) Unwrap() error { return e.HarnessError }

// NewPtcRuntimeError builds a PtcRuntimeError; cause may be nil.
func NewPtcRuntimeError(message string, code PtcRuntimeErrorCode, cause error) *PtcRuntimeError {
	return &PtcRuntimeError{dsherror.Named("PtcRuntimeError", message, code, cause)}
}

// PtcTimeout is the configured numeric elapsed-time default and cap.
type PtcTimeout struct {
	DefaultMs float64 `json:"defaultMs"`
	MaxMs     float64 `json:"maxMs"`
}

// PtcRuntime registers one `ctx.ptcRuntime` implementation. Program, budget,
// abort, and substrate failures resolve in PtcRunResult; only contract
// misuse fails, with PtcRuntimeError. Embed BasePtcRuntime for DSH's
// non-abstract defaults.
type PtcRuntime interface {
	// Language is the source language Run expects, as a lowercase identifier.
	Language() string
	// Isolation is the execution substrate (`worker-thread`, `process`, `container`, …).
	Isolation() string
	// ProgramFormat is the source evaluation form.
	ProgramFormat() PtcProgramFormat
	// RetainsState says whether program memory is retained per state owner.
	RetainsState() bool
	// Release releases an owner's retained environment and awaits its resources.
	Release(ctx context.Context, owner any) error
	// RegisterEnvironmentInitializer registers source evaluated once per
	// environment; it returns the idempotent async disposer.
	RegisterEnvironmentInitializer(program string) (func(ctx context.Context) error, error)
	// ExecutionInstructions is provider-owned program usage guidance.
	ExecutionInstructions() string
	// SandboxMode is the deployment file-policy mode, "" without confinement support.
	SandboxMode() sandbox.SandboxMode
	// Timeout is the configured defaults and cap, nil when per-call overrides are unsupported.
	Timeout() *PtcTimeout
	// Resolve resolves supported options and provider defaults before execution.
	Resolve(request PtcRunRequest) (PtcRunSpec, error)
	// Run executes resolved inputs; program outcomes resolve as result fields.
	Run(spec PtcRunSpec) (PtcRunResult, error)
}

// BasePtcRuntime supplies DSH PtcRuntime's non-abstract members.
type BasePtcRuntime struct{}

// ProgramFormat defaults to `function-body`.
func (BasePtcRuntime) ProgramFormat() PtcProgramFormat { return FormatFunctionBody }

// RetainsState defaults to false.
func (BasePtcRuntime) RetainsState() bool { return false }

// Release has no retained resources to release.
func (BasePtcRuntime) Release(context.Context, any) error { return nil }

// RegisterEnvironmentInitializer is unsupported by default.
func (BasePtcRuntime) RegisterEnvironmentInitializer(string) (func(context.Context) error, error) {
	return nil, errors.New("PTC runtime: environment initialization is unsupported")
}

// ExecutionInstructions defaults to empty.
func (BasePtcRuntime) ExecutionInstructions() string { return "" }

// SandboxMode defaults to no confinement support.
func (BasePtcRuntime) SandboxMode() sandbox.SandboxMode { return "" }

// Timeout defaults to no per-call overrides.
func (BasePtcRuntime) Timeout() *PtcTimeout { return nil }
