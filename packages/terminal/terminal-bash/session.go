// Port of DSH packages/terminal/terminal-bash/src/session.ts.
//
// Persistent PTY session with bounded output and readiness. DSH also feeds
// output into an @xterm/headless emulator whose replies to terminal queries
// (cursor-position reports and similar) are written back to the PTY; the Go
// port feeds a minimal query responder (terminal_protocol.go) through the
// same lifecycle: replies are written in order, and the send path drains them
// before caller input and before readiness settles.

package terminalbash

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// utf8Tail keeps the longest whole-character suffix within maxBytes.
func utf8Tail(text string, maxBytes int) (string, bool) {
	if len(text) <= maxBytes {
		return text, false
	}
	start := len(text)
	bytes := 0
	for start > 0 {
		_, size := utf8.DecodeLastRuneInString(text[:start])
		if bytes+size > maxBytes {
			break
		}
		bytes += size
		start -= size
	}
	return text[start:], true
}

// boundedTextBuffer retains a UTF-8 tail bounded by bytes and (optionally)
// logical lines; eviction is amortized over appended text.
type boundedTextBuffer struct {
	maxBytes int
	maxLines int // 0 = unbounded
	buf      []byte
	start    int
	newlines int
	dropped  bool
}

func newBoundedTextBuffer(maxBytes, maxLines int) *boundedTextBuffer {
	return &boundedTextBuffer{maxBytes: maxBytes, maxLines: maxLines}
}

func (b *boundedTextBuffer) truncated() bool { return b.dropped }

func (b *boundedTextBuffer) isEmpty() bool { return b.start >= len(b.buf) }

func (b *boundedTextBuffer) append(text string) {
	if text == "" {
		return
	}
	b.buf = append(b.buf, text...)
	b.newlines += strings.Count(text, "\n")
	for !b.isEmpty() && (len(b.buf)-b.start > b.maxBytes || (b.maxLines > 0 && b.newlines >= b.maxLines)) {
		r, size := utf8.DecodeRune(b.buf[b.start:])
		if r == '\n' {
			b.newlines--
		}
		b.start += size
		b.dropped = true
	}
	// Copy only after discarding at least half so the work stays amortized.
	if b.start > 0 && b.start >= len(b.buf)/2 {
		b.buf = append([]byte(nil), b.buf[b.start:]...)
		b.start = 0
	}
}

func (b *boundedTextBuffer) consume() terminal.TerminalSendRead {
	text, truncated := b.snapshot()
	b.buf, b.start, b.newlines, b.dropped = nil, 0, 0, false
	return terminal.TerminalSendRead{Delta: text, Truncated: truncated}
}

func (b *boundedTextBuffer) snapshot() (string, bool) {
	return string(b.buf[b.start:]), b.dropped
}

// pendingWrite is one in-flight provider write (DSH `activeWrite`).
type pendingWrite struct {
	done chan struct{}
	ok   bool
}

// localSendOperation is one live send; its state is guarded by the
// session's mutex.
type localSendOperation struct {
	session                   *LocalPtySession
	output                    *boundedTextBuffer
	startedAt                 time.Time
	done                      chan struct{}
	result                    terminal.TerminalSendResult
	err                       error
	finished                  bool
	cancellationRequested     bool
	initialForegroundLeftWait bool
	initialForegroundPgid     *int
}

var _ terminal.TerminalSendOperation = (*localSendOperation)(nil)

// Done implements terminal.TerminalSendOperation.
func (o *localSendOperation) Done() (terminal.TerminalSendResult, error) {
	<-o.done
	return o.result, o.err
}

func (o *localSendOperation) appendText(text string) {
	if !o.finished {
		o.output.append(text)
	}
}

func (o *localSendOperation) settle(waitReason terminal.TerminalWaitReason, status terminal.TerminalSessionStatus, inheritedTruncation bool) {
	if o.finished {
		return
	}
	o.finished = true
	text, truncated := o.output.snapshot()
	o.result = terminal.TerminalSendResult{Viewport: text, WaitReason: waitReason, SessionStatus: status, Truncated: truncated || inheritedTruncation}
	close(o.done)
}

