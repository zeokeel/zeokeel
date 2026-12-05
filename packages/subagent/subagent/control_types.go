// Port of DSH packages/subagent/subagent/src/control-types.ts.
//
// Client-safe recursive catalog rows and browser continuation requests,
// receipts, and failures. The request structs double as the Gateway argument
// structs, so each field carries the wire name in its `remote` tag.

package subagent

import (
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Browser control failure codes (DSH `RemoteErrorDetailsMap` keys of this
// package).
const (
	// RemoteErrInvalidTimeZone: a browser-supplied zone is neither UTC nor a
	// canonical IANA name.
	RemoteErrInvalidTimeZone = "subagent/invalid-time-zone"
	// RemoteErrNotResumable: the addressed child cannot take a continuation.
	RemoteErrNotResumable = "subagent/not-resumable"
	// RemoteErrUnauthorized: the supplied address or live tree identity could
	// not be verified.
	RemoteErrUnauthorized = "subagent/unauthorized"
	// RemoteErrAttachmentInvalid: image admission or model image-capability
	// refusal.
	RemoteErrAttachmentInvalid = "subagent/attachment-invalid"
	// RemoteErrDeliveryUnavailable: the child exists but its inbox cannot
	// admit the message now.
	RemoteErrDeliveryUnavailable = "subagent/delivery-unavailable"
	// RemoteErrModelUnavailable: the requested route or effort is unavailable;
	// the previous choice is unchanged.
	RemoteErrModelUnavailable = "subagent/model-unavailable"
	// RemoteErrModelSelectionUnavailable: the child cannot accept a model
	// selection now.
	RemoteErrModelSelectionUnavailable = "subagent/model-selection-unavailable"
	// RemoteErrModelSelectionUnconfirmed: selection may have changed; reload
	// child state before deciding whether to retry.
	RemoteErrModelSelectionUnconfirmed = "subagent/model-selection-unconfirmed"
)

// ListEntry is one recursive catalog row (DSH `SubagentListEntry`): a child
// row (Kind "child") or a branch diagnostic (Kind "diagnostic"), plus the
// catalog parent and depth of the recursive listing.
type ListEntry struct {
	// Kind is "child" or "diagnostic".
	Kind string
	// ID is the durable child session id (or the diagnostic candidate's id).
	ID session.SessionID
	// Mode is the child's known mode (`one-shot`, `continuable`, `external`,
	// `unknown`); "" for a diagnostic.
	Mode string
	// Label is the durable creation label ("" = absent).
	Label string
	// Name is the child's name ("" = absent on historical entries).
	Name string
	// Activity is "running" or "inactive"; "" for a diagnostic.
	Activity string
	// HasChildren reports whether the child catalog contains a direct child.
	HasChildren bool
	// Reason is the diagnostic kind: `corrupt`, `unsupported`, or
	// `unavailable`.
	Reason string
	// ParentID is the parent whose catalog contains this child.
	ParentID session.SessionID
	// Depth is the edge distance from the requested root; direct children
	// are 1.
	Depth int
	// Path is the slash-separated names from the requested root; nil = this
	// child or an ancestor below the root has no name.
	Path *string
}

// List entry kinds.
const (
	// ListKindChild is one catalog child row.
	ListKindChild = "child"
	// ListKindDiagnostic is one branch diagnostic.
	ListKindDiagnostic = "diagnostic"
)

// Diagnostic reasons.
const (
	// DiagnosticCorrupt: the child catalog read found invalid or conflicting
	// Session data.
	DiagnosticCorrupt = "corrupt"
	// DiagnosticUnsupported: the parent catalog records an unknown child
	// mode; its readable catalog is still traversed.
	DiagnosticUnsupported = "unsupported"
	// DiagnosticUnavailable: the child catalog could not be read.
	DiagnosticUnavailable = "unavailable"
)

// Delivery is one Agent inbox destination for a continuation message.
type Delivery string

// Delivery destinations.
const (
	// DeliveryQueue targets a later turn.
	DeliveryQueue Delivery = "queue"
	// DeliverySteer targets the nearest step.
	DeliverySteer Delivery = "steer"
)

// PromptPart is one browser prompt part (DSH `PromptContentPart`): a text
// part or an image part.
type PromptPart struct {
	// Type is "text" or "image".
	Type string `json:"type"`
	// Text is the text of a "text" part.
	Text string `json:"text,omitempty"`
	// MediaType is the image media type of an "image" part.
	MediaType string `json:"mediaType,omitempty"`
	// Data is the base64-encoded image data of an "image" part.
	Data string `json:"data,omitempty"`
	// Name is the optional image file name.
	Name string `json:"name,omitempty"`
}

// requestArgs wraps one Remote method's request parameter (DSH: the single
// `request` argument of the generated InvocationDescriptor).
type requestArgs[T any] struct {
	Request T `remote:"request"`
}

// PromptRequest is one human message addressed to a continuable subagent
// (DSH `SubagentPromptRequest`).
type PromptRequest struct {
	// RequestID is the identity persisted on the accepted message.
	RequestID string `json:"requestId"`
	// ChildSessionID is the target child.
	ChildSessionID session.SessionID `json:"childSessionId"`
	// Delivery is whether this message queues a later turn or targets the
	// nearest step.
	Delivery string `json:"delivery"`
	// Content is the browser prompt parts delivered as the child's user
	// message.
	Content []PromptPart `json:"content"`
	// ClientTimeZone is the optional browser zone ("" = absent).
	ClientTimeZone string `json:"clientTimeZone,omitempty"`
}

// PromptReceipt is the inbox identity returned once the continuation accepts
// one human message.
type PromptReceipt struct {
	MessageID llm.MessageID `json:"messageId"`
}

// InterruptArgs addresses one durable child Session to interrupt.
type InterruptArgs struct {
	ChildSessionID session.SessionID `remote:"childSessionId"`
}

// InterruptReceipt is the uniform acknowledgement that one interrupt request
// was admitted.
type InterruptReceipt struct {
	Accepted bool `json:"accepted"`
}

// SelectModelRequest is the complete human-selected model choice for a
// continuable child.
type SelectModelRequest struct {
	ChildSessionID  session.SessionID `json:"childSessionId"`
	Provider        string            `json:"provider"`
	Model           string            `json:"model"`
	ReasoningEffort string            `json:"reasoningEffort,omitempty"`
}

// SelectModelReceipt is the choice returned after the child's persistence
// barrier confirms it.
type SelectModelReceipt struct {
	Selected coreagent.ModelSelection `json:"selected"`
}
