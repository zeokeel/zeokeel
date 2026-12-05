// Port of DSH packages/sdk/protocol/src/types.ts.
//
// Named wire types for the DeepSeek Harness SDK runtime protocol: its
// request/result pairs and server-to-client notification payloads exchanged
// over the newline-delimited JSON-RPC stdio transport. The server plugin and
// SDK clients share these shapes; InitializeResult.serverInfo.name stays the
// wire-stable `deepseek-harness-sdk-runtime`.

package protocol

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// Wire-stable server identity returned by initialization.
const (
	// ServerName is the wire-stable SDK runtime identity.
	ServerName = "deepseek-harness-sdk-runtime"
	// ServerVersion is the identity version the server reports.
	ServerVersion = "0.0.1"
)

// SdkCapabilities are the host-provided capabilities of the handshake
// (`initialize` `capabilities`).
type SdkCapabilities struct {
	// UserQuestions enables runtime-to-host structured user input (nil =
	// absent, which retains the native in-process answerers).
	UserQuestions *bool `json:"userQuestions,omitempty"`
}

// InitializeParams are the parameters for the process-wide SDK handshake.
type InitializeParams struct {
	// CWD is the working directory recorded on every SDK-created session's
	// header.
	CWD string `json:"cwd"`
	// ApprovalRequests enables server-to-client approval/request calls;
	// nil leaves existing answerers in control.
	ApprovalRequests *bool `json:"approvalRequests,omitempty"`
	// Provider is the provider route every SDK-created agent runs on.
	Provider string `json:"provider"`
	// Model is the model name every SDK-created agent runs on.
	Model string `json:"model"`
	// ReasoningEffort is the optional adapter-owned reasoning effort for the
	// selected provider/model route ("" = absent).
	ReasoningEffort llm.ReasoningEffortID `json:"reasoningEffort,omitempty"`
	// MaxTokens is the optional positive output-token cap inherited by
	// SDK-created agents and their in-process descendants.
	MaxTokens *int `json:"maxTokens,omitempty"`
	// Capabilities are the host-provided capabilities.
	Capabilities *SdkCapabilities `json:"capabilities,omitempty"`
}

// InitializeResult is the wire-stable server identity returned by
// initialization.
type InitializeResult struct {
	// ServerInfo is the wire-stable server identity and version.
	ServerInfo ServerInfo `json:"serverInfo"`
}

// ServerInfo is the `serverInfo` member of InitializeResult.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// NewInitializeResult builds the handshake result this runtime reports.
func NewInitializeResult() InitializeResult {
	return InitializeResult{ServerInfo: ServerInfo{Name: ServerName, Version: ServerVersion}}
}

// SdkUserQuestionRequest is the runtime-to-host request for one SDK-owned
// Session's structured user input.
type SdkUserQuestionRequest struct {
	// RequestID correlates cancellation with this request independently of
	// the JSON-RPC id.
	RequestID string `json:"requestId"`
	// SessionID is the session whose tool or approval is waiting.
	SessionID string `json:"sessionId"`
	// Questions are the original questions, including any plan-review detail
	// and presentation intent.
	Questions []userquestions.AskUserQuestionItem `json:"questions"`
}

// SdkUserQuestionAnswer is the host's answer, one item per original question
// id.
type SdkUserQuestionAnswer = userquestions.AskUserQuestionAnswer

// SdkUserQuestionResult is the host's answer or an explicit user dismissal;
// dismissal never means approval. The zero value is an empty answer, so a
// decoded `{cancelled: true}` is the only way Cancelled becomes true.
type SdkUserQuestionResult struct {
	// Cancelled reports an explicit user dismissal.
	Cancelled bool
	// Answer is the host's answer when Cancelled is false.
	Answer SdkUserQuestionAnswer
}