func (o *localSendOperation) fail(err error) {
	if o.finished {
		return
	}
	o.finished = true
	o.err = err
	close(o.done)
}

// ReadOutput implements terminal.TerminalSendOperation.
func (o *localSendOperation) ReadOutput() terminal.TerminalSendRead {
	o.session.mu.Lock()
	defer o.session.mu.Unlock()
	return o.output.consume()
}

func (o *localSendOperation) setInitialForeground(foreground *subprocess.TerminalForeground) {
	o.initialForegroundPgid = nil
	if foreground != nil {
		pgid := foreground.ProcessGroupID
		o.initialForegroundPgid = &pgid
	}
	o.initialForegroundLeftWait = foreground == nil || !foreground.InputWaiting
}

// acceptsStdinWait: the same group may still expose the wait that existed
// before the write. Observe every poll so a departure before the
// exact-settlement threshold still makes a later return to that wait
// post-write evidence.
func (o *localSendOperation) acceptsStdinWait(pgid int, waiting bool) bool {
	if o.initialForegroundPgid == nil || pgid != *o.initialForegroundPgid {
		return waiting
	}
	if !waiting {
		o.initialForegroundLeftWait = true
	}
	return waiting && o.initialForegroundLeftWait
}

// Cancel implements terminal.TerminalSendOperation: request SIGINT; false
// after the operation settled.
func (o *localSendOperation) Cancel() bool {
	o.session.mu.Lock()
	if o.finished {
		o.session.mu.Unlock()
		return false
	}
	o.cancellationRequested = true
	o.session.mu.Unlock()
	o.session.interrupt(o)
	return true
}

// abortError is the named cancellation for a send aborted before write.
type abortError struct{ message string }

func (e *abortError) Error() string     { return e.message }
func (e *abortError) ErrorName() string { return "AbortError" }

// LocalPtySession is the backend session wrapping one provider-owned
// terminal process.
type LocalPtySession struct {
	terminal subprocess.TerminalHandle
	config   ResolvedConfig
	pid      int

	mu          sync.Mutex
	motd        string
	decoder     utf8Stream
	sanitizer   *TerminalSanitizer
	scrollback  *boundedTextBuffer
	outputEnded chan struct{}
	completion  chan struct{}
	status      terminal.TerminalSessionStatus

	responder *terminalQueryResponder
	// Terminal-protocol work (DSH emulatorWrites/responseWrites): chunks the
	// responder has not parsed yet and replies the PTY write has not finished.
	protoData        []string
	protoReplies     []string
	protoEmulator    int
	protoResponses   int
	protoClosed      bool
	protoWake        chan struct{}
	protoEmulatorSeq uint64
	protoResponseSeq uint64
	protoDone        chan struct{}

	active              *localSendOperation
	activeTimer         *time.Timer
	activeDeadlineTimer *time.Timer
	activeAbort         func() bool
	interrupting        *localSendOperation
	activeWrite         *pendingWrite
	pollingReady        *localSendOperation
	polling             bool
	promptSeen          bool
	promptTextSeen      bool
	promptTail          string
	shellPgid           *int
	initializing        bool
	lastOutputAt        time.Time
	closing             bool
	closeCall           *closeCall
	transportFailure    error
}

type closeCall struct {
	done chan struct{}
	err  error
}

var _ terminal.TerminalBackendSession = (*LocalPtySession)(nil)

