// Port of DSH packages/ptc-runtime/ptc-runtime/src/types.ts.
//
// Vocabulary types for the PTC execution seam: what a caller hands a
// PtcRuntime and what it gets back.

package ptcruntime

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// PtcOutput is one raw text fragment (`type: "text"`) or inspected image
// (`type: "image"`), in emission order; adjacent text concatenates without
// separators.
type PtcOutput struct {
	Type       string                         `json:"type"`
	Text       string                         `json:"text,omitempty"`
	Attachment *attachment.ImageAttachmentRef `json:"attachment,omitempty"`
}

// PtcProgramFormat is the source evaluation form: `function-body`, `repl`,
// `script` or `scoped-repl`.
type PtcProgramFormat = string

// Program formats.
const (
	FormatFunctionBody PtcProgramFormat = "function-body"
	FormatRepl         PtcProgramFormat = "repl"
	FormatScript       PtcProgramFormat = "script"
	FormatScopedRepl   PtcProgramFormat = "scoped-repl"
)

// PtcJsonValue is a lossless JSON value (nil, bool, float64, string,
// []any, map[string]any), or a host-issued *PtcImage / *PtcInspectableValue
// in a binding resolution.
type PtcJsonValue = any

// PtcBindingFunction is one host-side function exposed to the program as an
// async callable. args is lossless JSON; an error surfaces inside the
// program as a rejection of the corresponding call.
type PtcBindingFunction func(ctx context.Context, args any) (PtcJsonValue, error)

// PtcBindingErrorClass is the program-visible typed rejection for one
// binding namespace.
type PtcBindingErrorClass struct {
	// Name is the constructor global and resulting `Error.name`.
	Name string `json:"name"`
	// MemberNameProperty is the non-empty own property carrying the member
	// name, excluding RESERVED_ERROR_MEMBERS.
	MemberNameProperty string `json:"memberNameProperty"`
}

// PtcBindingNamespace is a named group of binding functions exposed as one
// global object. Function names are arbitrary own-property strings.
type PtcBindingNamespace struct {
	// Global must match `[A-Za-z_$][A-Za-z0-9_$]*` and exclude
	// RESERVED_BINDING_WORDS and RESERVED_BINDING_GLOBALS.
	Global string
	// Functions are keyed by the exact name the program calls.
	Functions map[string]PtcBindingFunction
	// ErrorClass is the optional typed rejection contract.
	ErrorClass *PtcBindingErrorClass
}

// PtcRunRequest is the caller input for one program; Resolve validates
// supported options and supplies directory, deadline and authority.
type PtcRunRequest struct {
	// Program is the source in the runtime's language and program format.
	Program string
	// DiscardCompletion discards the completion without JSON validation.
	DiscardCompletion bool
	// StateOwner is the object-identity owner of optional in-memory state
	// (nil requests a fresh environment). Consumers must Release it.
	StateOwner any
	// Bindings are exposed to the program, one global object per namespace.
	Bindings []PtcBindingNamespace
	// Cwd is the working directory in the execution world ("" = provider default).
	Cwd string
	// TimeoutMs is the elapsed budget; nil uses provider defaults unless
	// NoTimeout requests no deadline (DSH `null`).
	TimeoutMs *float64
	// NoTimeout is DSH `timeoutMs: null`.
	NoTimeout bool
	// SandboxPolicy is the resolved authority; providers without
	// confinement reject an explicit policy.
	SandboxPolicy *sandbox.SandboxExecutionPolicy
	// Signal aborts the run (hard); in-flight binding calls are the caller's
	// to settle.
	Signal context.Context
}

// PtcRunSpec is the fully resolved execution input: Cwd is absolute and
// TimeoutMs is a positive finite budget or nil for no deadline.
type PtcRunSpec struct {
	PtcRunRequest
}

// PtcRunSandbox is the file confinement applied to a program.
type PtcRunSandbox struct {
	Mode        sandbox.SandboxMode        `json:"mode"`
	Denied      bool                       `json:"denied"`
	Enforcement sandbox.SandboxEnforcement `json:"enforcement,omitempty"`
}

// PtcRunFailure is why a run failed. Kind is one of `exception`, `timeout`,
// `abort`, `worker-exit`, `invalid-output`, `output-limit`, `protocol`,
// `sandbox-unavailable`.
type PtcRunFailure struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// PtcRunResult is the outcome of one run; an error is a field, never a
// rejection of Run.
type PtcRunResult struct {
	Sandbox         *PtcRunSandbox `json:"sandbox,omitempty"`
	Value           PtcJsonValue   `json:"value,omitempty"`
	HasValue        bool           `json:"-"`
	Output          []PtcOutput    `json:"output"`
	OutputTruncated bool           `json:"outputTruncated,omitempty"`
	Error           *PtcRunFailure `json:"error,omitempty"`
}
