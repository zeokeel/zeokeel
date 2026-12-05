// Port of DSH packages/api/terminal-controller/src/terminal.ts.
//
// One PTY, a bounded screen and its detachable browser followers. Process
// lifetime is independent of follower and component lifetimes.
//
// Deviation (PARITY.md): DSH applies output to an @xterm/headless emulator
// and serializes it for snapshots. This port applies output to the minimal
// Go emulator in vt.go for the agent-facing screen reads (readScreen,
// markScreen), and retains the newest raw output bytes (bounded by
// scrollback and size) as the replayed snapshot screen.

package terminalcontroller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// inputLimits are the input byte and PTY dimension limits.
type inputLimits struct {
	MaxInputBytes int64
	MaxCols       int
	MaxRows       int
}

// BrowserTerminal is one terminal process with its screen and followers.
type BrowserTerminal struct {
	handle           subprocess.TerminalHandle
	maxBufferedBytes int64
	scrollback       int
	release          func()

	opMu sync.Mutex // orders output, input and state operations (DSH enqueue)

	mu            sync.Mutex
	info          WebTerminalInfo
	screen        []byte
	vt            *vtScreen
	changes       int64
	changedCh     chan struct{}
	followers     map[*TerminalFollower]bool
	sequence      int64
	exited        bool
	closing       bool
	closeDone     chan struct{}
	closeErr      error
	screenFreed   bool
	retention     *TerminalRetention
	controller    *TerminalFollower
	stateListener func()
	drained       chan struct{}
}

// newBrowserTerminal starts consuming handle; release removes files the
// launch created once the process has ended and must not fail.
func newBrowserTerminal(handle subprocess.TerminalHandle, info WebTerminalInfo, scrollback int, maxBufferedBytes int64, release func()) *BrowserTerminal {
	if release == nil {
		release = func() {}
	}
	t := &BrowserTerminal{handle: handle, info: info, scrollback: scrollback, maxBufferedBytes: maxBufferedBytes,
		release: release, followers: map[*TerminalFollower]bool{}, drained: make(chan struct{}),
		vt: newVTScreen(info.Cols, info.Rows, scrollback), changedCh: make(chan struct{})}
	go t.consume()
	return t
}

// Pid is the top-level terminal process id reported by the provider.
func (t *BrowserTerminal) Pid() int { return t.handle.Pid() }

// Revision advances after each applied output chunk and each published
// state change.
func (t *BrowserTerminal) Revision() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.changes
}

// Changed waits until output or state changes after a known revision and
// returns the current revision; cancellation returns the signal's cause.
func (t *BrowserTerminal) Changed(signal context.Context, after int64) (int64, error) {
	for {
		t.mu.Lock()
		changes, wake := t.changes, t.changedCh
		t.mu.Unlock()
		if changes > after {
			return changes, nil
		}
		if err := context.Cause(signal); err != nil {
			return 0, err
		}
		select {
		case <-wake:
		case <-signal.Done():
		}
	}
}

// advanceLocked must be called with t.mu held.
func (t *BrowserTerminal) advanceLocked() {
	t.changes++
	close(t.changedCh)
	t.changedCh = make(chan struct{})
}

// AgentWrite writes agent input in order with browser input and output;
// it fails with AgentTerminalError when the user controls the terminal or
// it is not running.
func (t *BrowserTerminal) AgentWrite(data string) error {
	t.opMu.Lock()
	defer t.opMu.Unlock()
	retention, err := t.requireAgentControl()
	if err != nil {
		return err
	}
	if retention != nil {
		retention.Invalidate()
	}
	return t.handle.Write(data)
}

// AgentSignal delivers a signal to the foreground process group on the
// agent's behalf and returns the group that received it.
func (t *BrowserTerminal) AgentSignal(signal subprocess.TerminalSignal) (int, error) {
	t.opMu.Lock()
	defer t.opMu.Unlock()
	retention, err := t.requireAgentControl()
	if err != nil {
		return 0, err
	}
	if retention != nil {
		retention.Invalidate()
	}
	return t.handle.SignalForeground(signal)
}

