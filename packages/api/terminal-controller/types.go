// Port of DSH packages/api/terminal-controller/src/types.ts.
//
// Browser terminal identities, metadata and screen-stream frames.

package terminalcontroller

import (
	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// WebTerminalID is a terminal identity scoped to one Session and one Host lifetime.
type WebTerminalID = string

// RemoteError codes of this package.
const (
	// CodeUnavailable: the terminal identity is missing or has begun process cleanup.
	CodeUnavailable = "terminal/unavailable"
	// CodeControlUnavailable: input or resize was refused (details.reason
	// 'read-only' | 'not-running') without invalidating the output attachment.
	CodeControlUnavailable = "terminal/control-unavailable"
	// CodeLimitReached: retained screens and pending allocations consume the
	// Session's terminal quota (details.limit).
	CodeLimitReached = "terminal/limit-reached"
)

// TerminalRetentionFrame acknowledges one physical window hold.
type TerminalRetentionFrame struct {
	Type string `json:"type"`
}

// TerminalShell is an executable shell verified in the execution environment.
type TerminalShell struct {
	Path string   `json:"path"`
	Args []string `json:"args"`
	Name string   `json:"name"`
}

// TerminalEnvironment is the current Session directory and terminal limits.
type TerminalEnvironment struct {
	Cwd              string `json:"cwd"`
	MaxInputBytes    int64  `json:"maxInputBytes"`
	MaxBufferedBytes int64  `json:"maxBufferedBytes"`
	MaxCols          int    `json:"maxCols"`
	MaxRows          int    `json:"maxRows"`
	Scrollback       int    `json:"scrollback"`
}

// WebTerminalInfo is Host-owned terminal state (field order as DSH).
type WebTerminalInfo struct {
	ID    WebTerminalID `json:"id"`
	Title string        `json:"title"`
	Shell TerminalShell `json:"shell"`
	// Cwd is the initial working directory.
	Cwd  string `json:"cwd"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	// State is 'running' | 'exited' | 'failed'.
	State    string  `json:"state"`
	ExitCode *int    `json:"exitCode"`
	Error    *string `json:"error,omitempty"`
	// Origin is the party that created the terminal ('user' | 'agent').
	Origin string `json:"origin"`
	// Control is the input owner.
	Control string `json:"control"`
	// SandboxMode is set for agent terminals only.
	SandboxMode string `json:"sandboxMode,omitempty"`
}

// TerminalCreateRequest is idempotent for an open identity.
type TerminalCreateRequest struct {
	ShellPath *string       `json:"shellPath,omitempty"`
	ID        WebTerminalID `json:"id"`
	Cols      float64       `json:"cols"`
	Rows      float64       `json:"rows"`
}

// TerminalInput is one uplink command: `write` (Data, Typed) or `resize`
// (Cols, Rows), numbered consecutively from one per attachment.
type TerminalInput struct {
	Type     string  `json:"type"`
	Sequence float64 `json:"sequence"`
	Data     string  `json:"data,omitempty"`
	Typed    *bool   `json:"typed,omitempty"`
	Cols     float64 `json:"cols,omitempty"`
	Rows     float64 `json:"rows,omitempty"`
}

// TerminalFrame is one attachment frame: SnapshotFrame, OutputFrame,
// StateFrame or AckFrame.
type TerminalFrame interface{ isTerminalFrame() }

// SnapshotFrame begins every attachment with a complete bounded screen.
type SnapshotFrame struct {
	Type        string                      `json:"type"`
	Sequence    int64                       `json:"sequence"`
	Screen      string                      `json:"screen"`
	Info        WebTerminalInfo             `json:"info"`
	Writable    bool                        `json:"writable"`
	InputWindow *gateway.RemoteUplinkWindow `json:"inputWindow,omitempty"`
}

// OutputFrame is ordered terminal output.
type OutputFrame struct {
	Type     string `json:"type"`
	Sequence int64  `json:"sequence"`
	Data     string `json:"data"`
}

// StateFrame publishes metadata and this attachment's writability.
type StateFrame struct {
	Type     string          `json:"type"`
	Info     WebTerminalInfo `json:"info"`
	Writable bool            `json:"writable"`
}

// AckFrame acknowledges one input command; Refusal is 'read-only' | 'not-running'.
type AckFrame struct {
	Type     string `json:"type"`
	Sequence int64  `json:"sequence"`
	Refusal  string `json:"refusal,omitempty"`
}

func (SnapshotFrame) isTerminalFrame() {}
func (OutputFrame) isTerminalFrame()   {}
func (StateFrame) isTerminalFrame()    {}
func (AckFrame) isTerminalFrame()      {}