// NewLocalPtySession wraps a spawned terminal (DSH constructor).
func NewLocalPtySession(handle subprocess.TerminalHandle, config ResolvedConfig) *LocalPtySession {
	s := &LocalPtySession{
		terminal:     handle,
		config:       config,
		pid:          handle.Pid(),
		sanitizer:    NewTerminalSanitizer(int(config.MaxReadBytes)),
		scrollback:   newBoundedTextBuffer(int(config.ScrollbackMaxBytes), int(config.ScrollbackLines)),
		outputEnded:  make(chan struct{}),
		completion:   make(chan struct{}),
		status:       terminal.Running,
		lastOutputAt: time.Now(),
		protoDone:    make(chan struct{}),
	}
	s.responder = newTerminalQueryResponder(int(config.Cols), int(config.Rows), nil)
	go s.runProtocol()
	go s.readOutput()
	go func() {
		defer close(s.completion)
		outcome, err := handle.Done()
		if err != nil {
			s.mu.Lock()
			s.onTransportFailure(err)
			s.mu.Unlock()
			return
		}
		<-s.outputEnded
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.transportFailure != nil {
			return
		}
		status := terminal.TerminalSessionStatus{Kind: "exited", ExitCode: outcome.ExitCode}
		if outcome.Signal != "" {
			signal := outcome.Signal
			status.Signal = &signal
		}
		s.status = status
		s.settleActive(terminal.WaitSessionExit, false)
	}()
	return s
}

func (s *LocalPtySession) readOutput() {
	buf := make([]byte, 32*1024)
	output := s.terminal.Output()
	for {
		n, err := output.Read(buf)
		if n > 0 {
			s.mu.Lock()
			data := s.decoder.decode(buf[:n], false)
			s.queueProtocolData(data)
			s.onData(data)
			s.mu.Unlock()
		}
		if err == nil {
			continue
		}
		s.mu.Lock()
		if errors.Is(err, io.EOF) {
			final := s.decoder.decode(nil, true)
			s.queueProtocolData(final)
			s.onData(final)
			s.appendOutput(s.sanitizer.Flush())
			s.closeProtocol()
		} else {
			s.onTransportFailure(err)
		}
		s.mu.Unlock()
		close(s.outputEnded)
		return
	}
}

// Motd implements terminal.TerminalBackendSession.
func (s *LocalPtySession) Motd() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.motd
}

// Pid implements terminal.TerminalBackendSession.
func (s *LocalPtySession) Pid() *int {
	pid := s.pid
	return &pid
}

// Initialize captures startup output through the same readiness contract as
// later sends; it fails on exit or readiness timeout.
func (s *LocalPtySession) Initialize(signal context.Context) error {
	s.mu.Lock()
	s.initializing = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.initializing = false
		s.mu.Unlock()
	}()
	s.mu.Lock()
	// Go-only: the output reader runs concurrently, so the shell can print
	// before this startup send exists (DSH's event loop delivers PTY data
	// only after startSend). Seed the send's viewport with what arrived so
	// readiness and the MOTD see the same bytes DSH would.
	prior, _ := s.scrollback.snapshot()
	s.mu.Unlock()
	err := func() error {
		operation, err := s.StartSend(terminal.TerminalSendRequest{Signal: signal})
		if err != nil {
			return err
		}
		if prior != "" {
			s.mu.Lock()
			if active, ok := operation.(*localSendOperation); ok && active.session.active == active {
				active.appendText(prior)
			}
			s.mu.Unlock()
		}
		result, err := operation.Done()
		if err != nil {
			return err
		}
		if result.WaitReason == terminal.WaitSessionExit {
			return terminal.NewTerminalError("PTY shell exited during startup", terminal.STARTUP_EXITED, nil)
		}
		if result.WaitReason == terminal.WaitTimeout {
			return terminal.NewTerminalError("PTY shell did not reach readiness before startup timeout", terminal.STARTUP_TIMEOUT, nil)
		}
		s.mu.Lock()
		s.motd = result.Viewport
		s.mu.Unlock()
		return nil
	}()
	if err != nil && signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return err
}