// MarshalJSON writes the answer object, or `{cancelled: true}`.
func (r SdkUserQuestionResult) MarshalJSON() ([]byte, error) {
	if r.Cancelled {
		return []byte(`{"cancelled":true}`), nil
	}
	return json.Marshal(r.Answer)
}

// UnmarshalJSON reads an answer object or a dismissal.
func (r *SdkUserQuestionResult) UnmarshalJSON(data []byte) error {
	var dismissed struct {
		Cancelled *bool `json:"cancelled"`
	}
	if err := json.Unmarshal(data, &dismissed); err != nil {
		return err
	}
	if dismissed.Cancelled != nil && *dismissed.Cancelled {
		*r = SdkUserQuestionResult{Cancelled: true}
		return nil
	}
	var answer SdkUserQuestionAnswer
	if err := json.Unmarshal(data, &answer); err != nil {
		return err
	}
	*r = SdkUserQuestionResult{Answer: answer}
	return nil
}

// SdkUserQuestionCancelled is the runtime cancellation of a pending host
// question; late answers are ignored.
type SdkUserQuestionCancelled struct {
	// RequestID is the identity from the original question request.
	RequestID string `json:"requestId"`
	// SessionID is the session that stopped waiting.
	SessionID string `json:"sessionId"`
}

// SessionPromptParams are one user turn on one SDK session.
type SessionPromptParams struct {
	// SessionID is the SDK-side session id; an unknown id lazily creates the
	// agent+session pair.
	SessionID string `json:"sessionId"`
	// ContentBlocks are the prompt content blocks, sent verbatim as the user
	// message.
	ContentBlocks []SdkPromptContentBlock `json:"contentBlocks"`
	// TimeZone is the user time zone for this prompt: UTC or IANA
	// Area/Location. Nil: the runtime samples its process zone for this
	// prompt.
	TimeZone *string `json:"timeZone,omitempty"`
}

// MimeType is a declared raster MIME type the attachment store admits.
type MimeType = string

// Admitted raster MIME types.
const (
	MimePNG  MimeType = "image/png"
	MimeJPEG MimeType = "image/jpeg"
	MimeWebP MimeType = "image/webp"
	MimeGIF  MimeType = "image/gif"
)

// SdkEncodedImageBlock is inline raster input admitted into the runtime's
// durable attachment store.
type SdkEncodedImageBlock struct {
	// Type is always "image".
	Type string `json:"type"`
	// Data is the canonical base64-encoded raster bytes.
	Data string `json:"data"`
	// MimeType is the declared raster MIME type, verified during admission.
	MimeType MimeType `json:"mimeType"`
	// Name is the optional display name; never interpreted as a filesystem
	// path.
	Name *string `json:"name,omitempty"`
}

// NewEncodedImageBlock builds an `image` encoded block.
func NewEncodedImageBlock(data string, mimeType MimeType) SdkEncodedImageBlock {
	return SdkEncodedImageBlock{Type: llm.BlockImage, Data: data, MimeType: mimeType}
}

// SdkPromptContentBlock is SDK prompt input: an ordinary durable block, or an
// inline image awaiting admission. DSH's union is
// `ContentBlock | SdkEncodedImageBlock`; Encoded is non-nil exactly for the
// latter.
type SdkPromptContentBlock struct {
	// Block is the ordinary durable content block; meaningful while Encoded
	// is nil.
	Block llm.ContentBlock
	// Encoded is the inline image awaiting admission into the attachment
	// store.
	Encoded *SdkEncodedImageBlock
}

// NewPromptContentBlock wraps a durable content block.
func NewPromptContentBlock(block llm.ContentBlock) SdkPromptContentBlock {
	return SdkPromptContentBlock{Block: block}
}

// NewPromptContentBlockImage wraps an inline encoded image awaiting admission.
func NewPromptContentBlockImage(image SdkEncodedImageBlock) SdkPromptContentBlock {
	return SdkPromptContentBlock{Encoded: &image}
}

