// Port of DSH packages/core/tool-registry-ptc/src/types.ts and
// src/client.ts.
//
// Client-safe PTC dispatch events and message-source declarations.

package toolregistryptc

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Session event types.
const (
	// EventPtcDispatchStart is one sub-dispatch STARTING inside a `run_code`
	// program: the parent call id, the opaque sub-call id (new calls use
	// `<parent>:ptc:<n>`, numbered in submission order), and the tool name
	// with its JSON-normalized arguments. Appended when the scheduler
	// actually starts the call; log-only.
	EventPtcDispatchStart = "tool/ptc-dispatch-start"
	// EventPtcDispatch is one bridged sub-dispatch SETTLING with its complete
	// durable outcome in `tool/result`'s vocabulary. Every started sub-call
	// settles with exactly one; log-only, appended inside the parent
	// `run_code` execution.
	EventPtcDispatch = "tool/ptc-dispatch"
)

// SourcePtcMode is the `ptc-mode` message source kind: PTC context,
// including deferred subcall images and host environment-reset notices.
const SourcePtcMode = "ptc-mode"

// PtcDispatchStartEventData is the payload recorded when one nested PTC mode
// tool dispatch starts (DSH field order).
type PtcDispatchStartEventData struct {
	RootCallID   llm.ToolCallID  `json:"rootCallId"`
	ParentCallID llm.ToolCallID  `json:"parentCallId"`
	SubCallID    llm.ToolCallID  `json:"subCallId"`
	Name         string          `json:"name"`
	Arguments    json.RawMessage `json:"arguments"`
}

// PtcDispatchEventData is the payload recorded when one nested PTC mode tool
// dispatch settles (DSH append order: ids, name, arguments, isError, error,
// content, meta).
type PtcDispatchEventData struct {
	RootCallID   llm.ToolCallID  `json:"rootCallId"`
	ParentCallID llm.ToolCallID  `json:"parentCallId"`
	SubCallID    llm.ToolCallID  `json:"subCallId"`
	Name         string          `json:"name"`
	Arguments    json.RawMessage `json:"arguments"`
	IsError      bool            `json:"isError"`
	// Error is the optional failure identity and raw user-facing detail,
	// outside model-facing content.
	Error   *tools.ToolErrorInfo `json:"error,omitempty"`
	Content []llm.ContentBlock   `json:"content"`
	// Meta is replayable tool-owned presentation metadata.
	Meta json.RawMessage `json:"meta,omitempty"`
}
