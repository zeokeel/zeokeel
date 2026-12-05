// Ports the injected-PTY cases of DSH
// packages/subprocess/subprocess-local/tests/terminal.spec.ts (signalling,
// termination tiers, host exit, output backpressure, and activity) and
// tests/process-exit.spec.ts. The fakes stand in for node-pty and the
// platform process inspector exactly where DSH injects its own.

package subprocesslocal

import (
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// fakePty is a scripted ptyProcess. Output goes through a pipe so Read blocks
// like a real terminal; Kill behaviour is per-signal.
type fakePty struct {
	pid      int
	reader   *io.PipeReader
	writer   *io.PipeWriter
	wait     chan struct{}
	waitOnce sync.Once
	outcome  subprocess.Outcome

	mu            sync.Mutex
	signals       []subprocess.TerminalSignal
	writes        []byte
	resizes       [][2]int
	closed        bool
	writeErrAfter bool
	pending       int
	throwKill     bool
	exitOn        map[subprocess.TerminalSignal]subprocess.Outcome
	onKill        func()
}

func newFakePty(pid int) *fakePty {
	reader, writer := io.Pipe()
	return &fakePty{pid: pid, reader: reader, writer: writer, wait: make(chan struct{}), exitOn: map[subprocess.TerminalSignal]subprocess.Outcome{}}
}

func (p *fakePty) Pid() int { return p.pid }

func (p *fakePty) Read(buffer []byte) (int, error) { return p.reader.Read(buffer) }

func (p *fakePty) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.writeErrAfter {
		return 0, errors.New("terminal process has exited")
	}
	p.writes = append(p.writes, data...)
	return len(data), nil
}

func (p *fakePty) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resizes = append(p.resizes, [2]int{cols, rows})
	return nil
}

func (p *fakePty) Kill(signal subprocess.TerminalSignal) error {
	p.mu.Lock()
	p.signals = append(p.signals, signal)
	outcome, exits := p.exitOn[signal]
	hook := p.onKill
	throw := p.throwKill
	p.mu.Unlock()
	if throw {
		return errors.New("process raced")
	}
	if hook != nil {
		hook()
	}
	if exits {
		p.finish(outcome)
	}
	return nil
}

// onKill runs after a delivered kill so a case can stage work forked while
// the shell handles the signal (DSH's pty.onKill).
func (p *fakePty) setOnKill(hook func()) {
	p.mu.Lock()
	p.onKill = hook
	p.mu.Unlock()
}

// throwKillErrors makes every kill fail like a raced node-pty process.
func (p *fakePty) throwKillErrors(throw bool) {
	p.mu.Lock()
	p.throwKill = throw
	p.mu.Unlock()
}

func (p *fakePty) Wait() subprocess.Outcome {
	<-p.wait
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.outcome
}

func (p *fakePty) Close() {
	p.mu.Lock()
	alreadyClosed := p.closed
	p.closed = true
	p.mu.Unlock()
	if !alreadyClosed {
		_ = p.writer.Close()
	}
}

func (p *fakePty) pendingOutput() int { return p.pending }

// finish publishes the terminal exit once.
func (p *fakePty) finish(outcome subprocess.Outcome) {
	p.waitOnce.Do(func() {
		p.mu.Lock()
		p.outcome = outcome
		p.mu.Unlock()
		close(p.wait)
	})
}

func (p *fakePty) emitted() []subprocess.TerminalSignal {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]subprocess.TerminalSignal(nil), p.signals...)
}

func signalNames(signals []subprocess.TerminalSignal) string {
	names := make([]string, len(signals))
	for index, signal := range signals {
		names[index] = string(signal)
	}
	return strings.Join(names, ",")
}

// fakeRow is one process-table row.
type fakeRow struct {
	pid     int
	parent  int
	session int
	started string
	alive   bool
}

// fakeSnapshot is one ProcessSnapshot observation. Its table is mutable so a
// case can publish an exit between reads (DSH's removeOnSignal and its
// readAlive/readCurrentAlive split); the mutex keeps the -race detector honest
// when a teardown goroutine reads while the test mutates.
type fakeSnapshot struct {
	mu       sync.Mutex
	rows     []fakeRow
	complete bool
	verified bool
}

func (s *fakeSnapshot) Complete() (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.complete, s.verified
}

func (s *fakeSnapshot) setComplete(complete bool) {
	s.mu.Lock()
	s.complete = complete
	s.mu.Unlock()
}

func (s *fakeSnapshot) rowLocked(pid int) (fakeRow, bool) {
	for _, row := range s.rows {
		if row.pid == pid {
			return row, true
		}
	}
	return fakeRow{}, false
}

func (s *fakeSnapshot) childrenLocked(pid int) []fakeRow {
	var out []fakeRow
	for _, row := range s.rows {
		if row.parent == pid {
			out = append(out, row)
		}
	}
	return out
}

// Tree returns the root and its transitive descendants, children first.
func (s *fakeSnapshot) Tree(rootPid int) []ProcessIdentity {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ProcessIdentity
	var walk func(pid int)
	walk = func(pid int) {
		for _, child := range s.childrenLocked(pid) {
			walk(child.pid)
			out = append(out, ProcessIdentity{Pid: child.pid, Started: child.started})
		}
	}
	if root, ok := s.rowLocked(rootPid); ok {
		walk(rootPid)
		out = append(out, ProcessIdentity{Pid: root.pid, Started: root.started})
	}
	return out
}

func (s *fakeSnapshot) Session(sessionID int) []ProcessIdentity {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ProcessIdentity
	for _, row := range s.rows {
		if row.session == sessionID {
			out = append(out, ProcessIdentity{Pid: row.pid, Started: row.started})
		}
	}
	return out
}

func (s *fakeSnapshot) Alive(identity ProcessIdentity) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rowLocked(identity.Pid)
	return ok && row.alive && row.started == identity.Started
}

