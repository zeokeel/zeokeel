// Port of DSH apps/desktop-host/src/index.ts (message dispatch) and
// src/types.ts (shared-texture messages).
//
// The reference Host receives untyped `process.send` messages and validates
// every field before acting. ZeoKeel's Host runs in-process, so this file keeps
// the wire shapes and the strict validation: the desktop shell decodes a
// message with ParseRequest and dispatches it through Host.Handle, and tests
// pin the accept/reject set the same way DSH's do.

package desktophost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Request kinds a shell sends to the Host.
const (
	// MessageShutdown asks the Host to shut its tree down and answer
	// `shutdown-complete` (DSH `{type:'shutdown'}`; also ends a pending
	// credential receipt).
	MessageShutdown = "shutdown"
	// MessageDesktopAuth carries the private startup credential.
	MessageDesktopAuth = "desktop-auth"
	// MessageFileDragResource asks the Host to authorize one dragged file.
	MessageFileDragResource = "file-drag-resource"
	// MessageFileDragCancel aborts one in-flight file-drag read.
	MessageFileDragCancel = "file-drag-cancel"
	// MessageQuitInspection asks whether quitting now would interrupt work.
	MessageQuitInspection = "quit-inspection"
	// MessageUpdateTasks asks the Host to inspect, lock, or unlock update
	// admission.
	MessageUpdateTasks = "update-tasks"
	// MessageSharedTexture is the shared-texture control request.
	MessageSharedTexture = "shared-texture"
)

// Answer kinds a Host sends to the shell.
const (
	// MessageStarting announces the Host lifetime before profile startup.
	MessageStarting = "starting"
	// MessageReady carries the entry URL and boot injections.
	MessageReady = "ready"
	// MessageFatal carries the inspected startup failure.
	MessageFatal = "fatal"
	// MessageShutdownComplete answers a completed shutdown.
	MessageShutdownComplete = "shutdown-complete"
	// MessagePluginOperation carries one plugin-management diagnostic.
	MessagePluginOperation = "plugin-operation"
	// MessagePlatformSession carries the current Platform credential or null.
	MessagePlatformSession = "platform-session"
)

// Update admission actions (DSH `update-tasks` action union).
const (
	UpdateInspect = "inspect"
	UpdateLock    = "lock"
	UpdateUnlock  = "unlock"
)

// ErrRequestInvalid is the uniform decode failure; DSH returns silently for
// malformed messages, so the shell treats it as "ignore".
var ErrRequestInvalid = errors.New("desktop host: invalid request")

// Request is one validated shell→Host message. Only the fields the kind names
// are populated.
type Request struct {
	// Kind is the message type.
	Kind string
	// RequestID is the positive safe integer the reply is correlated by
	// (file-drag-resource, file-drag-cancel, quit-inspection, update-tasks,
	// shared-texture).
	RequestID int64
	// Address is the session-scoped file address of a drag resource.
	Address string
	// Action is the update-tasks admission action.
	Action string
	// Secret is the desktop startup credential.
	Secret string
}

// ParseRequest decodes and validates one shell→Host message, mirroring the
// reference implementation's runtime checks: unknown types are rejected,
// request ids must be positive safe integers, the update action must be one of
// inspect/lock/unlock, and the drag address must be a string.
func ParseRequest(data []byte) (Request, error) {
	var raw map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return Request{}, ErrRequestInvalid
	}
	if _, err := decoder.Token(); err != io.EOF {
		return Request{}, ErrRequestInvalid
	}
	var kind string
	if err := json.Unmarshal(raw["type"], &kind); err != nil {
		return Request{}, ErrRequestInvalid
	}
	request := Request{Kind: kind}
	switch kind {
	case MessageShutdown:
		return request, nil
	case MessageDesktopAuth:
		secret, ok := stringField(raw, "secret")
		if !ok {
			return Request{}, ErrRequestInvalid
		}
		request.Secret = secret
		return request, nil
	case MessageFileDragCancel:
		id, ok := requestIDField(raw)
		if !ok {
			return Request{}, ErrRequestInvalid
		}
		request.RequestID = id
		return request, nil
	case MessageFileDragResource:
		id, ok := requestIDField(raw)
		if !ok {
			return Request{}, ErrRequestInvalid
		}
		address, ok := stringField(raw, "address")
		if !ok {
			return Request{}, ErrRequestInvalid
		}
		request.RequestID, request.Address = id, address
		return request, nil
	case MessageQuitInspection:
		id, ok := requestIDField(raw)
		if !ok {
			return Request{}, ErrRequestInvalid
		}
		request.RequestID = id
		return request, nil
	case MessageUpdateTasks:
		id, ok := requestIDField(raw)
		if !ok {
			return Request{}, ErrRequestInvalid
		}
		action, ok := stringField(raw, "action")
		if !ok || (action != UpdateInspect && action != UpdateLock && action != UpdateUnlock) {
			return Request{}, ErrRequestInvalid
		}
		request.RequestID, request.Action = id, action
		return request, nil
	case MessageSharedTexture:
		id, ok := requestIDField(raw)
		if !ok {
			return Request{}, ErrRequestInvalid
		}
		request.RequestID = id
		return request, nil
	}
	return Request{}, ErrRequestInvalid
}