// MarshalJSON writes the durable block, or the encoded image block.
func (b SdkPromptContentBlock) MarshalJSON() ([]byte, error) {
	if b.Encoded != nil {
		return json.Marshal(b.Encoded)
	}
	return json.Marshal(b.Block)
}

// UnmarshalJSON reads a durable block, or an `image` block that carries
// inline `data` (DSH's `block.type === 'image' && 'data' in block`).
func (b *SdkPromptContentBlock) UnmarshalJSON(data []byte) error {
	var typeOnly struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &typeOnly); err != nil {
		return err
	}
	if typeOnly.Type == llm.BlockImage && len(typeOnly.Data) > 0 {
		var encoded SdkEncodedImageBlock
		if err := json.Unmarshal(data, &encoded); err != nil {
			return err
		}
		*b = SdkPromptContentBlock{Encoded: &encoded}
		return nil
	}
	var block llm.ContentBlock
	if err := json.Unmarshal(data, &block); err != nil {
		return err
	}
	*b = SdkPromptContentBlock{Block: block}
	return nil
}

// SessionPromptResult is the durable enqueue receipt for one prompt.
type SessionPromptResult struct {
	// MessageID is the identity of the queued user message.
	MessageID string `json:"messageId"`
}

// Query kinds of SessionQueryResult.
const (
	// QueryKindPrompt is an enqueue receipt.
	QueryKindPrompt = "prompt"
	// QueryKindCommand is a settled native command.
	QueryKindCommand = "command"
)

// SessionQueryParams is the content submitted through the SDK's
// ordinary-input and slash-command entry.
type SessionQueryParams struct {
	// SessionID is the SDK-owned Session identity; an unknown id creates its
	// Agent.
	SessionID session.SessionID `json:"sessionId"`
	// ContentBlocks are the ordered prompt blocks; a native command occupies
	// its only text block and may accompany encoded images.
	ContentBlocks []SdkPromptContentBlock `json:"contentBlocks"`
	// TimeZone is the user time zone for this prompt.
	TimeZone *string `json:"timeZone,omitempty"`
}

// SessionQueryResult is a prompt's enqueue receipt or a settled native
// command; neither means all Session work ended. Kind is QueryKindPrompt (with
// MessageID) or QueryKindCommand (with Execution).
type SessionQueryResult struct {
	Kind      string                     `json:"kind"`
	MessageID string                     `json:"messageId,omitempty"`
	Execution *commands.CommandExecution `json:"execution,omitempty"`
}

// NewPromptQueryResult builds the prompt receipt variant.
func NewPromptQueryResult(receipt SessionPromptResult) SessionQueryResult {
	return SessionQueryResult{Kind: QueryKindPrompt, MessageID: receipt.MessageID}
}

// NewCommandQueryResult builds the native command variant.
func NewCommandQueryResult(execution commands.CommandExecution) SessionQueryResult {
	return SessionQueryResult{Kind: QueryKindCommand, Execution: &execution}
}

// SessionResumeParams restores a persisted session without enqueueing a
// prompt.
type SessionResumeParams struct {
	// SessionID is the persisted session identity; missing or already owned
	// sessions are rejected.
	SessionID string `json:"sessionId"`
	// PermissionMode is the configured permission preset to persist before
	// execution; nil retains saved permissions.
	PermissionMode *string `json:"permissionMode,omitempty"`
}

// SessionWaitParams waits for an existing SDK session and its managed
// descendants to finish.
type SessionWaitParams struct {
	// SessionID is an SDK-owned session id; waiting never creates a session.
	SessionID string `json:"sessionId"`
}

// SessionWorkingDirectoryParams requests a session's effective working
// directory; an unknown id creates the Session.
type SessionWorkingDirectoryParams struct {
	// SessionID is the SDK-side Session identity.
	SessionID string `json:"sessionId"`
}