// setAlive publishes a member's death the way the real table would: the row
// stays (identity) but stops reporting alive.
func (s *fakeSnapshot) setAlive(pid int, alive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.rows {
		if s.rows[index].pid == pid {
			s.rows[index].alive = alive
		}
	}
}

// muAdd appends a member forked after the first observation.
func (s *fakeSnapshot) muAdd(row fakeRow) {
	s.mu.Lock()
	s.rows = append(s.rows, row)
	s.mu.Unlock()
}

// setStarted recycles the numeric pid with a different start identity.
func (s *fakeSnapshot) setStarted(pid int, started string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.rows {
		if s.rows[index].pid == pid {
			s.rows[index].started = started
		}
	}
}

// dropRow removes a member whose row the kernel no longer carries.
func (s *fakeSnapshot) dropRow(pid int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []fakeRow
	for _, row := range s.rows {
		if row.pid != pid {
			kept = append(kept, row)
		}
	}
	s.rows = kept
}

// fakeInspector serves scripted snapshots and records delivered signals.
type fakeInspector struct {
	mu           sync.Mutex
	snapshots    []*fakeSnapshot
	snapshotErr  error
	foreground   int
	foregroundOK bool
	stdinWaiting bool
	groupSignals [][2]any
	processKills []struct {
		identity ProcessIdentity
		signal   subprocess.TerminalSignal
	}
	snapshotCalls int
	// onSignal runs after a delivered process signal so a case can mutate the
	// scripted table (DSH's removeOnSignal / readCurrentAlive divergence).
	onSignal func(identity ProcessIdentity, signal subprocess.TerminalSignal)
	// throwProcess makes every process signal fail like a raced identity read.
	throwProcess bool
}

func (i *fakeInspector) Snapshot() (ProcessSnapshot, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.snapshotCalls++
	if i.snapshotErr != nil {
		return nil, i.snapshotErr
	}
	if len(i.snapshots) == 0 {
		return &fakeSnapshot{}, nil
	}
	snapshot := i.snapshots[0]
	if len(i.snapshots) > 1 {
		i.snapshots = i.snapshots[1:]
	}
	return snapshot, nil
}

func (i *fakeInspector) ForegroundPgid(int) (int, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.foreground, i.foregroundOK
}

func (i *fakeInspector) IsStdinWaiting(int, int) bool { return i.stdinWaiting }

func (i *fakeInspector) IsAlive(identity ProcessIdentity) bool {
	snapshot, err := i.Snapshot()
	if err != nil {
		return false
	}
	return snapshot.Alive(identity)
}

func (i *fakeInspector) SignalGroup(pgid int, signal subprocess.TerminalSignal) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.groupSignals = append(i.groupSignals, [2]any{pgid, signal})
	return nil
}

func (i *fakeInspector) SignalProcess(identity ProcessIdentity, signal subprocess.TerminalSignal) error {
	i.mu.Lock()
	i.processKills = append(i.processKills, struct {
		identity ProcessIdentity
		signal   subprocess.TerminalSignal
	}{identity, signal})
	hook, throw := i.onSignal, i.throwProcess
	i.mu.Unlock()
	if hook != nil {
		hook(identity, signal)
	}
	if throw {
		return errors.New("identity read raced")
	}
	return nil
}

// setOnSignal installs the table-mutating hook.
func (i *fakeInspector) setOnSignal(hook func(ProcessIdentity, subprocess.TerminalSignal)) {
	i.mu.Lock()
	i.onSignal = hook
	i.mu.Unlock()
}

// pushSnapshot appends an observation served once (the last one repeats).
func (i *fakeInspector) pushSnapshot(snapshot *fakeSnapshot) {
	i.mu.Lock()
	i.snapshots = append(i.snapshots, snapshot)
	i.mu.Unlock()
}

// replaceSnapshot makes snapshot the repeating observation from now on.
func (i *fakeInspector) replaceSnapshot(snapshot *fakeSnapshot) {
	i.mu.Lock()
	i.snapshots = []*fakeSnapshot{snapshot}
	i.mu.Unlock()
}

func emptySnapshot() *fakeSnapshot { return &fakeSnapshot{complete: true, verified: true} }

// oneShellSnapshot reports the terminal root only.
func oneShellSnapshot(pid int, started string) *fakeSnapshot {
	return &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{{pid: pid, parent: 1, session: pid, started: started, alive: true}}}
}

func newTestTerminal(t *testing.T, pty *fakePty, inspector ProcessInspector, graceMs float64, platform string) (*LocalTerminalHandle, *int) {
	t.Helper()
	quiescences := 0
	handle := newLocalTerminalHandle(pty, inspector, graceMs, platform, nil, nil, nil, func() { quiescences++ }, false, nil)
	t.Cleanup(func() { pty.finish(subprocess.Outcome{}); pty.Close() })
	return handle, &quiescences
}

func waitSettled(t *testing.T, handle *LocalTerminalHandle) subprocess.Outcome {
	t.Helper()
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal never settled")
	}
	outcome, err := handle.Done()
	if err != nil {
		t.Fatal(err)
	}
	return outcome
}

func TestTerminalTerminateStopsTheShellInsideTheGrace(t *testing.T) {
	pty := newFakePty(4001)
	pty.exitOn[subprocess.SIGTERM] = subprocess.Outcome{Signal: "SIGTERM"}
	inspector := &fakeInspector{}
	inspector.pushSnapshot(emptySnapshot())
	handle, quiescences := newTestTerminal(t, pty, inspector, 200, "linux")

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM" {
		t.Fatalf("%s", got)
	}
	if outcome := waitSettled(t, handle); outcome.Signal != "SIGTERM" {
		t.Fatalf("%+v", outcome)
	}
	if *quiescences != 1 {
		t.Fatalf("quiescence callback ran %d times", *quiescences)
	}
	// A second terminate joins the completed cleanup instead of re-signalling.
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM" {
		t.Fatalf("%s", got)
	}
	if *quiescences != 1 {
		t.Fatalf("quiescence callback ran %d times", *quiescences)
	}
	if activity, err := handle.InspectActivity(); err != nil || activity.State != "idle" {
		t.Fatalf("%+v %v", activity, err)
	}
}

