// Port of DSH packages/experimental/terminal-panel/src/session.ts.
//
// One sidebar terminal behind the terminal registry: sends, screen reads,
// signals and release to the person.

package terminalpanel

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
)

// TAKEN_OVER is the refusal the model receives once the person has typed
// into an Agent terminal.
const TAKEN_OVER = "The user has taken over this terminal; read it with terminal_read or open a new terminal."

// POLICY_CHANGED is the refusal the model receives once the Session's
// sandbox policy differs from the one the terminal launched under.
const POLICY_CHANGED = "The session sandbox settings changed after this terminal opened, so it no longer accepts input; open a new terminal with terminal_open. You can still read, signal or close this one."

// defaultReadLines is the number of lines `terminal_read` returns when the
// model names no count, as its schema states.
const defaultReadLines = 500

// PanelTerminal is the Agent terminal capabilities a session uses (DSH
// `Pick<AgentTerminal, ...>`); terminalcontroller.AgentTerminal satisfies it.
type PanelTerminal interface {
	Pid() int
	Info() terminalcontroller.WebTerminalInfo
	Revision() int64
	Changed(signal context.Context, after int64) (int64, error)
	Drain()
	Write(data string) error
	Read(request terminalcontroller.TerminalScreenRequest) (terminalcontroller.TerminalScreenPage, error)
	Mark() (terminalcontroller.TerminalScreenMark, error)
	InspectForeground() (*subprocess.TerminalForeground, error)
	Signal(signal subprocess.TerminalSignal) (int, error)
	Close() error
}

// PanelSendOptions are the thresholds that decide when a send returns, and
// the byte bound of returned text.
type PanelSendOptions struct {
	PromptSilenceMs int64
	ProbeIntervalMs int64
	IdleSilenceMs   int64
	TimeoutMs       int64
	MaxReadBytes    int
}

// sendOptions projects the plugin configuration onto the send thresholds.
func sendOptions(config Config) PanelSendOptions {
	return PanelSendOptions{
		PromptSilenceMs: config.PromptSilenceMs, ProbeIntervalMs: config.ProbeIntervalMs,
		IdleSilenceMs: config.IdleSilenceMs, TimeoutMs: config.TimeoutMs, MaxReadBytes: config.MaxReadBytes,
	}
}

// PanelTerminalPolicy is the sandbox policy an Agent terminal launched under
// and the policy its Session resolves now.
type PanelTerminalPolicy struct {
	Launched sandbox.SandboxExecutionPolicy
	Current  func() (sandbox.SandboxExecutionPolicy, error)
}

// SamePolicy reports whether two resolved policies confine commands the same
// way: mode, workspace root and extra writable roots match.
func SamePolicy(left, right sandbox.SandboxExecutionPolicy) bool {
	roots := func(policy sandbox.SandboxExecutionPolicy) string {
		sorted := slices.Clone(policy.AdditionalWritableRoots)
		slices.Sort(sorted)
		return strings.Join(sorted, "\x00")
	}
	return left.Mode == right.Mode && left.WorkspaceRoot == right.WorkspaceRoot && roots(left) == roots(right)
}

// renderedLines is one mark rendering.
type renderedLines struct {
	lines     []string
	truncated bool
}

// stopwatch is the monotonic clock used for every silence and deadline
// comparison (DSH `now()` = `performance.now()`), read in milliseconds since
// the stopwatch started.
type stopwatch struct{ origin time.Time }

func startStopwatch() stopwatch { return stopwatch{origin: time.Now()} }

// now reads the elapsed milliseconds; time.Since uses the monotonic clock.
func (s stopwatch) now() float64 {
	return float64(time.Since(s.origin)) / float64(time.Millisecond)
}

// takenOverError is the model-facing explanation of a takeover, keeping the
// controller's refusal as its cause.
type takenOverError struct{ cause error }

func (e *takenOverError) Error() string { return TAKEN_OVER }
func (e *takenOverError) Unwrap() error { return e.cause }

