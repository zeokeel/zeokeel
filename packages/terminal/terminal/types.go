// Port of DSH packages/terminal/terminal/src/types.ts.
//
// Types shared by PTY backends, the owner-scoped registry, and tool
// consumers.

package terminal

import (
	"context"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// TerminalSessionID is the opaque identity minted by TerminalSessionService
// for one live PTY session.
type TerminalSessionID = string

// TerminalWaitReason is why one interactive send returned control.
type TerminalWaitReason = string

// Wait reasons.
const (
	WaitStdinRead    TerminalWaitReason = "stdin_read"
	WaitInferredIdle TerminalWaitReason = "inferred_idle"
	WaitTimeout      TerminalWaitReason = "timeout"
	WaitSessionExit  TerminalWaitReason = "session_exit"
)

// TerminalSignal is a signal the model-facing PTY surface permits for
// foreground process groups (member-identical to subprocess.TerminalSignal).
type TerminalSignal = string

// TerminalSessionStatus is the top-level PTY process status: Kind `running`,
// or `exited` with ExitCode and Signal (nil = JS null).
type TerminalSessionStatus struct {
	Kind     string  `json:"kind"`
	ExitCode *int    `json:"exitCode,omitempty"`
	Signal   *string `json:"signal,omitempty"`
}

// Running is the `{ kind: 'running' }` status.
var Running = TerminalSessionStatus{Kind: "running"}

// TerminalSpawnRequest creates one owner-scoped PTY session.
type TerminalSpawnRequest struct {
	// Type is the registered backend type.
	Type string
	// Name is an optional owner-local display name (nil = none).
	Name *string
	// Cwd is an optional initial working directory (nil = none).
	Cwd *string
}

// TerminalBackendSpawnSpec is the fully identified request handed from the
// registry to a backend.
type TerminalBackendSpawnSpec struct {
	TerminalSpawnRequest
	// SessionID is the registry-minted session identity.
	SessionID TerminalSessionID
	// Owner is the exact live owner for authority-aware backend setup.
	Owner coreagent.Agent
	// Signal cancels unpublished backend setup.
	Signal context.Context
}

// TerminalSendRequest is the input for one line-oriented interaction.
type TerminalSendRequest struct {
	// Text is UTF-8 text to write.
	Text string
	// Submit writes the backend's Enter sequence after Text.
	Submit bool
	// Signal cancels the wait; backends also interrupt the foreground command.
	Signal context.Context
}

// TerminalSendRead is incremental output consumed from one live send.
type TerminalSendRead struct {
	Delta     string `json:"delta"`
	Truncated bool   `json:"truncated"`
}

// TerminalSendResult is the settled result for one send.
type TerminalSendResult struct {
	Viewport      string                `json:"viewport"`
	WaitReason    TerminalWaitReason    `json:"waitReason"`
	SessionStatus TerminalSessionStatus `json:"sessionStatus"`
	Truncated     bool                  `json:"truncated"`
}

// TerminalSendOperation is a live backend-owned send; exactly one may be
// active per PTY session.
type TerminalSendOperation interface {
	// Done blocks until readiness, timeout, cancellation, or process exit.
	Done() (TerminalSendResult, error)
	// ReadOutput consumes output produced since the prior call.
	ReadOutput() TerminalSendRead
	// Cancel requests SIGINT; returns false after the operation settled.
	Cancel() bool
}

// TerminalReadRequest requests one backward scrollback page (nil = backend
// default).
type TerminalReadRequest struct {
	Offset *int
	Count  *int
}

// TerminalReadResult is one bounded scrollback page.
type TerminalReadResult struct {
	Text       string `json:"text"`
	TotalLines int    `json:"totalLines"`
	LineBegin  int    `json:"lineBegin"`
	LineEnd    int    `json:"lineEnd"`
	Truncated  bool   `json:"truncated"`
}

// TerminalSignalResult is the result of delivering a signal to a verified
// foreground process group.
type TerminalSignalResult struct {
	Delivered  bool `json:"delivered"`
	TargetPgid int  `json:"targetPgid"`
}

// TerminalSessionSnapshot is an owner-visible summary of one published PTY
// session.
type TerminalSessionSnapshot struct {
	SessionID TerminalSessionID     `json:"sessionId"`
	Name      *string               `json:"name,omitempty"`
	Type      string                `json:"type"`
	Pid       *int                  `json:"pid,omitempty"`
	Status    TerminalSessionStatus `json:"status"`
}

// TerminalSpawnResult is the successful publication returned by Spawn.
type TerminalSpawnResult struct {
	TerminalSessionSnapshot
	// Motd is the initial bounded output captured before publication.
	Motd string `json:"motd"`
}

// TerminalBackendSession is a backend-owned live session.
type TerminalBackendSession interface {
	// Motd is the initial bounded terminal output.
	Motd() string
	// Pid is the top-level process id when one exists.
	Pid() *int
	// StartSend starts one exclusive send operation.
	StartSend(request TerminalSendRequest) (TerminalSendOperation, error)
	// Read reads one bounded page from retained scrollback.
	Read(request TerminalReadRequest) TerminalReadResult
	// Signal signals the verified foreground process group.
	Signal(signal TerminalSignal) (TerminalSignalResult, error)
	// Status observes top-level process status.
	Status() TerminalSessionStatus
	// Close idempotently closes the owned process tree and awaits quiescence.
	Close(reason string) error
}

// TerminalBackendSessionReadChecker is implemented by backend sessions whose
// reads can fail (DSH `read` throws, e.g. on an invalid page position or a
// released screen). Go-only: TerminalBackendSession.Read has no error, so the
// registry prefers ReadChecked when a session provides it.
type TerminalBackendSessionReadChecker interface {
	ReadChecked(request TerminalReadRequest) (TerminalReadResult, error)
}

// TerminalBackend is a replaceable provider for one PTY session type.
type TerminalBackend interface {
	// Type is the stable type selected by TerminalSpawnRequest.Type.
	Type() string
	// Spawn creates an unpublished session or fails after cleaning partial
	// resources; cleanup failure uses TerminalBackendCleanupError.
	Spawn(spec TerminalBackendSpawnSpec) (TerminalBackendSession, error)
}