// SessionWorkingDirectorySetParams changes one Session's effective directory
// without changing its origin.
type SessionWorkingDirectorySetParams struct {
	// SessionID is the SDK-side Session identity.
	SessionID string `json:"sessionId"`
	// Path is the directory to enter; relative paths resolve against the
	// Session's current directory.
	Path string `json:"path"`
}

// SessionWorkingDirectoryResult is the validated effective directory after a
// read, change, or missing-directory recovery.
type SessionWorkingDirectoryResult struct {
	// CWD is the absolute directory used by future independent operations and
	// new processes.
	CWD string `json:"cwd"`
}

// SdkRunStatus is the deployment-mapped SDK outcome: `ok` for an accepted
// result, `error` otherwise.
type SdkRunStatus = string

// Run statuses.
const (
	RunStatusOK    SdkRunStatus = "ok"
	RunStatusError SdkRunStatus = "error"
)

// SessionEventNotification is the `session.event` payload: one session-log
// event, streamed as it is recorded.
type SessionEventNotification struct {
	// SessionID is the session the event belongs to (every session in the
	// runtime, not only SDK-created ones).
	SessionID string `json:"sessionId"`
	// Event is the full session-log event envelope.
	Event session.SessionEvent `json:"event"`
}

// Session statuses reported by `session.status`.
const (
	SessionStatusIdle    = "idle"
	SessionStatusRunning = "running"
)

// SessionStatusNotification is the whole-agent lifecycle state for one
// session.
type SessionStatusNotification struct {
	// SessionID is the session whose live agent changed status.
	SessionID string `json:"sessionId"`
	// Status is the whole-agent state after the transition.
	Status string `json:"status"`
}

// SubagentStartedNotification is the `subagent.started` payload: an
// in-runtime child session was created.
type SubagentStartedNotification struct {
	// ParentSessionID is the delegating session.
	ParentSessionID string `json:"parentSessionId"`
	// ChildSessionID is the new child session.
	ChildSessionID string `json:"childSessionId"`
}

// SubagentFinishedNotification is the `subagent.finished` payload: an
// in-process subagent run ended (remote runs are not reported).
type SubagentFinishedNotification struct {
	// Provider is the subagent provider name that ran the child.
	Provider string `json:"provider"`
	// AgentID is the child agent's id (equals ChildSessionID for local runs).
	AgentID string `json:"agentId"`
	// ParentSessionID is the delegating session.
	ParentSessionID string `json:"parentSessionId"`
	// ChildSessionID is the child session.
	ChildSessionID string `json:"childSessionId"`
	// Status is the deployment-mapped run outcome.
	Status SdkRunStatus `json:"status"`
	// StopReason is the provider-reported stop reason.
	StopReason subagent.StopReason `json:"stopReason"`
	// LastAssistantMessage is the child's selected assistant output; nil =
	// absent (DSH omits the member rather than sending an empty array).
	LastAssistantMessage []llm.ContentBlock `json:"lastAssistantMessage,omitempty"`
}

// SessionQueryCompletedNotification is the `session.query.completed` payload:
// completion of a command query, including model activity and automatic goal
// rounds it starts.
type SessionQueryCompletedNotification struct {
	SessionID     session.SessionID  `json:"sessionId"`
	CommandID     commands.CommandId `json:"commandId"`
	FinalResponse string             `json:"finalResponse"`
	FinishReason  string             `json:"finishReason"`
}

// ApprovalRequestParams is one internal approval projected to the SDK client
// without live runtime objects.
type ApprovalRequestParams struct {
	// SessionID is the session owning the operation, including an in-process
	// SDK descendant.
	SessionID string `json:"sessionId"`
	// ToolName is the tool whose operation needs approval.
	ToolName string `json:"toolName"`
	// CallID is the exact tool call, when the asker supplied one.
	CallID *string `json:"callId,omitempty"`
	// Reason is the asker-supplied explanation, when available.
	Reason *string `json:"reason,omitempty"`
}