func TestTerminalTerminateEscalatesToKILLAfterTheTrappedTERMGrace(t *testing.T) {
	pty := newFakePty(4002)
	pty.exitOn[subprocess.SIGKILL] = subprocess.Outcome{Signal: "SIGKILL"}
	inspector := &fakeInspector{}
	inspector.pushSnapshot(emptySnapshot())
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM,SIGKILL" {
		t.Fatalf("%s", got)
	}
	if outcome := waitSettled(t, handle); outcome.Signal != "SIGKILL" {
		t.Fatalf("%+v", outcome)
	}
}

func TestTerminalTerminateReportsSurvivingDescendantsAndRetriesCleanup(t *testing.T) {
	pty := newFakePty(4003)
	pty.exitOn[subprocess.SIGTERM] = subprocess.Outcome{Signal: "SIGTERM"}
	descendant := fakeRow{pid: 4009, parent: 4003, session: 4003, started: "t9", alive: true}
	// First attempt: the descendant never leaves.
	stuck := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{{pid: 4003, parent: 1, session: 4003, started: "t1", alive: true}, descendant}}
	// After it leaves: the shell is the only member left.
	gone := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{{pid: 4003, parent: 1, session: 4003, started: "t1", alive: false}}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4003, "t1"), stuck}}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")

	err := handle.Terminate()
	if err == nil || !strings.Contains(err.Error(), "terminal cleanup failed; surviving pids: 4009") {
		t.Fatalf("%v", err)
	}
	// The shell was never signalled: descendants own the first tier.
	if got := signalNames(pty.emitted()); got != "" {
		t.Fatalf("%s", got)
	}
	inspector.mu.Lock()
	kills := len(inspector.processKills)
	inspector.mu.Unlock()
	if kills != 2 {
		t.Fatalf("descendant signals: %d", kills)
	}
	// A failed cleanup stays retriable; the next attempt reaches the shell.
	inspector.replaceSnapshot(gone)
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM" {
		t.Fatalf("%s", got)
	}
	waitSettled(t, handle)
}

func TestTerminalHostExitForceKillsTheShellAndItsDescendants(t *testing.T) {
	pty := newFakePty(4004)
	tree := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4004, parent: 1, session: 4004, started: "t1", alive: true},
		{pid: 4010, parent: 4004, session: 4004, started: "t10", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{tree}}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")

	handle.TerminateForHostExit()
	inspector.mu.Lock()
	kills := append([]struct {
		identity ProcessIdentity
		signal   subprocess.TerminalSignal
	}(nil), inspector.processKills...)
	inspector.mu.Unlock()
	if len(kills) < 2 {
		t.Fatalf("host exit delivered %d signals", len(kills))
	}
	sawRoot, sawDescendant := false, false
	for _, kill := range kills {
		if kill.signal != subprocess.SIGKILL {
			t.Fatalf("%v", kill.signal)
		}
		switch kill.identity.Pid {
		case 4004:
			sawRoot = true
		case 4010:
			sawDescendant = true
		}
	}
	if !sawRoot || !sawDescendant {
		t.Fatalf("%+v", kills)
	}
	// The captured identity fences the shell kill; node-pty's own kill is unused.
	if got := signalNames(pty.emitted()); got != "" {
		t.Fatalf("%s", got)
	}
}

func TestTerminalSignalForegroundRules(t *testing.T) {
	pty := newFakePty(4005)
	inspector := &fakeInspector{foreground: 4005, foregroundOK: true}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	if _, err := handle.SignalForeground(subprocess.SIGKILL); err == nil ||
		!strings.Contains(err.Error(), "refusing to SIGKILL the terminal shell") {
		t.Fatalf("%v", err)
	}

	inspector.mu.Lock()
	inspector.foreground = 4006
	inspector.mu.Unlock()
	pgid, err := handle.SignalForeground(subprocess.SIGINT)
	if err != nil || pgid != 4006 {
		t.Fatalf("%d %v", pgid, err)
	}
	inspector.mu.Lock()
	defer inspector.mu.Unlock()
	if len(inspector.groupSignals) != 1 {
		t.Fatalf("%v", inspector.groupSignals)
	}
	if inspector.groupSignals[0][0] != 4006 || inspector.groupSignals[0][1] != subprocess.SIGINT {
		t.Fatalf("%v", inspector.groupSignals)
	}
}

func TestTerminalSignalForegroundReportsAnUnresolvableGroup(t *testing.T) {
	pty := newFakePty(4007)
	inspector := &fakeInspector{}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	inspector.pushSnapshot(emptySnapshot())
	if _, err := handle.SignalForeground(subprocess.SIGINT); err == nil ||
		!strings.Contains(err.Error(), "cannot resolve foreground process group for terminal 4007") {
		t.Fatalf("%v", err)
	}
}

func TestTerminalSignalForegroundOnWindowsUsesControlCInputAndRejectsUnsupportedSignals(t *testing.T) {
	pty := newFakePty(4008)
	inspector := &fakeInspector{foreground: 4008, foregroundOK: true}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "win32")
	inspector.pushSnapshot(emptySnapshot())

	pgid, err := handle.SignalForeground(subprocess.SIGINT)
	if err != nil || pgid != 4008 {
		t.Fatalf("%d %v", pgid, err)
	}
	pty.mu.Lock()
	writes := append([]byte(nil), pty.writes...)
	pty.mu.Unlock()
	if len(writes) != 1 || writes[0] != 0x03 {
		t.Fatalf("%v", writes)
	}
	for _, signal := range []subprocess.TerminalSignal{subprocess.SIGTSTP, subprocess.SIGHUP} {
		if _, err := handle.SignalForeground(signal); err == nil ||
			!strings.Contains(err.Error(), "is unsupported on Windows") {
			t.Fatalf("%s: %v", signal, err)
		}
	}
}

