// Port of DSH packages/experimental/terminal-panel/tests/fake.ts and tests/agent.ts.
//
// Scripted Agent terminal: a line screen, revisions, foreground facts and
// recorded agent operations. DSH drives it on vitest fake timers; the Go
// tests run inside a testing/synctest bubble, where `advance` sleeps on the
// bubble clock and waits until every goroutine is blocked again (DSH
// `vi.advanceTimersByTimeAsync`).

package terminalpanel

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// shellPid is the shell's process id; a foreground group equal to it means
// the shell is at its prompt.
const shellPid = 100

type fakeMark struct {
	index    int
	trimmed  bool
	disposed bool
}

type fakeTerminal struct {
	mu            sync.Mutex
	info          terminalcontroller.WebTerminalInfo
	revision      int64
	screen        []string
	foreground    *subprocess.TerminalForeground
	released      bool
	renderFailure error
	marks         []*fakeMark
	waiters       []chan struct{}

	drains      int
	drainGates  []chan struct{}
	writes      []string
	writeErrors []error
	inspects    int
	inspectOnce []func() (*subprocess.TerminalForeground, error)
	inspectErr  error
	signals     []subprocess.TerminalSignal
	signalErrs  []error
	closes      int
	closeErrs   []error
	reads       []terminalcontroller.TerminalScreenRequest
}

func newFakeTerminal() *fakeTerminal {
	return &fakeTerminal{
		info: terminalcontroller.WebTerminalInfo{
			ID: "web-terminal", Shell: terminalcontroller.TerminalShell{Name: "sh", Path: "/bin/sh", Args: []string{"-i"}}, Title: "pty-1",
			Cwd: "/workspace", Rows: 24, Cols: 80, State: "running", Origin: "agent", Control: "agent", SandboxMode: "workspace-write",
		},
		screen:     []string{"$"},
		foreground: &subprocess.TerminalForeground{ProcessGroupID: shellPid},
	}
}

func intp(v int) *int { return &v }

func (f *fakeTerminal) Pid() int { return shellPid }

func (f *fakeTerminal) Info() terminalcontroller.WebTerminalInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info
}

func (f *fakeTerminal) Revision() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.revision
}

func (f *fakeTerminal) Changed(signal context.Context, after int64) (int64, error) {
	for {
		f.mu.Lock()
		if f.revision > after {
			revision := f.revision
			f.mu.Unlock()
			return revision, nil
		}
		if err := signal.Err(); err != nil {
			f.mu.Unlock()
			return 0, context.Cause(signal)
		}
		wake := make(chan struct{})
		f.waiters = append(f.waiters, wake)
		f.mu.Unlock()
		select {
		case <-wake:
		case <-signal.Done():
		}
	}
}

func (f *fakeTerminal) Drain() {
	f.mu.Lock()
	f.drains++
	var gate chan struct{}
	if len(f.drainGates) > 0 {
		gate, f.drainGates = f.drainGates[0], f.drainGates[1:]
	}
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
}

func (f *fakeTerminal) Write(data string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, data)
	if len(f.writeErrors) > 0 {
		err := f.writeErrors[0]
		f.writeErrors = f.writeErrors[1:]
		return err
	}
	return nil
}

func (f *fakeTerminal) requireScreenLocked() error {
	if f.released {
		return terminalcontroller.NewAgentTerminalError(terminalcontroller.AgentTerminalUnavailable, "The terminal was closed")
	}
	return nil
}

func (f *fakeTerminal) Read(request terminalcontroller.TerminalScreenRequest) (terminalcontroller.TerminalScreenPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, request)
	if err := f.requireScreenLocked(); err != nil {
		return terminalcontroller.TerminalScreenPage{}, err
	}
	end := max(0, len(f.screen)-request.Offset)
	lines := f.screen[max(0, end-request.Count):end]
	return terminalcontroller.TerminalScreenPage{
		Text: joinLines(lines), TotalLines: len(f.screen), LineBegin: request.Offset, LineEnd: request.Offset + len(lines),
	}, nil
}

func joinLines(lines []string) string {
	text := ""
	for i, line := range lines {
		if i > 0 {
			text += "\n"
		}
		text += line
	}
	return text
}

type fakeScreenMark struct {
	terminal *fakeTerminal
	mark     *fakeMark
}

func (m fakeScreenMark) Lines() (terminalcontroller.TerminalScreenLines, error) {
	f := m.terminal
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.requireScreenLocked(); err != nil {
		return terminalcontroller.TerminalScreenLines{}, err
	}
	if f.renderFailure != nil {
		return terminalcontroller.TerminalScreenLines{}, f.renderFailure
	}
	if m.mark.trimmed {
		return terminalcontroller.TerminalScreenLines{Lines: append([]string{}, f.screen...), Truncated: true}, nil
	}
	return terminalcontroller.TerminalScreenLines{Lines: append([]string{}, f.screen[m.mark.index:]...)}, nil
}

