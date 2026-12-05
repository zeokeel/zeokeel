// Port of DSH packages/api/terminal-controller/src/agent.ts.
//
// Agent access to Session terminals: control checks, typed failures and the
// agent's terminal handle.

package terminalcontroller

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// AgentTerminalErrorCode is why an agent operation on a terminal was refused:
// 'user-control' | 'not-running' | 'unavailable'.
type AgentTerminalErrorCode = string

// AgentTerminalError codes.
const (
	AgentTerminalUserControl AgentTerminalErrorCode = "user-control"
	AgentTerminalNotRunning  AgentTerminalErrorCode = "not-running"
	AgentTerminalUnavailable AgentTerminalErrorCode = "unavailable"
)

// AgentTerminalError is a refused agent terminal operation; the terminal and
// its other attachments are unchanged.
type AgentTerminalError struct {
	// Code is the machine-routable refusal reason.
	Code AgentTerminalErrorCode
	// Message is the English description for logs and model-facing errors.
	Message string
}

// Error implements error.
func (e *AgentTerminalError) Error() string { return e.Message }

// ErrorName is the JS `error.name`.
func (e *AgentTerminalError) ErrorName() string { return "AgentTerminalError" }

// NewAgentTerminalError builds an AgentTerminalError.
func NewAgentTerminalError(code AgentTerminalErrorCode, message string) *AgentTerminalError {
	return &AgentTerminalError{Code: code, Message: message}
}

// AgentTerminalRequest is the launch parameters for an agent terminal; the
// caller resolves policy and directory.
type AgentTerminalRequest struct {
	// Title is a tab title of 1–120 characters; surrounding whitespace is removed.
	Title string
	// Cwd is the absolute initial directory; "" uses the Session working directory.
	Cwd  string
	Cols int
	Rows int
	// Policy is resolved from the Session sandbox policy; confined modes wrap the shell.
	Policy sandbox.SandboxExecutionPolicy
	// PreferredShells are executable names tried in order among discovered
	// shells before the environment default.
	PreferredShells []string
	// Env is added to the shell environment; the controller's
	// `DSH_SESSION_ID`, and `HISTFILE` in confined POSIX shells, take precedence.
	Env map[string]string
}

// AgentTerminal is the agent's capability over one terminal it opened.
// Input, signals and closing require Agent control; reads continue after the
// person takes over.
type AgentTerminal interface {
	// ID is the Host identity of the sidebar terminal.
	ID() WebTerminalID
	// Pid is the top-level process id.
	Pid() int
	// Info is the current metadata, including control and process state.
	Info() WebTerminalInfo
	// Revision advances after applied output and published state changes.
	Revision() int64
	// Changed waits until output or state changes after a known revision
	// and returns the current revision.
	Changed(signal context.Context, after int64) (int64, error)
	// Write writes input in order with the person's input and output.
	Write(data string) error
	// Drain waits until output received before the call is applied.
	Drain()
	// Read renders a newest-relative page of the screen as applied so far.
	Read(request TerminalScreenRequest) (TerminalScreenPage, error)
	// Mark marks the start of the cursor's logical line on the screen.
	Mark() (TerminalScreenMark, error)
	// InspectForeground inspects the foreground process group (nil when unknown).
	InspectForeground() (*subprocess.TerminalForeground, error)
	// Signal signals the foreground process group and returns it.
	Signal(signal subprocess.TerminalSignal) (int, error)
	// Close terminates the terminal and removes its tab while the agent
	// controls it. Control is checked once when the call starts.
	Close() error
}

// agentTerminalHandle is the controller's AgentTerminal over one committed
// Session terminal.
type agentTerminalHandle struct {
	terminal      *BrowserTerminal
	closeTerminal func() error
}

func (h *agentTerminalHandle) ID() WebTerminalID     { return h.terminal.Info().ID }
func (h *agentTerminalHandle) Pid() int              { return h.terminal.Pid() }
func (h *agentTerminalHandle) Info() WebTerminalInfo { return h.terminal.Info() }
func (h *agentTerminalHandle) Revision() int64       { return h.terminal.Revision() }
func (h *agentTerminalHandle) Changed(signal context.Context, after int64) (int64, error) {
	return h.terminal.Changed(signal, after)
}
func (h *agentTerminalHandle) Write(data string) error { return h.terminal.AgentWrite(data) }
func (h *agentTerminalHandle) Drain()                  { h.terminal.Drain() }
func (h *agentTerminalHandle) Read(request TerminalScreenRequest) (TerminalScreenPage, error) {
	return h.terminal.ReadScreen(request)
}
func (h *agentTerminalHandle) Mark() (TerminalScreenMark, error) { return h.terminal.MarkScreen() }
func (h *agentTerminalHandle) InspectForeground() (*subprocess.TerminalForeground, error) {
	return h.terminal.InspectForeground()
}
func (h *agentTerminalHandle) Signal(signal subprocess.TerminalSignal) (int, error) {
	return h.terminal.AgentSignal(signal)
}
func (h *agentTerminalHandle) Close() error {
	if h.terminal.Info().Control != "agent" {
		return NewAgentTerminalError(AgentTerminalUserControl, "The user has taken over this terminal")
	}
	return h.closeTerminal()
}