func TestTerminalWriteAndResizeFailAfterExit(t *testing.T) {
	pty := newFakePty(4011)
	inspector := &fakeInspector{}
	inspector.pushSnapshot(emptySnapshot())
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	if err := handle.Write("ls\n"); err != nil {
		t.Fatal(err)
	}
	if err := handle.Resize(100, 40); err != nil {
		t.Fatal(err)
	}
	pty.finish(subprocess.Outcome{ExitCode: intPtr(3)})
	waitSettled(t, handle)
	waitUntil(t, func() bool { return !handle.Running() })
	if err := handle.Write("ls\n"); !errors.Is(err, errTerminalExited) {
		t.Fatalf("%v", err)
	}
	if err := handle.Resize(80, 24); !errors.Is(err, errTerminalExited) {
		t.Fatalf("%v", err)
	}
}

func TestTerminalOutputBackpressureBlocksUntilDrain(t *testing.T) {
	output := newTerminalOutput()
	pushed := make(chan struct{})
	go func() {
		output.push(make([]byte, outputHighWaterMark+1))
		close(pushed)
	}()
	select {
	case <-pushed:
		t.Fatal("push ignored the high-water mark")
	case <-time.After(50 * time.Millisecond):
	}
	output.drain()
	select {
	case <-pushed:
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not resume the paused producer")
	}
	// After end, further pushes are discarded and reads reach EOF.
	output.end()
	output.push([]byte("ignored"))
	buffer := make([]byte, outputHighWaterMark+16)
	read := 0
	for {
		n, err := output.Read(buffer)
		read += n
		if err != nil {
			break
		}
	}
	if read != outputHighWaterMark+1 {
		t.Fatalf("read %d bytes", read)
	}
	if _, err := output.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatalf("%v", err)
	}
}

func TestTerminalOutputPendingSeesQueuedAndPtyBytes(t *testing.T) {
	pty := newFakePty(4012)
	inspector := &fakeInspector{}
	inspector.pushSnapshot(emptySnapshot())
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	if handle.OutputPending() {
		t.Fatal("empty terminal reports pending output")
	}
	pty.pending = 3
	if !handle.OutputPending() {
		t.Fatal("pty bytes are invisible to the readiness probe")
	}
	pty.pending = 0
	handle.output.push([]byte("prompt$ "))
	if !handle.OutputPending() {
		t.Fatal("queued bytes are invisible to the readiness probe")
	}
	if _, err := io.ReadAll(io.LimitReader(handle.Output(), 8)); err != nil {
		t.Fatal(err)
	}
	if handle.OutputPending() {
		t.Fatal("consumed output still reports pending")
	}
}

func TestTerminalActivityReportsBusyThenUnknownWhileTheTableFails(t *testing.T) {
	pty := newFakePty(4013)
	busy := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4013, parent: 1, session: 4013, started: "t1", alive: true},
		{pid: 4014, parent: 4013, session: 4013, started: "t14", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{busy}}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	activity, err := handle.InspectActivity()
	if err != nil || activity.State != "busy" {
		t.Fatalf("%+v %v", activity, err)
	}
	firstRevision := activity.Revision
	inspector.mu.Lock()
	inspector.snapshotErr = errors.New("process table unavailable")
	inspector.mu.Unlock()
	activity, err = handle.InspectActivity()
	if err != nil || activity.State != "unknown" || activity.Revision <= firstRevision {
		t.Fatalf("%+v %v", activity, err)
	}
}

func TestTerminalDescendantsAreNotAdoptedAfterTheRootIdentityChanges(t *testing.T) {
	pty := newFakePty(4015)
	recycled := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4015, parent: 1, session: 4015, started: "different", alive: true},
		{pid: 4016, parent: 4015, session: 4015, started: "t16", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4015, "t1"), recycled}}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	observed, err := inspector.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if members := handle.descendants(observed); len(members) != 0 {
		t.Fatalf("adopted %+v from a recycled root", members)
	}
}

func TestTerminalInspectForegroundReportsInputWaiting(t *testing.T) {
	pty := newFakePty(4017)
	inspector := &fakeInspector{foreground: 4017, foregroundOK: true, stdinWaiting: true}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	inspector.pushSnapshot(emptySnapshot())
	foreground, err := handle.InspectForeground()
	if err != nil || foreground == nil || foreground.ProcessGroupID != 4017 || !foreground.InputWaiting {
		t.Fatalf("%+v %v", foreground, err)
	}
}

// scriptedTerminalOwner is a scripted BoundProcessOwner for the managed-range
// cases (DSH constructs the same object literal in terminal.spec.ts).
type scriptedTerminalOwner struct {
	mu        sync.Mutex
	signals   []subprocess.TerminalSignal
	waitErrs  []error
	waitCalls int
	cleaned   int
	hostExits int
}

func (o *scriptedTerminalOwner) Signal(signal subprocess.TerminalSignal, _ error) {
	o.mu.Lock()
	o.signals = append(o.signals, signal)
	o.mu.Unlock()
}

func (o *scriptedTerminalOwner) WaitForExit() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.waitCalls++
	var err error
	if len(o.waitErrs) > 0 {
		err = o.waitErrs[0]
		o.waitErrs = o.waitErrs[1:]
	}
	return err
}

func (o *scriptedTerminalOwner) TerminateForHostExit() {
	o.mu.Lock()
	o.hostExits++
	o.mu.Unlock()
}