// StartSend implements terminal.TerminalBackendSession.
func (s *LocalPtySession) StartSend(request terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil, terminal.NewTerminalError("PTY session is closing", terminal.SESSION_CLOSING, nil)
	}
	if s.status.Kind == "exited" {
		return nil, terminal.NewTerminalError("PTY session has exited", terminal.SESSION_EXITED, nil)
	}
	if s.active != nil {
		draining := ""
		if s.activeWrite != nil {
			draining = " or draining provider write"
		} else if s.interrupting != nil {
			draining = " or draining foreground interrupt"
		}
		return nil, terminal.NewTerminalError("PTY session already has an active send"+draining, terminal.SEND_ACTIVE, nil)
	}
	if request.Signal != nil && request.Signal.Err() != nil {
		// Named as a cancellation so the tool registry classifies it as the caller's abort.
		return nil, &abortError{"PTY send aborted before write"}
	}
	operation := &localSendOperation{
		session:                   s,
		output:                    newBoundedTextBuffer(int(s.config.MaxReadBytes), 0),
		startedAt:                 time.Now(),
		done:                      make(chan struct{}),
		initialForegroundLeftWait: true,
	}
	s.active = operation
	s.resetReadinessEvidence()
	if request.Signal != nil {
		s.activeAbort = context.AfterFunc(request.Signal, func() { operation.Cancel() })
	}
	s.activeDeadlineTimer = time.AfterFunc(millis(s.config.TimeoutMs), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.active == operation {
			s.settleActive(terminal.WaitTimeout, s.activeWrite != nil || s.interrupting == operation || s.protocolWorkPending())
		}
	})
	go s.beginSend(operation, request)
	return operation, nil
}

func millis(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

func (s *LocalPtySession) beginSend(operation *localSendOperation, request terminal.TerminalSendRequest) {
	foreground, err := s.inspectForegroundForSend()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		// A pre-write inspection failure while cancellation owns the slot must
		// not release it: the in-flight foreground signal could land on a
		// successor's foreground group.
		if s.active == operation && !s.closing && s.interrupting != operation {
			s.failActive(err)
		}
		return
	}
	if s.active != operation || s.closing || s.interrupting == operation {
		return
	}
	operation.setInitialForeground(foreground)
	input := request.Text
	if request.Submit {
		input += "\r"
	}
	if input != "" && !operation.cancellationRequested {
		s.resetReadinessEvidence()
		write := &pendingWrite{done: make(chan struct{})}
		s.activeWrite = write
		s.mu.Unlock()
		writeErr := s.terminal.Write(input)
		s.mu.Lock()
		write.ok = writeErr == nil
		close(write.done)
		s.activeWrite = nil
		if writeErr != nil {
			if s.active == operation && !s.closing {
				if operation.finished {
					s.releaseSettledActive()
				} else {
					s.failActive(writeErr)
				}
			}
			return
		}
	}
	// Cancellation owns post-write signalling and reservation release.
	if operation.cancellationRequested {
		return
	}
	if s.active == operation && operation.finished {
		s.releaseSettledActive()
		return
	}
	if s.active == operation && !s.closing {
		s.pollingReady = operation
		s.schedulePoll(operation, s.config.PollIntervalMs)
	}
}

func (s *LocalPtySession) resetReadinessEvidence() {
	s.lastOutputAt = time.Now()
	s.promptSeen = false
	s.promptTextSeen = false
	s.promptTail = ""
}

// Read implements terminal.TerminalBackendSession. An invalid offset or
// count (DSH: thrown) falls back to the defaults (0 and 500).
func (s *LocalPtySession) Read(request terminal.TerminalReadRequest) terminal.TerminalReadResult {
	s.mu.Lock()
	text, truncated := s.scrollback.snapshot()
	s.mu.Unlock()
	lines := strings.Split(text, "\n")
	totalLines := len(lines)
	if text == "" {
		totalLines = 0
	}
	offset, count := 0, 500
	if request.Offset != nil && *request.Offset >= 0 {
		offset = *request.Offset
	}
	if request.Count != nil && *request.Count > 0 {
		count = *request.Count
	}
	if offset >= totalLines {
		return terminal.TerminalReadResult{Text: "", TotalLines: totalLines, LineBegin: offset, LineEnd: offset, Truncated: truncated}
	}
	end := totalLines - offset
	start := max(0, end-count)
	requested := strings.Join(lines[start:end], "\n")
	bounded, boundedTruncated := utf8Tail(requested, int(s.config.MaxReadBytes))
	returnedLines := 0
	if bounded != "" {
		returnedLines = strings.Count(bounded, "\n") + 1
	}
	return terminal.TerminalReadResult{
		Text: bounded, TotalLines: totalLines, LineBegin: offset, LineEnd: offset + returnedLines,
		Truncated: truncated || boundedTruncated,
	}
}