// InspectForeground inspects the foreground process group without changing
// input control; nil when the provider cannot resolve one.
func (t *BrowserTerminal) InspectForeground() (*subprocess.TerminalForeground, error) {
	return t.handle.InspectForeground()
}

// InspectActivity observes shell lifecycle without interpreting output:
// idle, busy, or unknown.
func (t *BrowserTerminal) InspectActivity() (string, error) {
	activity, err := t.handle.InspectActivity()
	if err != nil {
		return "", err
	}
	return activity.State, nil
}

// drainSettleBudget bounds how long Drain waits for output the provider has
// already received. DSH needs no bound: its event loop delivers a PTY chunk in
// the same task that applies it, so joining the operation queue covers every
// chunk the process wrote before the call.
const drainSettleBudget = 100 * time.Millisecond

// Drain waits until output received before the call, and input queued
// before it, are applied.
//
// Deviation (PARITY.md 4): the Go reader goroutine can be descheduled between
// reading a provider chunk and joining the operation queue, and a chunk the
// provider already read is then invisible to that join. Drain therefore also
// waits, within a bounded budget, until the provider reports no output it has
// received but not delivered (the OutputPending probe the persistent shell
// uses for its readiness poll), so a screen read after Drain never misses
// output the process already wrote.
func (t *BrowserTerminal) Drain() {
	deadline := time.Now().Add(drainSettleBudget)
	for {
		t.opMu.Lock()
		t.opMu.Unlock() //nolint:staticcheck // an empty critical section joins the operation order
		if !t.outputPending() {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		t.mu.Lock()
		wake := t.changedCh
		t.mu.Unlock()
		timer := time.NewTimer(time.Millisecond)
		select {
		case <-wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// outputPending reports output the terminal process already wrote that is not
// applied to the screen yet; false when the provider cannot report it.
func (t *BrowserTerminal) outputPending() bool {
	probe, ok := t.handle.(interface{ OutputPending() bool })
	return ok && probe.OutputPending()
}

// ReadScreen renders a newest-relative page of the screen as applied so
// far; alternate-screen applications return their current screen.
func (t *BrowserTerminal) ReadScreen(request TerminalScreenRequest) (TerminalScreenPage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.requireScreenLocked(); err != nil {
		return TerminalScreenPage{}, err
	}
	buffer := t.vt.active
	return pageLines(renderLines(buffer, 0, lastContentRow(buffer)+1), request), nil
}

// MarkScreen marks the start of the cursor's logical line on the screen as
// applied so far; a change of active buffer renders the whole new buffer.
func (t *BrowserTerminal) MarkScreen() (TerminalScreenMark, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.requireScreenLocked(); err != nil {
		return nil, err
	}
	buffer := t.vt.active
	marker := &vtMarker{line: cursorLineStart(buffer)}
	buffer.markers = append(buffer.markers, marker)
	return &screenMark{terminal: t, alternate: buffer.alternate, buffer: buffer, marker: marker}, nil
}

type screenMark struct {
	terminal  *BrowserTerminal
	alternate bool
	buffer    *vtBuffer
	marker    *vtMarker
}

func (m *screenMark) Lines() (TerminalScreenLines, error) {
	t := m.terminal
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.requireScreenLocked(); err != nil {
		return TerminalScreenLines{}, err
	}
	active := t.vt.active
	end := lastContentRow(active) + 1
	if active.alternate != m.alternate {
		return TerminalScreenLines{Lines: renderLines(active, 0, end)}, nil
	}
	if m.marker.disposed || active != m.buffer {
		return TerminalScreenLines{Lines: renderLines(active, 0, end), Truncated: true}, nil
	}
	return TerminalScreenLines{Lines: renderLines(active, m.marker.line, end)}, nil
}

func (m *screenMark) Dispose() {
	t := m.terminal
	t.mu.Lock()
	defer t.mu.Unlock()
	if m.marker.disposed {
		return
	}
	m.marker.disposed = true
	kept := m.buffer.markers[:0]
	for _, marker := range m.buffer.markers {
		if marker != m.marker {
			kept = append(kept, marker)
		}
	}
	m.buffer.markers = kept
}

func (t *BrowserTerminal) requireAgentControl() (*TerminalRetention, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited || t.closing || t.info.State != "running" {
		return nil, NewAgentTerminalError(AgentTerminalNotRunning, "The terminal is not running")
	}
	if t.info.Control != "agent" {
		return nil, NewAgentTerminalError(AgentTerminalUserControl, "The user has taken over this terminal")
	}
	return t.retention, nil
}

// ScreenReleased reports whether closing released the screen; reads and
// marks then fail.
func (t *BrowserTerminal) ScreenReleased() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.screenFreed
}

func (t *BrowserTerminal) requireScreenLocked() error {
	if t.screenFreed {
		return NewAgentTerminalError(AgentTerminalUnavailable, "The terminal was closed")
	}
	return nil
}

// Info is the current metadata.
func (t *BrowserTerminal) Info() WebTerminalInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.info
}

// monitor starts unattended monitoring after the allocation is committed.
func (t *BrowserTerminal) monitor(policy TerminalRetentionPolicy, closing func(), closed func(), failed func(error)) {
	retention := newTerminalRetention(policy, t.handle.InspectActivity, func() error {
		closing()
		if err := t.closeProcess(); err != nil {
			return err
		}
		closed()
		return nil
	}, failed)
	t.mu.Lock()
	t.retention = retention
	t.mu.Unlock()
}

func (t *BrowserTerminal) retentionOf() *TerminalRetention {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.retention
}

// Retain holds this committed process independently of output attachment.
func (t *BrowserTerminal) Retain(signal context.Context, yield func(TerminalRetentionFrame) error) error {
	retention := t.retentionOf()
	if retention == nil {
		return errors.New("Terminal has not been committed")
	}
	return retention.Retain(signal, yield)
}

// SetStateListener sets the one listener reporting published state changes.
func (t *BrowserTerminal) SetStateListener(listener func()) {
	t.mu.Lock()
	t.stateListener = listener
	t.mu.Unlock()
}

func (t *BrowserTerminal) writableLocked(follower *TerminalFollower) bool {
	return !t.exited && !t.closing && t.info.State == "running" && t.controller == follower
}

// broadcastState must be called without t.mu held.
func (t *BrowserTerminal) broadcastState() {
	t.mu.Lock()
	type push struct {
		follower *TerminalFollower
		frame    TerminalFrame
	}
	var pushes []push
	for follower := range t.followers {
		pushes = append(pushes, push{follower, StateFrame{Type: "state", Info: t.info, Writable: t.writableLocked(follower)}})
	}
	t.advanceLocked()
	listener := t.stateListener
	t.mu.Unlock()
	for _, p := range pushes {
		p.follower.Push(p.frame)
	}
	if listener != nil {
		listener()
	}
}

// Attach attaches with exclusive input control; older attachments keep
// receiving output. Cancellation never terminates the process.
func (t *BrowserTerminal) Attach(inv *gateway.Invocation, limits inputLimits, yield func(TerminalFrame) error) error {
	signal := inv.Signal
	if err := context.Cause(signal); err != nil {
		return err
	}
	follower := newTerminalFollower(t.maxBufferedBytes)
	t.opMu.Lock()
	if err := context.Cause(signal); err != nil {
		t.opMu.Unlock()
		return err
	}
	t.mu.Lock()
	t.controller = follower
	t.mu.Unlock()
	t.broadcastState()
	t.mu.Lock()
	baseline := SnapshotFrame{Type: "snapshot", Sequence: t.sequence, Screen: string(t.screen), Info: t.info, Writable: t.writableLocked(follower), InputWindow: inv.UplinkWindow()}
	t.followers[follower] = true
	t.mu.Unlock()
	t.opMu.Unlock()

	uplink, err := inv.Uplink()
	commands := make(chan struct{})
	go func() {
		defer close(commands)
		if err != nil {
			follower.Fail(err)
			return
		}
		if err := t.consumeInput(uplink, follower, limits, signal); err != nil {
			follower.Fail(err)
		}
	}()
	defer func() {
		t.mu.Lock()
		delete(t.followers, follower)
		wasController := t.controller == follower
		if wasController {
			t.controller = nil
		}
		t.mu.Unlock()
		follower.Close()
		if wasController {
			t.broadcastState()
		}
		if uplink != nil {
			uplink.Return()
		}
		<-commands
	}()
	if err := yield(baseline); err != nil {
		return err
	}
	return follower.Read(signal, yield)
}

func (t *BrowserTerminal) consumeInput(uplink *gateway.Uplink, follower *TerminalFollower, limits inputLimits, signal context.Context) error {
	var sequence int64
	for {
		value, ok, err := uplink.Next()
		if err != nil {
			if signal.Err() != nil {
				return nil
			}
			return err
		}
		if !ok || signal.Err() != nil || !follower.Active() {
			return nil
		}
		command, _ := value.(TerminalInput)
		sequence++
		if command.Sequence != float64(sequence) {
			return errors.New("Terminal input sequence has a gap")
		}
		err = t.apply(command, follower, limits, signal)
		if err == nil {
			follower.Push(AckFrame{Type: "ack", Sequence: sequence})
			continue
		}
		t.mu.Lock()
		exited := t.exited
		t.mu.Unlock()
		if failure := gateway.RemoteErrorOf(err); failure != nil && failure.Code == CodeControlUnavailable {
			reason, _ := failure.Details["reason"].(string)
			follower.Push(AckFrame{Type: "ack", Sequence: sequence, Refusal: reason})
		} else if exited {
			follower.Push(AckFrame{Type: "ack", Sequence: sequence, Refusal: "not-running"})
		} else {
			return err
		}
	}
}

func (t *BrowserTerminal) apply(command TerminalInput, follower *TerminalFollower, limits inputLimits, signal context.Context) error {
	t.opMu.Lock()
	defer t.opMu.Unlock()
	if err := context.Cause(signal); err != nil {
		return err
	}
	if err := t.requireController(follower); err != nil {
		return err
	}
	switch command.Type {
	case "write":
		if int64(len(command.Data)) > limits.MaxInputBytes {
			return errors.New("Terminal input exceeds the configured limit")
		}
		// Control passes before the write so queued agent input cannot
		// follow the person's keystrokes.
		t.mu.Lock()
		passes := command.Typed != nil && *command.Typed && t.info.Control == "agent"
		if passes {
			t.info.Control = "user"
		}
		retention := t.retention
		t.mu.Unlock()
		if passes {
			t.broadcastState()
		}
		if retention != nil {
			retention.Invalidate()
		}
		return t.handle.Write(command.Data)
	case "resize":
		cols, rows := command.Cols, command.Rows
		if !isSafeInteger(cols) || cols < 2 || cols > float64(limits.MaxCols) || !isSafeInteger(rows) || rows < 1 || rows > float64(limits.MaxRows) {
			return errors.New("Terminal dimensions exceed the configured limits")
		}
		if err := t.handle.Resize(int(cols), int(rows)); err != nil {
			return err
		}
		t.mu.Lock()
		if t.vt != nil {
			t.vt.Resize(int(cols), int(rows))
		}
		t.info.Cols, t.info.Rows = int(cols), int(rows)
		t.mu.Unlock()
		t.broadcastState()
		return nil
	}
	return fmt.Errorf("unknown terminal input %q", command.Type)
}

func (t *BrowserTerminal) requireController(follower *TerminalFollower) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited || t.closing || t.info.State != "running" {
		return gateway.NewRemoteError(CodeControlUnavailable, "Terminal is not running", map[string]any{"reason": "not-running"})
	}
	if t.controller != follower || !follower.Active() {
		return gateway.NewRemoteError(CodeControlUnavailable, "Terminal input is controlled by another attachment", map[string]any{"reason": "read-only"})
	}
	return nil
}

// Rename publishes a display name to every attached view.
func (t *BrowserTerminal) Rename(title string) {
	t.mu.Lock()
	t.info.Title = title
	t.mu.Unlock()
	t.broadcastState()
}

// Close terminates the complete process range before releasing its screen;
// failures remain retryable.
func (t *BrowserTerminal) Close() error {
	if retention := t.retentionOf(); retention != nil {
		return retention.Close()
	}
	return t.closeProcess()
}

// Dispose stops unattended cleanup scheduling and awaits final cleanup.
func (t *BrowserTerminal) Dispose() error {
	if retention := t.retentionOf(); retention != nil {
		return retention.Dispose()
	}
	return t.closeProcess()
}

func (t *BrowserTerminal) closeProcess() error {
	t.mu.Lock()
	if t.closeDone != nil {
		done := t.closeDone
		t.mu.Unlock()
		<-done
		t.mu.Lock()
		err := t.closeErr
		t.mu.Unlock()
		return err
	}
	if t.screenFreed {
		t.mu.Unlock()
		return nil
	}
	t.closing = true
	done := make(chan struct{})
	t.closeDone = done
	t.mu.Unlock()
	err := t.handle.Terminate()
	if err == nil {
		<-t.drained
		t.release()
	}
	t.mu.Lock()
	t.closeErr = err
	t.closeDone = nil
	var followers []*TerminalFollower
	if err == nil {
		for follower := range t.followers {
			followers = append(followers, follower)
		}
		t.followers = map[*TerminalFollower]bool{}
		t.screenFreed = true
		t.screen = nil
		t.vt = nil
	} else {
		t.closing = false
	}
	t.mu.Unlock()
	for _, follower := range followers {
		follower.Finish()
	}
	close(done)
	return err
}

func (t *BrowserTerminal) screenLimit() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	limit := (t.scrollback + t.info.Rows) * (t.info.Cols + 1) * 4
	if limit < 64*1024 {
		limit = 64 * 1024
	}
	return limit
}