func (o *scriptedTerminalOwner) Cleanup() {
	o.mu.Lock()
	o.cleaned++
	o.mu.Unlock()
}

func (o *scriptedTerminalOwner) snapshot() (signals []subprocess.TerminalSignal, cleaned, waitCalls, hostExits int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]subprocess.TerminalSignal(nil), o.signals...), o.cleaned, o.waitCalls, o.hostExits
}

// fakeShellActivity is the shell-activity subset the handle reads.
type fakeShellActivity struct {
	state       string
	revision    int
	invalidates int
	disposes    int
}

func (f *fakeShellActivity) Inspect(int) subprocess.TerminalActivity {
	return subprocess.TerminalActivity{State: f.state, Revision: f.revision}
}

func (f *fakeShellActivity) Invalidate() { f.invalidates++ }
func (f *fakeShellActivity) Dispose()    { f.disposes++ }

func newOwnedTerminal(t *testing.T, pty *fakePty, inspector ProcessInspector, graceMs float64, platform string, owner BoundProcessOwner, resolve func(subprocess.Outcome) (subprocess.Outcome, error), activity shellActivityObserver, observeShellExit bool) *LocalTerminalHandle {
	t.Helper()
	handle := newLocalTerminalHandle(pty, inspector, graceMs, platform, owner, resolve, activity, nil, observeShellExit, nil)
	t.Cleanup(func() {
		pty.finish(subprocess.Outcome{})
		pty.Close()
	})
	return handle
}

// processSignals copies the delivered process signals.
func processSignals(inspector *fakeInspector) []struct {
	identity ProcessIdentity
	signal   subprocess.TerminalSignal
} {
	inspector.mu.Lock()
	defer inspector.mu.Unlock()
	return append([]struct {
		identity ProcessIdentity
		signal   subprocess.TerminalSignal
	}(nil), inspector.processKills...)
}

func TestTerminalKeepsAnEarlyExitWaitPendingThroughDescendantCleanup(t *testing.T) {
	pty := newFakePty(4020)
	table := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4020, parent: 1, session: 4020, started: "t1", alive: false},
		{pid: 4021, parent: 1, session: 4020, started: "c1", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4020, "t1"), table}}
	handle, _ := newTestTerminal(t, pty, inspector, 400, "linux")
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})

	terminated := make(chan error, 1)
	go func() { terminated <- handle.Terminate() }()
	select {
	case err := <-terminated:
		t.Fatalf("terminate returned while a descendant was alive: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	table.setAlive(4021, false)
	select {
	case err := <-terminated:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("terminate never completed after the descendant left")
	}
	waitSettled(t, handle)
	kills := processSignals(inspector)
	if len(kills) == 0 || kills[0].identity.Pid != 4021 || kills[0].signal != subprocess.SIGTERM {
		t.Fatalf("%+v", kills)
	}
}

func TestTerminalSweepsASameSessionDescendantForkedWhileTheShellHandlesTERM(t *testing.T) {
	pty := newFakePty(4022)
	pty.exitOn[subprocess.SIGTERM] = subprocess.Outcome{Signal: "SIGTERM"}
	table := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4022, parent: 1, session: 4022, started: "t1", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{table}}
	handle, _ := newTestTerminal(t, pty, inspector, 80, "linux")
	pty.setOnKill(func() {
		// The trap forks a member that keeps the shell's session while the
		// shell itself exits.
		table.setAlive(4022, false)
		table.muAdd(fakeRow{pid: 4023, parent: 1, session: 4022, started: "term", alive: true})
	})
	inspector.setOnSignal(func(identity ProcessIdentity, signal subprocess.TerminalSignal) {
		if signal == subprocess.SIGTERM {
			table.setAlive(identity.Pid, false)
		}
	})

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	kills := processSignals(inspector)
	if len(kills) != 1 || kills[0].identity.Pid != 4023 || kills[0].signal != subprocess.SIGTERM {
		t.Fatalf("%+v", kills)
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM" {
		t.Fatalf("%s", got)
	}
	waitSettled(t, handle)
}

func TestTerminalRescansForDescendantsForkedDuringTERM(t *testing.T) {
	pty := newFakePty(4024)
	pty.exitOn[subprocess.SIGTERM] = subprocess.Outcome{Signal: "SIGTERM"}
	captured := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4024, parent: 1, session: 4024, started: "t1", alive: true},
		{pid: 4025, parent: 4024, session: 4024, started: "first", alive: true},
	}}
	late := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4024, parent: 1, session: 4024, started: "t1", alive: true},
		{pid: 4026, parent: 4024, session: 4024, started: "late", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4024, "t1"), captured, late}}
	handle, _ := newTestTerminal(t, pty, inspector, 120, "linux")
	inspector.setOnSignal(func(identity ProcessIdentity, signal subprocess.TerminalSignal) {
		if signal == subprocess.SIGKILL {
			late.setAlive(identity.Pid, false)
		}
	})

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	kills := processSignals(inspector)
	want := []struct {
		pid    int
		signal subprocess.TerminalSignal
	}{{4025, subprocess.SIGTERM}, {4026, subprocess.SIGKILL}}
	if len(kills) != len(want) {
		t.Fatalf("%+v", kills)
	}
	for index, entry := range want {
		if kills[index].identity.Pid != entry.pid || kills[index].signal != entry.signal {
			t.Fatalf("%+v", kills)
		}
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM" {
		t.Fatalf("%s", got)
	}
}