// ValidateReadRequest is DSH's read-request validation (`PTY read offset
// must be a non-negative safe integer`, `PTY read count must be a positive
// safe integer`), for callers that want the DSH error before Read.
func ValidateReadRequest(request terminal.TerminalReadRequest) error {
	if request.Offset != nil && *request.Offset < 0 {
		return errors.New("PTY read offset must be a non-negative safe integer")
	}
	if request.Count != nil && *request.Count <= 0 {
		return errors.New("PTY read count must be a positive safe integer")
	}
	return nil
}

// Signal implements terminal.TerminalBackendSession.
func (s *LocalPtySession) Signal(signal terminal.TerminalSignal) (terminal.TerminalSignalResult, error) {
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if closing {
		return terminal.TerminalSignalResult{}, terminal.NewTerminalError("PTY session is closing", terminal.SESSION_CLOSING, nil)
	}
	targetPgid, err := s.terminal.SignalForeground(subprocess.TerminalSignal(signal))
	if err != nil {
		return terminal.TerminalSignalResult{}, err
	}
	return terminal.TerminalSignalResult{Delivered: true, TargetPgid: targetPgid}, nil
}

// Status implements terminal.TerminalBackendSession.
func (s *LocalPtySession) Status() terminal.TerminalSessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Close implements terminal.TerminalBackendSession: idempotent; a failed
// close may be retried.
// markClosing records that teardown follows, before Close itself runs.
func (s *LocalPtySession) markClosing() {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
}

