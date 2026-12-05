// Port of DSH packages/sdk/client/src/types.ts.
//
// Types for the TypeScript SDK client: launch options, notification shapes, and
// owned activity results.

package sdkclient

import (
	"context"
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// Notification is one server-to-client notification as received off the wire.
type Notification struct {
	// Method is the JSON-RPC notification method name.
	Method string
	// Params is the raw params object; see protocol's notification map for the
	// shapes per method.
	Params json.RawMessage
}

// NotificationFilter decides whether a subscription receives a notification.
type NotificationFilter func(notification Notification) bool

// OnUserQuestion answers or dismisses runtime questions. ctx is cancelled when
// the runtime cancels the question, so host work can be released.
type OnUserQuestion func(ctx context.Context, request protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error)

// Options are the launch and timeout options for Client (DSH
// HarnessClientOptions).
type Options struct {
	// OnUserQuestion answers or dismisses runtime questions.
	OnUserQuestion OnUserQuestion
	// DshBin is the absolute or caller-relative runtime executable; "" resolves
	// this build's own executable.
	DshBin string
	// Profile is the named profile serving the SDK protocol (default `sdk`).
	Profile string
	// Patches are ordered per-launch profile patches; relative paths resolve
	// before spawn.
	Patches []string
	// DshHome is the explicit Harness home for this child; relative paths
	// resolve before spawn (exported as ZEOKEEL_HOME, see PARITY deviation 2).
	DshHome string
	// ProcessCwd is the working directory for the runtime process itself.
	ProcessCwd string
	// Env is the complete child environment, read at Start. Nil reads this
	// process's environment at that time.
	Env []string
	// InitializeTimeoutMs bounds the initial profile handshake (default 10000).
	InitializeTimeoutMs int
	// RequestTimeoutMs is the per-request timeout; 0 waits indefinitely.
	RequestTimeoutMs int
	// ShutdownTimeoutMs bounds the protocol `shutdown` exchange inside Close
	// (default 1000).
	ShutdownTimeoutMs int
	// DisposeEOFGraceMs is the grace for the runtime's stdin-EOF quiesce during
	// Close (default 6000).
	DisposeEOFGraceMs int
	// DisposeGraceMs is the termination confirmation window after
	// SIGTERM/SIGKILL during Close (default 3000).
	DisposeGraceMs int
}

// HarnessOptions are the options for the high-level Harness wrapper (DSH
// DeepSeekHarnessOptions).
type HarnessOptions struct {
	// Cwd is the workspace cwd recorded on every SDK-created session (default:
	// the process cwd).
	Cwd string
	// Provider is the provider route for SDK-created agents (default
	// `deepseek-official`).
	Provider string
	// Model is the model for SDK-created agents (default `deepseek-v4-flash`).
	Model string
	// ReasoningEffort is the adapter-owned reasoning effort for the selected
	// route ("" = absent).
	ReasoningEffort llm.ReasoningEffortID
	// MaxTokens is the maximum output tokens for each conversation-model
	// request (nil = absent).
	MaxTokens *int
	// ApprovalRequests enables server approval requests.
	ApprovalRequests *bool
	// Options are the underlying client launch and timeout options.
	Options
}

// RunOptions optionally narrow a single run.
type RunOptions struct {
	// SessionID runs on an existing session; "" mints a fresh session.
	SessionID string
	// TimeZone is the user time zone for a prompt: UTC or IANA Area/Location.
	// "" samples the runtime's process zone. Native commands record none.
	TimeZone string
	// OnNotification observes the input's Session-tree activity in wire order
	// until completion.
	OnNotification func(notification Notification)
}

// RunResult is the result of one SDK input, including the model activity or
// native operation it owns.
type RunResult struct {
	// SessionID is the session the activity ran on.
	SessionID string
	// FinalResponse is the final assistant text (empty when absent), native
	// state-only result text, or a failure diagnostic.
	FinalResponse string
	// FinishReason is the model turn ending or native operation outcome; nil
	// when no terminal reason was recorded.
	FinishReason *string
	// Events are every `session.event` payload for the root session, in wire
	// order.
	Events []session.SessionEvent
	// Notifications are every notification for the root session and discovered
	// descendants, in wire order.
	Notifications []Notification
}