// ModelError translates the controller's takeover refusal into the
// model-facing explanation; other errors pass through unchanged.
func ModelError(err error) error {
	if isAgentTerminalError(err, terminalcontroller.AgentTerminalUserControl) {
		return &takenOverError{cause: err}
	}
	return err
}

// isAgentTerminalError reports whether err is an AgentTerminalError with code.
func isAgentTerminalError(err error, code terminalcontroller.AgentTerminalErrorCode) bool {
	var refused *terminalcontroller.AgentTerminalError
	return errors.As(err, &refused) && refused.Code == code
}

// StatusOf projects controller process state onto the registry's session
// status: running, or exited with the shell's exit code when one exists.
func StatusOf(info terminalcontroller.WebTerminalInfo) terminal.TerminalSessionStatus {
	if info.State == "running" {
		return terminal.Running
	}
	var exitCode *int
	if info.ExitCode != nil {
		code := *info.ExitCode
		exitCode = &code
	}
	return terminal.TerminalSessionStatus{Kind: "exited", ExitCode: exitCode}
}

// inspect inspects the foreground process group, treating an inspection
// failure as unknown (nil).
func inspect(t PanelTerminal) *subprocess.TerminalForeground {
	foreground, err := t.InspectForeground()
	if err != nil {
		// An unobservable foreground leaves silence as the only readiness evidence.
		return nil
	}
	return foreground
}

// WaitsForInput reports whether the shell is back at its prompt or the
// foreground program waits for terminal input.
func WaitsForInput(t PanelTerminal, foreground *subprocess.TerminalForeground) bool {
	return foreground != nil && (foreground.ProcessGroupID == t.Pid() || foreground.InputWaiting)
}