func (s *LocalPtySession) Close(reason string) error {
	s.mu.Lock()
	s.closing = true
	call := s.closeCall
	if call == nil {
		call = &closeCall{done: make(chan struct{})}
		s.closeCall = call
		s.mu.Unlock()
		err := s.closeOnce(reason)
		s.mu.Lock()
		if err != nil {
			s.closeCall = nil
			s.failActive(err)
		}
		call.err = err
		close(call.done)
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	<-call.done
	return call.err
}

// SetMotd replaces the captured startup output (pwsh bootstrap).
func (s *LocalPtySession) SetMotd(motd string) {
	s.mu.Lock()
	s.motd = motd
	s.mu.Unlock()
}

func (s *LocalPtySession) onData(data string) {
	sanitized := s.sanitizer.Push(data)
	s.appendOutput(sanitized.Text)
	if sanitized.Prompt {
		// Bash can print PROMPT_COMMAND before the kernel publishes its return
		// to the foreground process group. Retain the marker; polling is the
		// authority that accepts it only after bash owns the foreground.
		s.promptSeen = true
		s.promptTail = ""
		s.lastOutputAt = time.Now()
	}
	if s.promptSeen && sanitized.HasPromptTail {
		remaining := max(0, len(CONTROLLED_PROMPT)+1-len(s.promptTail))
		s.promptTail += sanitized.PromptTail[:min(remaining, len(sanitized.PromptTail))]
		if len(sanitized.PromptTail) > remaining {
			s.promptTail = CONTROLLED_PROMPT + "\x00"
		}
		s.promptTextSeen = s.promptTail == CONTROLLED_PROMPT
	}
}

func (s *LocalPtySession) onTransportFailure(err error) {
	if s.transportFailure == nil {
		s.transportFailure = err
	}
	s.closeProtocol()
	s.status = terminal.TerminalSessionStatus{Kind: "exited"}
	s.failActive(err)
	go func() { _ = s.terminal.Terminate() }()
}

func (s *LocalPtySession) appendOutput(text string) {
	if text == "" {
		return
	}
	s.lastOutputAt = time.Now()
	s.scrollback.append(text)
	if s.active != nil {
		s.active.appendText(text)
	}
}

func (s *LocalPtySession) schedulePoll(operation *localSendOperation, delayMs float64) {
	if s.active != operation || s.interrupting == operation || s.polling {
		return
	}
	if s.activeTimer != nil {
		s.activeTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(millis(delayMs), func() {
		s.mu.Lock()
		if s.activeTimer != timer {
			// Cleared (DSH clearTimeout) after the timer fired.
			s.mu.Unlock()
			return
		}
		s.activeTimer = nil
		s.mu.Unlock()
		s.pollReadiness(operation)
	})
	s.activeTimer = timer
}

func samePgid(foreground *subprocess.TerminalForeground, pgid *int) bool {
	if foreground == nil || pgid == nil {
		return foreground == nil && pgid == nil
	}
	return foreground.ProcessGroupID == *pgid
}

func (s *LocalPtySession) pollReadiness(operation *localSendOperation) {
	s.mu.Lock()
	if s.active != operation || s.polling {
		s.mu.Unlock()
		return
	}
	s.polling = true
	defer func() {
		s.polling = false
		if active := s.active; active != nil && s.pollingReady == active {
			s.schedulePoll(active, s.config.PollIntervalMs)
		}
		s.mu.Unlock()
	}()
	if s.status.Kind == "exited" {
		s.settleActive(terminal.WaitSessionExit, false)
		return
	}
	s.mu.Unlock()
	foreground, err := s.inspectForegroundForSend()
	s.mu.Lock()
	if err != nil {
		if s.active == operation && !s.closing && s.interrupting != operation {
			s.failActive(err)
		}
		return
	}
	if s.active != operation || s.closing || s.interrupting == operation {
		return
	}
	now := time.Now()
	idleFor := float64(now.Sub(s.lastOutputAt)) / float64(time.Millisecond)
	if s.promptSeen && foreground != nil && s.shellPgid == nil {
		pgid := foreground.ProcessGroupID
		s.shellPgid = &pgid
	}
	if s.promptSeen && s.promptTextSeen && idleFor >= s.config.PollIntervalMs && samePgid(foreground, s.shellPgid) {
		s.settleActive(terminal.WaitStdinRead, false)
		return
	}
	elapsed := float64(now.Sub(operation.startedAt)) / float64(time.Millisecond)
	startupHasOutput := !s.initializing || !s.scrollback.isEmpty()
	acceptsStdinWait := startupHasOutput && foreground != nil &&
		operation.acceptsStdinWait(foreground.ProcessGroupID, foreground.InputWaiting)
	if elapsed >= s.config.ExactProbeAfterMs && acceptsStdinWait && !s.outputPending() {
		s.settleActive(terminal.WaitStdinRead, false)
		return
	}
	// A prompt candidate can race bash's foreground handoff, but an
	// interactive child also inherits PROMPT_COMMAND. Silence therefore
	// remains the bound on waiting for shell ownership.
	handoffGrace := 0.0
	if s.promptSeen {
		handoffGrace = s.config.HandoffGraceMs
	}
	// A seen marker whose printable tail has not arrived yet is a delivery
	// delay, not an absent prompt: the configured tolerance holds the send on
	// the exact path for that state alone.
	tailPending := s.promptSeen && !s.promptTextSeen && strings.HasPrefix(CONTROLLED_PROMPT, s.promptTail)
	tailGrace := 0.0
	if tailPending {
		tailGrace = s.config.PromptTailGraceMs
	}
	if startupHasOutput && idleFor >= s.config.IdleSilenceMs+handoffGrace+tailGrace {
		s.settleActive(terminal.WaitInferredIdle, false)
	}
}

// outputPending reports output the shell wrote that readOutput has not
// consumed yet (Go-only: Node delivers it before the next poll timer). A
// stdin wait observed meanwhile settles on a later poll, after delivery.
func (s *LocalPtySession) outputPending() bool {
	probe, ok := s.terminal.(interface{ OutputPending() bool })
	return ok && probe.OutputPending()
}

func (s *LocalPtySession) releaseSettledActive() {
	operation := s.active
	if operation == nil || !operation.finished || s.activeWrite != nil ||
		s.interrupting == operation || s.protocolWorkPending() {
		return
	}
	s.clearActive()
}

func (s *LocalPtySession) settleActive(waitReason terminal.TerminalWaitReason, retainOwnership bool) {
	operation := s.active
	if operation == nil {
		return
	}
	scrollbackTruncated := s.scrollback.truncated()
	if retainOwnership {
		s.stopPolling()
		if s.activeAbort != nil {
			s.activeAbort()
		}
		s.activeAbort = nil
	} else {
		s.clearActive()
	}
	operation.settle(waitReason, s.status, scrollbackTruncated)
}

func (s *LocalPtySession) stopPolling() {
	s.stopReadinessPolling()
	if s.activeDeadlineTimer != nil {
		s.activeDeadlineTimer.Stop()
	}
	s.activeDeadlineTimer = nil
}

func (s *LocalPtySession) stopReadinessPolling() {
	if s.activeTimer != nil {
		s.activeTimer.Stop()
	}
	s.activeTimer = nil
	s.pollingReady = nil
}

func (s *LocalPtySession) clearActive() {
	operation := s.active
	s.stopPolling()
	if s.activeAbort != nil {
		s.activeAbort()
	}
	s.activeAbort = nil
	if s.interrupting == operation {
		s.interrupting = nil
	}
	s.pollingReady = nil
	s.active = nil
}

func (s *LocalPtySession) failActive(err error) {
	operation := s.active
	if operation == nil {
		return
	}
	s.clearActive()
	operation.fail(err)
}

func (s *LocalPtySession) interrupt(operation *localSendOperation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != operation {
		return
	}
	s.interrupting = operation
	s.stopReadinessPolling()
	// The in-flight write is sampled synchronously, as DSH reads it before
	// its first await.
	go s.interruptOnce(operation, s.activeWrite)
}

func (s *LocalPtySession) interruptOnce(operation *localSendOperation, write *pendingWrite) {
	if write != nil {
		<-write.done
		if !write.ok {
			s.mu.Lock()
			if s.interrupting == operation {
				s.interrupting = nil
			}
			s.mu.Unlock()
			return
		}
	}
	_, err := s.terminal.SignalForeground(subprocess.SIGINT)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if s.active == operation && !s.closing {
			s.onTransportFailure(err)
		}
		if s.interrupting == operation {
			s.interrupting = nil
		}
		return
	}
	if s.interrupting == operation {
		s.interrupting = nil
	}
	if s.active == operation && operation.finished {
		s.releaseSettledActive()
	} else if s.active == operation && !s.closing {
		s.pollingReady = operation
		s.schedulePoll(operation, 0)
	}
}

func (s *LocalPtySession) closeOnce(reason string) error {
	// Stop readiness polling but retain the active operation: teardown
	// settles it as session_exit below, so an in-flight send is never
	// mis-settled during the grace period.
	s.mu.Lock()
	s.stopPolling()
	s.closeProtocol()
	s.mu.Unlock()
	if err := s.terminal.Terminate(); err != nil {
		return &cleanupError{reason: reason, cause: err}
	}
	// Quiescence is the active send's terminal outcome.
	s.mu.Lock()
	s.settleActive(terminal.WaitSessionExit, false)
	s.mu.Unlock()
	<-s.completion
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transportFailure
}

// cleanupError is DSH `new Error(\`PTY cleanup failed (${reason})\`, { cause })`.
type cleanupError struct {
	reason string
	cause  error
}

func (e *cleanupError) Error() string { return fmt.Sprintf("PTY cleanup failed (%s)", e.reason) }
func (e *cleanupError) Unwrap() error { return e.cause }

// utf8Stream is a streaming UTF-8 decoder (DSH TextDecoder with
// `stream: true`): an incomplete trailing sequence is carried to the next
// chunk and invalid bytes become U+FFFD.
type utf8Stream struct{ carry []byte }

func (d *utf8Stream) decode(chunk []byte, final bool) string {
	data := append(d.carry, chunk...)
	d.carry = nil
	var out strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size <= 1 {
			if !final && !utf8.FullRune(data) {
				d.carry = append([]byte(nil), data...)
				break
			}
			out.WriteRune(utf8.RuneError)
			data = data[1:]
			continue
		}
		out.Write(data[:size])
		data = data[size:]
	}
	return out.String()
}