// Approval outcomes of ApprovalRequestResult.
const (
	// ApprovalAllowedOnce permits the operation once; grants never persist.
	ApprovalAllowedOnce = "allowed-once"
	// ApprovalRejected denies the operation.
	ApprovalRejected = "rejected"
	// ApprovalCancelled abandons the question.
	ApprovalCancelled = "cancelled"
)

// ApprovalRequestResult is one one-shot client decision; grants never persist
// beyond this operation.
type ApprovalRequestResult struct {
	// Outcome is ApprovalAllowedOnce, ApprovalRejected, or ApprovalCancelled.
	Outcome string `json:"outcome"`
}

// JSON-RPC method names.
const (
	// MethodInitialize is the process-wide handshake.
	MethodInitialize = "initialize"
	// MethodSessionPrompt queues one identified prompt turn.
	MethodSessionPrompt = "session/prompt"
	// MethodSessionQuery dispatches text as Desktop-style input.
	MethodSessionQuery = "session/query"
	// MethodSessionResume restores a persisted session.
	MethodSessionResume = "session/resume"
	// MethodSessionWait waits for an existing SDK session to finish.
	MethodSessionWait = "session/wait"
	// MethodSessionWorkingDirectoryGet reads a Session's effective directory.
	MethodSessionWorkingDirectoryGet = "session/working-directory/get"
	// MethodSessionWorkingDirectorySet changes a Session's effective directory.
	MethodSessionWorkingDirectorySet = "session/working-directory/set"
	// MethodShutdown disposes the server-owned runtime state.
	MethodShutdown = "shutdown"
	// MethodApprovalRequest is the server-to-client approval request.
	MethodApprovalRequest = "approval/request"
	// MethodUserQuestionAsk is the runtime-to-host structured user-input
	// request.
	MethodUserQuestionAsk = "user-question/ask"
)

// Server-to-client notification method names.
const (
	// NotificationUserQuestionCancelled cancels a pending host question.
	NotificationUserQuestionCancelled = "user-question.cancelled"
	// NotificationSessionEvent streams one session-log event.
	NotificationSessionEvent = "session.event"
	// NotificationSessionStatus reports whole-agent lifecycle state.
	NotificationSessionStatus = "session.status"
	// NotificationSessionQueryCompleted completes a command query.
	NotificationSessionQueryCompleted = "session.query.completed"
	// NotificationSubagentStarted reports an in-runtime child session.
	NotificationSubagentStarted = "subagent.started"
	// NotificationSubagentFinished reports an in-process subagent run end.
	NotificationSubagentFinished = "subagent.finished"
)

// RequestMethods lists the client-to-server request methods (DSH
// HarnessSdkRequestMap keys, declaration order).
var RequestMethods = []string{
	MethodInitialize,
	MethodSessionPrompt,
	MethodSessionQuery,
	MethodSessionResume,
	MethodSessionWait,
	MethodSessionWorkingDirectoryGet,
	MethodSessionWorkingDirectorySet,
	MethodShutdown,
}

// NotificationMethods lists the server-to-client notification methods (DSH
// HarnessSdkNotificationMap keys, declaration order).
var NotificationMethods = []string{
	NotificationUserQuestionCancelled,
	NotificationSessionEvent,
	NotificationSessionStatus,
	NotificationSessionQueryCompleted,
	NotificationSubagentStarted,
	NotificationSubagentFinished,
}

// HostRequestMethods lists the runtime-to-host request methods (DSH
// HarnessSdkHostRequestMap keys, declaration order).
var HostRequestMethods = []string{MethodUserQuestionAsk}

// ClientRequestMethods lists the requests the server sends after the client
// explicitly enables them (DSH HarnessSdkClientRequestMap keys).
var ClientRequestMethods = []string{MethodApprovalRequest}

// UnknownMethodError is the DSH text for an unrecognized request method.
func UnknownMethodError(method string) error {
	return fmt.Errorf("unknown DeepSeek Harness SDK runtime method: %s", method)
}