// ChangedWithin waits for a revision after revision, a delay, or stop,
// whichever comes first, and reports whether the terminal changed.
func ChangedWithin(t PanelTerminal, revision int64, delayMs float64, stop context.Context) (bool, error) {
	if t.Revision() > revision {
		return true, nil
	}
	wait, end := context.WithCancel(context.Background())
	defer end()
	timer := time.AfterFunc(time.Duration(math.Max(0, delayMs)*float64(time.Millisecond)), end)
	defer timer.Stop()
	if stop != nil {
		defer context.AfterFunc(stop, end)()
	}
	if _, err := t.Changed(wait, revision); err != nil {
		if wait.Err() != nil {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// NewestBytes keeps the newest UTF-8 bytes of text without splitting a code
// point and reports whether anything was dropped.
func NewestBytes(text string, maxBytes int) (string, bool) {
	retainer, err := outputretention.NewTextRetainer(outputretention.TextRetentionStrategy{Kind: outputretention.TextTail, MaxBytes: max(maxBytes, 0)})
	if err != nil {
		return "", text != ""
	}
	retainer.PushString(text)
	retained := retainer.Finish()
	return retained.Text, retained.Truncated
}

// outputReader is a send's output, rendered from a screen mark that moves
// past the lines already read. A nil mark (a re-mark after the screen was
// released) renders nothing.
type outputReader struct {
	terminal PanelTerminal
	mark     terminalcontroller.TerminalScreenMark
	maxBytes int
}

// consume takes the complete lines written since the previous read; the last
// line may still change and is read next time.
func (r *outputReader) consume() (terminal.TerminalSendRead, error) {
	rendered, err := r.render()
	if err != nil {
		return terminal.TerminalSendRead{}, err
	}
	complete := rendered.lines[:max(len(rendered.lines)-1, 0)]
	if len(complete) == 0 && !rendered.truncated {
		return terminal.TerminalSendRead{}, nil
	}
	if r.mark != nil {
		r.mark.Dispose()
	}
	// A screen released between the render and the re-mark leaves nothing
	// further to read.
	if mark, markErr := r.terminal.Mark(); markErr == nil {
		r.mark = mark
	} else {
		r.mark = nil
	}
	var joined strings.Builder
	for _, line := range complete {
		joined.WriteString(line)
		joined.WriteByte('\n')
	}
	text, truncated := NewestBytes(joined.String(), r.maxBytes)
	return terminal.TerminalSendRead{Delta: text, Truncated: truncated || rendered.truncated}, nil
}

// remainder renders everything not yet read: the newest bytes of the
// remaining lines and whether output was lost.
func (r *outputReader) remainder() (string, bool, error) {
	rendered, err := r.render()
	if err != nil {
		return "", false, err
	}
	text, truncated := NewestBytes(strings.Join(rendered.lines, "\n"), r.maxBytes)
	return text, truncated || rendered.truncated, nil
}

// dispose releases the screen mark.
func (r *outputReader) dispose() {
	if r.mark != nil {
		r.mark.Dispose()
	}
}

func (r *outputReader) render() (renderedLines, error) {
	if r.mark == nil {
		return renderedLines{}, nil
	}
	lines, err := r.mark.Lines()
	if err != nil {
		if isAgentTerminalError(err, terminalcontroller.AgentTerminalUnavailable) {
			return renderedLines{}, nil
		}
		return renderedLines{}, err
	}
	return renderedLines{lines: lines.Lines, truncated: lines.Truncated}, nil
}

// panelSend is one send: it writes the input, then waits for readiness,
// silence, the deadline or the end of the session.
type panelSend struct {
	terminal PanelTerminal
	options  PanelSendOptions

	mu              sync.Mutex
	reader          *outputReader
	finished        bool
	cancelRequested bool
	writeIssued     bool

	stop    context.Context
	release context.CancelFunc

	done   chan struct{}
	result terminal.TerminalSendResult
	err    error
}

func newPanelSend(t PanelTerminal, request terminal.TerminalSendRequest, options PanelSendOptions, settled func()) *panelSend {
	stop, release := context.WithCancel(context.Background())
	send := &panelSend{terminal: t, options: options, stop: stop, release: release, done: make(chan struct{})}
	unlisten := func() bool { return false }
	if request.Signal != nil {
		unlisten = context.AfterFunc(request.Signal, func() { send.Cancel() })
	}
	go func() {
		result, err := send.run(request)
		send.mu.Lock()
		send.finished = true
		if send.reader != nil {
			send.reader.dispose()
		}
		send.mu.Unlock()
		unlisten()
		release()
		send.result, send.err = result, err
		settled()
		close(send.done)
	}()
	return send
}

// Done implements terminal.TerminalSendOperation.
func (s *panelSend) Done() (terminal.TerminalSendResult, error) {
	<-s.done
	return s.result, s.err
}

// ReadOutput implements terminal.TerminalSendOperation. A rendering failure
// other than a released screen reads as no output (DSH throws from
// `readOutput`; the Go interface has no error).
func (s *panelSend) ReadOutput() terminal.TerminalSendRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished || s.reader == nil {
		return terminal.TerminalSendRead{}
	}
	read, _ := s.reader.consume()
	return read
}

// Cancel implements terminal.TerminalSendOperation.
func (s *panelSend) Cancel() bool {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return false
	}
	interrupt := false
	if !s.cancelRequested {
		s.cancelRequested = true
		interrupt = s.writeIssued
	}
	s.mu.Unlock()
	if interrupt {
		s.interrupt()
	}
	return true
}

// releaseWait ends the wait because the Agent's session was closed or released.
func (s *panelSend) releaseWait() {
	s.release()
}

func (s *panelSend) interrupt() {
	// The interrupt is queued behind the written input, so it reaches the
	// command that input started. After takeover or exit nothing can be
	// interrupted; the wait still settles by readiness or deadline.
	go func() { _, _ = s.terminal.Signal("SIGINT") }()
}

func (s *panelSend) run(request terminal.TerminalSendRequest) (terminal.TerminalSendResult, error) {
	t, options := s.terminal, s.options
	t.Drain()
	mark, err := t.Mark()
	if err != nil {
		return terminal.TerminalSendResult{}, err
	}
	reader := &outputReader{terminal: t, mark: mark, maxBytes: options.MaxReadBytes}
	s.mu.Lock()
	s.reader = reader
	input := request.Text
	if request.Submit {
		input += "\r"
	}
	write := input != "" && !s.cancelRequested
	if write {
		s.writeIssued = true
	}
	s.mu.Unlock()
	if write {
		if err := t.Write(input); err != nil {
			return terminal.TerminalSendResult{}, ModelError(err)
		}
	}
	clock := startStopwatch()
	startedAt := clock.now()
	revision := t.Revision()
	lastChange := startedAt
	lastProbe := math.Inf(-1)
	timeoutMs, idleMs := float64(options.TimeoutMs), float64(options.IdleSilenceMs)
	promptMs, probeMs := float64(options.PromptSilenceMs), float64(options.ProbeIntervalMs)
	for {
		if s.stop.Err() != nil || t.Info().State != "running" {
			return s.settle(reader, terminal.WaitSessionExit)
		}
		current := clock.now()
		if current-startedAt >= timeoutMs {
			return s.settle(reader, terminal.WaitTimeout)
		}
		if current-lastChange >= idleMs {
			return s.settle(reader, terminal.WaitInferredIdle)
		}
		if current-lastChange >= promptMs && current-lastProbe >= probeMs {
			lastProbe = current
			foreground := inspect(t)
			if t.Revision() != revision {
				revision = t.Revision()
				lastChange = clock.now()
			} else if WaitsForInput(t, foreground) {
				return s.settle(reader, terminal.WaitStdinRead)
			}
			continue
		}
		wake := math.Min(startedAt+timeoutMs, math.Min(lastChange+idleMs, math.Max(lastChange+promptMs, lastProbe+probeMs)))
		changed, err := ChangedWithin(t, revision, wake-clock.now(), s.stop)
		if err != nil {
			return terminal.TerminalSendResult{}, err
		}
		if changed {
			revision = t.Revision()
			lastChange = clock.now()
		}
	}
}

func (s *panelSend) settle(reader *outputReader, waitReason terminal.TerminalWaitReason) (terminal.TerminalSendResult, error) {
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
	s.terminal.Drain()
	s.mu.Lock()
	text, truncated, err := reader.remainder()
	s.mu.Unlock()
	if err != nil {
		return terminal.TerminalSendResult{}, err
	}
	return terminal.TerminalSendResult{Viewport: text, WaitReason: waitReason, SessionStatus: StatusOf(s.terminal.Info()), Truncated: truncated}, nil
}

// PanelTerminalSession is the registry session over one Agent terminal;
// closing before takeover ends the terminal, afterwards it only releases it.
// The shell keeps its launch policy, so a send is refused once the Session
// resolves a different one.
type PanelTerminalSession struct {
	terminal PanelTerminal
	motd     string
	options  PanelSendOptions
	policy   PanelTerminalPolicy

	mu      sync.Mutex
	active  *panelSend
	closing bool
}

// NewPanelTerminalSession wraps a committed Agent terminal with its rendered
// startup screen, send thresholds, and launch/current policy.
func NewPanelTerminalSession(t PanelTerminal, motd string, options PanelSendOptions, policy PanelTerminalPolicy) *PanelTerminalSession {
	return &PanelTerminalSession{terminal: t, motd: motd, options: options, policy: policy}
}

// Motd implements terminal.TerminalBackendSession.
func (p *PanelTerminalSession) Motd() string { return p.motd }

// Pid implements terminal.TerminalBackendSession: the top-level process id
// of the terminal's shell.
func (p *PanelTerminalSession) Pid() *int {
	pid := p.terminal.Pid()
	return &pid
}

// StartSend implements terminal.TerminalBackendSession.
func (p *PanelTerminalSession) StartSend(request terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing {
		return nil, errors.New("PTY session is closing")
	}
	if p.active != nil {
		return nil, terminal.NewTerminalError("PTY session already has an active send", terminal.SEND_ACTIVE, nil)
	}
	info := p.terminal.Info()
	if info.State != "running" {
		return nil, errors.New("PTY session has exited")
	}
	if info.Control != "agent" {
		return nil, errors.New(TAKEN_OVER)
	}
	current, err := p.policy.Current()
	if err != nil {
		return nil, err
	}
	if !SamePolicy(p.policy.Launched, current) {
		return nil, errors.New(POLICY_CHANGED)
	}
	if request.Signal != nil && request.Signal.Err() != nil {
		return nil, errors.New("PTY send aborted before write")
	}
	// Only one send runs at a time, so the settling send is always the active one.
	var send *panelSend
	send = newPanelSend(p.terminal, request, p.options, func() {
		p.mu.Lock()
		if p.active == send {
			p.active = nil
		}
		p.mu.Unlock()
	})
	p.active = send
	return send, nil
}

// readChecked is DSH `read`: it validates the page position and fails with
// the terminal's error.
func (p *PanelTerminalSession) readChecked(request terminal.TerminalReadRequest) (terminal.TerminalReadResult, error) {
	offset, count := 0, defaultReadLines
	if request.Offset != nil {
		offset = *request.Offset
	}
	if request.Count != nil {
		count = *request.Count
	}
	if offset < 0 || float64(offset) > maxSafeInteger {
		return terminal.TerminalReadResult{}, errors.New("PTY read offset must be a non-negative safe integer")
	}
	if count <= 0 || float64(count) > maxSafeInteger {
		return terminal.TerminalReadResult{}, errors.New("PTY read count must be a positive safe integer")
	}
	page, err := p.terminal.Read(terminalcontroller.TerminalScreenRequest{Offset: offset, Count: count, MaxBytes: p.options.MaxReadBytes})
	if err != nil {
		return terminal.TerminalReadResult{}, err
	}
	return terminal.TerminalReadResult{Text: page.Text, TotalLines: page.TotalLines, LineBegin: page.LineBegin, LineEnd: page.LineEnd, Truncated: page.Truncated}, nil
}

// ReadChecked implements terminal.TerminalBackendSessionReadChecker.
func (p *PanelTerminalSession) ReadChecked(request terminal.TerminalReadRequest) (terminal.TerminalReadResult, error) {
	return p.readChecked(request)
}

// Read implements terminal.TerminalBackendSession; the registry prefers
// ReadChecked, which reports the failures this method cannot.
func (p *PanelTerminalSession) Read(request terminal.TerminalReadRequest) terminal.TerminalReadResult {
	result, _ := p.readChecked(request)
	return result
}

// Signal implements terminal.TerminalBackendSession.
func (p *PanelTerminalSession) Signal(signal terminal.TerminalSignal) (terminal.TerminalSignalResult, error) {
	p.mu.Lock()
	closing := p.closing
	p.mu.Unlock()
	if closing {
		return terminal.TerminalSignalResult{}, errors.New("PTY session is closing")
	}
	target, err := p.terminal.Signal(subprocess.TerminalSignal(signal))
	if err != nil {
		return terminal.TerminalSignalResult{}, ModelError(err)
	}
	return terminal.TerminalSignalResult{Delivered: true, TargetPgid: target}, nil
}

// Status implements terminal.TerminalBackendSession.
func (p *PanelTerminalSession) Status() terminal.TerminalSessionStatus {
	return StatusOf(p.terminal.Info())
}

// Close implements terminal.TerminalBackendSession.
func (p *PanelTerminalSession) Close(string) error {
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	var err error
	if p.terminal.Info().Control == "agent" {
		err = p.terminal.Close()
	}
	// A failed close still ends the wait of the send in flight; the registry
	// reports the failure.
	p.mu.Lock()
	active := p.active
	p.mu.Unlock()
	if active != nil {
		active.releaseWait()
	}
	// The person may type between the control check and the close; the
	// terminal then stays theirs.
	if err != nil && !isAgentTerminalError(err, terminalcontroller.AgentTerminalUserControl) {
		return err
	}
	return nil
}