func TestTerminalAdoptsNothingWhenTheShellIdentityWasNeverObservable(t *testing.T) {
	pty := newFakePty(4027)
	pty.exitOn[subprocess.SIGTERM] = subprocess.Outcome{Signal: "SIGTERM"}
	orphan := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4028, parent: 4027, session: 4027, started: "orphan", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{emptySnapshot(), orphan, emptySnapshot()}}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if kills := processSignals(inspector); len(kills) != 0 {
		t.Fatalf("adopted an unverifiable descendant: %+v", kills)
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM" {
		t.Fatalf("%s", got)
	}
}

func TestTerminalDoesNotAdoptTheChildrenOfARecycledShellPid(t *testing.T) {
	pty := newFakePty(4029)
	imposter := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4029, parent: 1, session: 4029, started: "imposter", alive: true},
		{pid: 4030, parent: 4029, session: 4029, started: "child", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4029, "shell"), imposter}}
	handle, _ := newTestTerminal(t, pty, inspector, 60, "linux")
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if kills := processSignals(inspector); len(kills) != 0 {
		t.Fatalf("adopted a recycled pid's children: %+v", kills)
	}
}

func TestTerminalRetainsAnInspectedDescendantAfterItReparentsAway(t *testing.T) {
	pty := newFakePty(4031)
	withChild := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4031, parent: 1, session: 4031, started: "shell", alive: true},
		{pid: 4032, parent: 4031, session: 4031, started: "child", alive: true},
	}}
	orphaned := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4032, parent: 1, session: 4032, started: "child", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{withChild, withChild, withChild, orphaned}}
	handle, _ := newTestTerminal(t, pty, inspector, 80, "linux")
	observed, err := inspector.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	handle.descendants(observed) // adopt the child while it is still a child
	inspector.setOnSignal(func(identity ProcessIdentity, signal subprocess.TerminalSignal) {
		if signal == subprocess.SIGTERM {
			orphaned.setAlive(identity.Pid, false)
		}
	})
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	kills := processSignals(inspector)
	if len(kills) == 0 || kills[0].identity.Pid != 4032 || kills[0].signal != subprocess.SIGTERM {
		t.Fatalf("%+v", kills)
	}
}

func TestTerminalReportsATopLevelProcessThatIgnoresEscalation(t *testing.T) {
	pty := newFakePty(4033)
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4033, "shell")}}
	handle, quiescences := newTestTerminal(t, pty, inspector, 40, "linux")

	err := handle.Terminate()
	if err == nil || !strings.Contains(err.Error(), "terminal cleanup failed; surviving pid: 4033") {
		t.Fatalf("%v", err)
	}
	if got := signalNames(pty.emitted()); got != "SIGTERM,SIGKILL" {
		t.Fatalf("%s", got)
	}
	if *quiescences != 0 {
		t.Fatal("a failed teardown claimed quiescence")
	}
	// The delayed exit callback is authoritative and still settles the handle.
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})
	if outcome := waitSettled(t, handle); outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v", outcome)
	}
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if *quiescences != 1 {
		t.Fatalf("quiescence ran %d times", *quiescences)
	}
}

func TestTerminalContainsProcessRacesWhileReportingSurvivingDescendants(t *testing.T) {
	pty := newFakePty(4034)
	pty.throwKillErrors(true)
	table := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4034, parent: 1, session: 4034, started: "shell", alive: true},
		{pid: 4035, parent: 4034, session: 4034, started: "child", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{table}}
	inspector.throwProcess = true
	handle, _ := newTestTerminal(t, pty, inspector, 10, "linux")

	err := handle.Terminate()
	if err == nil || !strings.Contains(err.Error(), "terminal cleanup failed; surviving pids: 4035") {
		t.Fatalf("%v", err)
	}
}

func TestTerminalRetainsOwnershipAfterShellExitWhenTheTableIsUnreadable(t *testing.T) {
	pty := newFakePty(4036)
	unreadable := errors.New("/proc directory is unreadable")
	inspector := &fakeInspector{snapshotErr: unreadable}
	handle, quiescences := newTestTerminal(t, pty, inspector, 40, "linux")
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})
	waitSettled(t, handle)

	if activity, err := handle.InspectActivity(); err != nil || activity.State != "unknown" {
		t.Fatalf("%+v %v", activity, err)
	}
	if err := handle.Terminate(); err == nil || !strings.Contains(err.Error(), "/proc directory is unreadable") {
		t.Fatalf("%v", err)
	}
	if *quiescences != 0 {
		t.Fatal("a failed teardown claimed quiescence")
	}
	inspector.mu.Lock()
	inspector.snapshotErr = nil
	inspector.snapshots = []*fakeSnapshot{emptySnapshot()}
	inspector.mu.Unlock()
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if *quiescences != 1 {
		t.Fatalf("quiescence ran %d times", *quiescences)
	}
}

func TestTerminalManagedRangeExitWaitsForThePtyExitEvent(t *testing.T) {
	pty := newFakePty(4037)
	owner := &scriptedTerminalOwner{}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4037, "shell")}}
	handle := newOwnedTerminal(t, pty, inspector, 300, "linux", owner, nil, nil, false)

	terminated := make(chan error, 1)
	go func() { terminated <- handle.Terminate() }()
	select {
	case err := <-terminated:
		t.Fatalf("terminate returned before the pty exit event: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	if signals, _, _, _ := owner.snapshot(); len(signals) != 1 || signals[0] != subprocess.SIGTERM {
		t.Fatalf("%v", signals)
	}
	pty.finish(subprocess.Outcome{Signal: "SIGTERM"})
	select {
	case err := <-terminated:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("terminate never finished after the pty exit")
	}
}

func TestTerminalRejectsAManagedRangeThatStopsWithoutAPtyExit(t *testing.T) {
	pty := newFakePty(4038)
	owner := &scriptedTerminalOwner{}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4038, "shell")}}
	handle := newOwnedTerminal(t, pty, inspector, 40, "linux", owner, nil, nil, false)

	err := handle.Terminate()
	if err == nil || !strings.Contains(err.Error(), "terminal cleanup failed; surviving pid: 4038") {
		t.Fatalf("%v", err)
	}
	if signals, _, _, _ := owner.snapshot(); len(signals) != 1 || signals[0] != subprocess.SIGTERM {
		t.Fatalf("%v", signals)
	}
}