func (m fakeScreenMark) Dispose() {
	m.terminal.mu.Lock()
	m.mark.disposed = true
	m.terminal.mu.Unlock()
}

func (f *fakeTerminal) Mark() (terminalcontroller.TerminalScreenMark, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.requireScreenLocked(); err != nil {
		return nil, err
	}
	mark := &fakeMark{index: len(f.screen) - 1}
	f.marks = append(f.marks, mark)
	return fakeScreenMark{terminal: f, mark: mark}, nil
}

func (f *fakeTerminal) InspectForeground() (*subprocess.TerminalForeground, error) {
	f.mu.Lock()
	f.inspects++
	var once func() (*subprocess.TerminalForeground, error)
	if len(f.inspectOnce) > 0 {
		once, f.inspectOnce = f.inspectOnce[0], f.inspectOnce[1:]
	}
	foreground, err := f.foreground, f.inspectErr
	f.mu.Unlock()
	if once != nil {
		return once()
	}
	if err != nil {
		return nil, err
	}
	if foreground == nil {
		return nil, nil
	}
	copied := *foreground
	return &copied, nil
}

func (f *fakeTerminal) Signal(signal subprocess.TerminalSignal) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, signal)
	if len(f.signalErrs) > 0 {
		err := f.signalErrs[0]
		f.signalErrs = f.signalErrs[1:]
		return 0, err
	}
	return 77, nil
}

func (f *fakeTerminal) Close() error {
	f.mu.Lock()
	f.closes++
	if len(f.closeErrs) > 0 {
		err := f.closeErrs[0]
		f.closeErrs = f.closeErrs[1:]
		f.mu.Unlock()
		return err
	}
	f.released = true
	f.mu.Unlock()
	f.update(func(info *terminalcontroller.WebTerminalInfo) { info.State = "exited"; info.ExitCode = intp(0) })
	return nil
}

// output applies output: the first part continues the cursor line, each
// later part starts a new line.
func (f *fakeTerminal) output(parts ...string) {
	f.mu.Lock()
	first := ""
	if len(parts) > 0 {
		first = parts[0]
	}
	last := len(f.screen) - 1
	if last < 0 {
		f.screen = append(f.screen, "")
		last = 0
	}
	f.screen[last] += first
	if len(parts) > 1 {
		f.screen = append(f.screen, parts[1:]...)
	}
	f.advanceLocked()
	f.mu.Unlock()
}

// trim drops the oldest lines as scrollback trimming does, trimming marks
// inside them.
func (f *fakeTerminal) trim(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen = f.screen[count:]
	for _, mark := range f.marks {
		if mark.index < count {
			mark.trimmed = true
		} else {
			mark.index -= count
		}
	}
}

// update publishes a metadata change.
func (f *fakeTerminal) update(change func(info *terminalcontroller.WebTerminalInfo)) {
	f.mu.Lock()
	change(&f.info)
	f.advanceLocked()
	f.mu.Unlock()
}

func (f *fakeTerminal) set(change func(f *fakeTerminal)) {
	f.mu.Lock()
	change(f)
	f.mu.Unlock()
}

func (f *fakeTerminal) advanceLocked() {
	f.revision++
	waiters := f.waiters
	f.waiters = nil
	for _, wake := range waiters {
		close(wake)
	}
}

func (f *fakeTerminal) snapshot() fakeTerminal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fakeTerminal{drains: f.drains, writes: append([]string{}, f.writes...), inspects: f.inspects,
		signals: append([]subprocess.TerminalSignal{}, f.signals...), closes: f.closes, reads: append([]terminalcontroller.TerminalScreenRequest{}, f.reads...)}
}

func (f *fakeTerminal) allMarksDisposed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, mark := range f.marks {
		if !mark.disposed {
			return false
		}
	}
	return true
}

// advance is DSH `vi.advanceTimersByTimeAsync(ms)` inside a synctest bubble.
func advance(ms int) {
	time.Sleep(time.Duration(ms) * time.Millisecond)
	synctest.Wait()
}

// settled is DSH's `settled(done)`: the send result if it already settled.
func settled(t *testing.T, operation terminal.TerminalSendOperation) (*terminal.TerminalSendResult, error) {
	t.Helper()
	synctest.Wait()
	send := operation.(*panelSend)
	select {
	case <-send.done:
		result, err := send.Done()
		return &result, err
	default:
		return nil, nil
	}
}

// agentFor builds an Agent whose behavior beyond its identity, context and
// Session is unused (DSH tests/agent.ts).
func agentFor(ctx cordis.Context, id string, subagent bool) coreagent.Agent {
	origin := session.SessionOrigin("")
	if subagent {
		origin = session.OriginSubagent
	}
	return agenttest.New(ctx, id, origin)
}

func isAgentCode(err error, code string) bool {
	var refused *terminalcontroller.AgentTerminalError
	return errors.As(err, &refused) && refused.Code == code
}