func (t *BrowserTerminal) consume() {
	// Provider completion precedes output drainage and the published exit
	// state.
	go func() {
		<-t.handle.Settled()
		t.mu.Lock()
		t.exited = true
		t.mu.Unlock()
	}()
	var pending []byte
	buffer := make([]byte, 32*1024)
	var readErr error
	for {
		n, err := t.handle.Output().Read(buffer)
		if n > 0 {
			data := append(pending, buffer[:n]...)
			cut := len(data)
			// Keep an incomplete trailing UTF-8 sequence for the next chunk.
			for i := 1; i <= 3 && i <= len(data); i++ {
				if utf8.RuneStart(data[len(data)-i]) {
					if !utf8.FullRune(data[len(data)-i:]) {
						cut = len(data) - i
					}
					break
				}
			}
			pending = append([]byte(nil), data[cut:]...)
			t.output(strings.ToValidUTF8(string(data[:cut]), "\uFFFD"))
		}
		if err != nil {
			if err != io.EOF {
				readErr = err
			}
			break
		}
	}
	if len(pending) > 0 {
		t.output(strings.ToValidUTF8(string(pending), "\uFFFD"))
	}
	outcome, err := t.handle.Done()
	if readErr != nil {
		err = readErr
	}
	t.mu.Lock()
	t.exited = true
	if err != nil {
		message := err.Error()
		t.info.State, t.info.Error = "failed", &message
	} else {
		t.info.State, t.info.ExitCode = "exited", outcome.ExitCode
	}
	t.mu.Unlock()
	t.broadcastState()
	close(t.drained)
}

func (t *BrowserTerminal) output(data string) {
	if data == "" {
		return
	}
	limit := t.screenLimit()
	t.opMu.Lock()
	defer t.opMu.Unlock()
	t.mu.Lock()
	if t.vt != nil {
		t.vt.Write(data)
	}
	t.screen = append(t.screen, data...)
	if over := len(t.screen) - limit; over > 0 {
		start := over
		for start < len(t.screen) && !utf8.RuneStart(t.screen[start]) {
			start++
		}
		t.screen = append([]byte(nil), t.screen[start:]...)
	}
	t.sequence++
	frame := OutputFrame{Type: "output", Sequence: t.sequence, Data: data}
	t.advanceLocked()
	var followers []*TerminalFollower
	for follower := range t.followers {
		followers = append(followers, follower)
	}
	t.mu.Unlock()
	for _, follower := range followers {
		follower.Push(frame)
	}
}

func isSafeInteger(v float64) bool {
	return v == float64(int64(v)) && v >= -(1<<53-1) && v <= 1<<53-1
}