func TestTerminalManagedRangeEscalatesAndReportsBothFailedObservations(t *testing.T) {
	pty := newFakePty(4039)
	first := errors.New("scope became unreadable")
	final := errors.New("scope stayed unreadable")
	owner := &scriptedTerminalOwner{waitErrs: []error{first, final}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4039, "shell")}}
	handle := newOwnedTerminal(t, pty, inspector, 40, "linux", owner, nil, nil, false)

	err := handle.Terminate()
	if err == nil || !strings.Contains(err.Error(), "terminal managed-range cleanup failed") ||
		!strings.Contains(err.Error(), first.Error()) || !strings.Contains(err.Error(), final.Error()) {
		t.Fatalf("%v", err)
	}
	if signals, _, calls, _ := owner.snapshot(); len(signals) != 2 || signals[1] != subprocess.SIGKILL || calls != 2 {
		t.Fatalf("%v %d", signals, calls)
	}
}

func TestTerminalManagedOutcomeConversionFailureStillCleansThroughItsOwnerOnce(t *testing.T) {
	pty := newFakePty(4040)
	owner := &scriptedTerminalOwner{}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{emptySnapshot()}}
	failure := errors.New("invalid bootstrap outcome")
	handle := newOwnedTerminal(t, pty, inspector, 40, "linux", owner, func(subprocess.Outcome) (subprocess.Outcome, error) {
		return subprocess.Outcome{}, failure
	}, nil, false)

	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})
	select {
	case <-handle.Settled():
	case <-time.After(5 * time.Second):
		t.Fatal("outcome conversion never settled")
	}
	if _, err := handle.Done(); !errors.Is(err, failure) {
		t.Fatalf("%v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := handle.Terminate(); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, func() bool { _, cleaned, _, _ := owner.snapshot(); return cleaned == 1 })
	if _, cleaned, _, _ := owner.snapshot(); cleaned != 1 {
		t.Fatalf("owner cleanup ran %d times", cleaned)
	}
}

func TestTerminalHostExitRoutesAManagedRangeDirectlyToKill(t *testing.T) {
	pty := newFakePty(4041)
	owner := &scriptedTerminalOwner{}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4041, "shell")}}
	handle := newOwnedTerminal(t, pty, inspector, 40, "linux", owner, nil, nil, false)

	handle.TerminateForHostExit()
	if signals, _, _, hostExits := owner.snapshot(); len(signals) != 0 || hostExits != 1 {
		t.Fatalf("%v %d", signals, hostExits)
	}
	// Only the identity-fenced shell kill runs; node-pty's own kill never does.
	if got := signalNames(pty.emitted()); got != "" {
		t.Fatalf("%s", got)
	}
	kills := processSignals(inspector)
	if len(kills) != 1 || kills[0].identity.Pid != 4041 || kills[0].signal != subprocess.SIGKILL {
		t.Fatalf("%+v", kills)
	}
}

func TestTerminalActivityGatesIdleOnIdentityCompletenessAndForeground(t *testing.T) {
	pty := newFakePty(4042)
	table := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4042, parent: 1, session: 4042, started: "shell", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{table}, foreground: 4042, foregroundOK: true}
	activity := &fakeShellActivity{state: "idle", revision: 1}
	handle := newOwnedTerminal(t, pty, inspector, 40, "darwin", nil, nil, activity, false)

	if state := mustActivity(t, handle); state != "idle" {
		t.Fatalf("%s", state)
	}
	if err := handle.Write("partial"); err != nil {
		t.Fatal(err)
	}
	if activity.invalidates != 1 {
		t.Fatalf("invalidations: %d", activity.invalidates)
	}

	table.setComplete(false)
	if state := mustActivity(t, handle); state != "unknown" {
		t.Fatalf("incomplete table: %s", state)
	}
	table.setComplete(true)
	inspector.mu.Lock()
	inspector.foregroundOK = false
	inspector.mu.Unlock()
	if state := mustActivity(t, handle); state != "unknown" {
		t.Fatalf("missing foreground group: %s", state)
	}
	inspector.mu.Lock()
	inspector.foregroundOK = true
	inspector.foreground = 456
	inspector.mu.Unlock()
	if state := mustActivity(t, handle); state != "busy" {
		t.Fatalf("foreign foreground group: %s", state)
	}
	inspector.mu.Lock()
	inspector.foreground = 4042
	inspector.mu.Unlock()
	table.setStarted(4042, "reused")
	if state := mustActivity(t, handle); state != "unknown" {
		t.Fatalf("recycled root: %s", state)
	}
	table.setStarted(4042, "shell")
	table.muAdd(fakeRow{pid: 4043, parent: 4042, session: 4042, started: "background", alive: true})
	if state := mustActivity(t, handle); state != "busy" {
		t.Fatalf("background member: %s", state)
	}
	table.dropRow(4043)
	if state := mustActivity(t, handle); state != "idle" {
		t.Fatalf("idle prompt: %s", state)
	}
	inspector.mu.Lock()
	inspector.snapshotErr = errors.New("process table unavailable")
	inspector.mu.Unlock()
	if state := mustActivity(t, handle); state != "unknown" {
		t.Fatalf("unreadable table: %s", state)
	}
	inspector.mu.Lock()
	inspector.snapshotErr = nil
	inspector.mu.Unlock()

	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if activity.disposes != 1 {
		t.Fatalf("disposals: %d", activity.disposes)
	}
	if state := mustActivity(t, handle); state != "idle" {
		t.Fatalf("quiescent: %s", state)
	}
}