// stringField reads one required string field.
func stringField(raw map[string]json.RawMessage, name string) (string, bool) {
	value, ok := raw[name]
	if !ok {
		return "", false
	}
	var text string
	if err := json.Unmarshal(value, &text); err != nil {
		return "", false
	}
	return text, true
}

// requestIDField reads a positive safe integer request id.
func requestIDField(raw map[string]json.RawMessage) (int64, bool) {
	value, ok := raw["requestId"]
	if !ok {
		return 0, false
	}
	return parseSafeInteger(value)
}

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER; DSH rejects request
// ids beyond it because they no longer round-trip through a double.
const maxSafeInteger = 9007199254740991

// parseSafeInteger reads a JSON number that is a positive decimal integer
// literal within the safe range (DSH `Number.isSafeInteger`). Fractions,
// exponents, strings, and signs are rejected.
func parseSafeInteger(data []byte) (int64, bool) {
	var decoded any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return 0, false
	}
	number, ok := decoded.(json.Number)
	if !ok {
		return 0, false
	}
	text := number.String()
	if text == "" {
		return 0, false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	id, err := number.Int64()
	if err != nil || id < 1 || id > maxSafeInteger {
		return 0, false
	}
	return id, true
}

// Reply shapes the Host answers with. One of Value and Error is set, as DSH
// keeps exactly one of `value` and `error` on a reply.

// LocalDragResourceReply answers a file-drag-resource request.
type LocalDragResourceReply struct {
	// Type is always MessageFileDragResource.
	Type string `json:"type"`
	// RequestID echoes the request.
	RequestID int64 `json:"requestId"`
	// Resource is the verified Host-local file identity, or nil.
	Resource *LocalDragResource `json:"resource"`
	// Error is the shell-facing failure text, or "".
	Error string `json:"error,omitempty"`
}

// QuitInspectionReply answers a quit-inspection request. An unknown state is
// reported as active work so the shell asks before quitting.
type QuitInspectionReply struct {
	// Type is always MessageQuitInspection.
	Type string `json:"type"`
	// RequestID echoes the request.
	RequestID int64 `json:"requestId"`
	// ActiveTasks reports interruptible work.
	ActiveTasks bool `json:"activeTasks"`
	// ScheduledTasks reports an armed reminder timer in a loaded Session.
	ScheduledTasks bool `json:"scheduledTasks"`
	// Error is the failure text, or "".
	Error string `json:"error,omitempty"`
}

// UpdateTasksReply answers an update-tasks request.
type UpdateTasksReply struct {
	// Type is always MessageUpdateTasks.
	Type string `json:"type"`
	// RequestID echoes the request.
	RequestID int64 `json:"requestId"`
	// Active reports whether stopping the Host would interrupt work.
	Active bool `json:"active"`
	// Error is the failure text, or "".
	Error string `json:"error,omitempty"`
}

// FatalReply is the startup failure the shell reports.
type FatalReply struct {
	// Type is always MessageFatal.
	Type string `json:"type"`
	// Message is the failure message.
	Message string `json:"message"`
	// Diagnostic is the bounded formatted diagnostic.
	Diagnostic string `json:"diagnostic"`
}

// ReadyReply announces the entry URL and boot injections.
type ReadyReply struct {
	// Type is always MessageReady.
	Type string `json:"type"`
	// URL is the loopback entry URL.
	URL string `json:"url"`
	// Injections are the index injection rows for the admitted Peer.
	Injections json.RawMessage `json:"injections,omitempty"`
}

// ValidateSharedTextureAction validates one shared-texture control op name
// (DSH `SharedTextureHostRequest['op']`).
func ValidateSharedTextureAction(op string) error {
	switch op {
	case "capabilities", "adapter-luid":
		return nil
	}
	return fmt.Errorf("desktop host: unknown shared-texture op %q", op)
}