func TestTerminalActivityKeepsAnUnverifiedRootIdentityUnknown(t *testing.T) {
	pty := newFakePty(4044)
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4044, "shell")}, foreground: 4044, foregroundOK: true}
	inspector.snapshotErr = errors.New("identity unavailable during allocation")
	activity := &fakeShellActivity{state: "idle", revision: 1}
	handle := newOwnedTerminal(t, pty, inspector, 40, "darwin", nil, nil, activity, false)
	inspector.mu.Lock()
	inspector.snapshotErr = nil
	inspector.mu.Unlock()
	if state := mustActivity(t, handle); state != "unknown" {
		t.Fatalf("%s", state)
	}
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalOutputDoesNotResumeAfterThePtyExit(t *testing.T) {
	output := newTerminalOutput()
	pushed := make(chan struct{})
	go func() {
		output.push(make([]byte, outputHighWaterMark+1))
		close(pushed)
	}()
	select {
	case <-pushed:
		t.Fatal("push ignored the high-water mark")
	case <-time.After(40 * time.Millisecond):
	}
	output.end()
	select {
	case <-pushed:
	case <-time.After(5 * time.Second):
		t.Fatal("end did not release the paused producer")
	}
	// Output queued before the exit is still delivered, then the stream ends.
	buffer := make([]byte, outputHighWaterMark+16)
	read := 0
	for {
		n, err := output.Read(buffer)
		read += n
		if err != nil {
			break
		}
	}
	if read != outputHighWaterMark+1 {
		t.Fatalf("read %d bytes", read)
	}
}

func TestTerminalWindowsTaskkillTiersReplaceNodePtyKills(t *testing.T) {
	pty := newFakePty(4045)
	table := &fakeSnapshot{complete: true, verified: true, rows: []fakeRow{
		{pid: 4045, parent: 1, session: 4045, started: "shell", alive: true},
	}}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{table}}
	handle, _ := newTestTerminal(t, pty, inspector, 40, "win32")
	inspector.setOnSignal(func(identity ProcessIdentity, signal subprocess.TerminalSignal) {
		if signal == subprocess.SIGTERM {
			// taskkill ends the shell without node-pty's exit notification.
			table.setAlive(identity.Pid, false)
		}
	})

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	kills := processSignals(inspector)
	if len(kills) != 1 || kills[0].identity.Pid != 4045 || kills[0].signal != subprocess.SIGTERM {
		t.Fatalf("%+v", kills)
	}
	if got := signalNames(pty.emitted()); got != "" {
		t.Fatalf("%s", got)
	}
	// teardown settled the outcome itself because the exit event never came.
	if outcome := waitSettled(t, handle); outcome.ExitCode != nil || outcome.Signal != "" {
		t.Fatalf("%+v", outcome)
	}
}

func TestTerminalWindowsReportsAShellSurvivingBothTaskkillTiers(t *testing.T) {
	pty := newFakePty(4046)
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4046, "shell")}}
	handle, _ := newTestTerminal(t, pty, inspector, 30, "win32")

	err := handle.Terminate()
	if err == nil || !strings.Contains(err.Error(), "terminal cleanup failed; surviving pid: 4046") {
		t.Fatalf("%v", err)
	}
	kills := processSignals(inspector)
	if len(kills) != 2 || kills[0].signal != subprocess.SIGTERM || kills[1].signal != subprocess.SIGKILL {
		t.Fatalf("%+v", kills)
	}
	if got := signalNames(pty.emitted()); got != "" {
		t.Fatalf("%s", got)
	}
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalWindowsSkipsTaskkillWhenTheShellAlreadyExited(t *testing.T) {
	pty := newFakePty(4047)
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{oneShellSnapshot(4047, "shell")}}
	handle, _ := newTestTerminal(t, pty, inspector, 30, "win32")
	pty.finish(subprocess.Outcome{ExitCode: intPtr(0)})
	waitSettled(t, handle)

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if kills := processSignals(inspector); len(kills) != 0 {
		t.Fatalf("%d taskkill signals after exit", len(kills))
	}
	if got := signalNames(pty.emitted()); got != "" {
		t.Fatalf("%s", got)
	}
}

func TestTerminalWindowsFallsBackToTheBarePtyKillWithoutAnIdentity(t *testing.T) {
	pty := newFakePty(4048)
	pty.exitOn[subprocess.SIGKILL] = subprocess.Outcome{Signal: "SIGKILL"}
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{emptySnapshot()}}
	handle, _ := newTestTerminal(t, pty, inspector, 40, "win32")

	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if got := signalNames(pty.emitted()); got != "SIGKILL" {
		t.Fatalf("%s", got)
	}
	if kills := processSignals(inspector); len(kills) != 0 {
		t.Fatalf("%d inspector signals", len(kills))
	}
}

func TestTerminalWindowsSignalForegroundRoutesTermThroughTheInspector(t *testing.T) {
	pty := newFakePty(4049)
	inspector := &fakeInspector{snapshots: []*fakeSnapshot{emptySnapshot()}, foreground: 456, foregroundOK: true}
	handle, _ := newTestTerminal(t, pty, inspector, 40, "win32")
	pgid, err := handle.SignalForeground(subprocess.SIGTERM)
	if err != nil || pgid != 456 {
		t.Fatalf("%d %v", pgid, err)
	}
	inspector.mu.Lock()
	defer inspector.mu.Unlock()
	if len(inspector.groupSignals) != 1 || inspector.groupSignals[0][0] != 456 || inspector.groupSignals[0][1] != subprocess.SIGTERM {
		t.Fatalf("%v", inspector.groupSignals)
	}
}

func mustActivity(t *testing.T, handle *LocalTerminalHandle) string {
	t.Helper()
	activity, err := handle.InspectActivity()
	if err != nil {
		t.Fatal(err)
	}
	return activity.State
}
