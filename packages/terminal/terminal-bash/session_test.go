// Port of DSH packages/terminal/terminal-bash/tests/session.spec.ts and
// tests/session-buffer.spec.ts (selected cases; real timers with the DSH
// millisecond config, widened where a case asserts a not-yet-settled state).

package terminalbash

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// fakeTerminal is DSH's FakeTerminal + FakeInspector. Output chunks are
// handed to the session's reader one at a time; emit returns once the
// session asked for the next chunk, i.e. after it processed this one.
type fakeTerminal struct {
	pid    int
	chunks chan []byte
	acks   chan struct{}
	ack    bool

	mu             sync.Mutex
	pgid           *int
	waiting        bool
	writes         []string
	groups         []string
	kills          []string
	throwWrite     bool
	throwKill      bool
	autoExitOnKill bool
	terminateError error
	writeFn        func(string) error
	inspectFn      func() (*subprocess.TerminalForeground, error)
	signalFn       func(subprocess.TerminalSignal) (int, error)

	exitOnce sync.Once
	outcome  chan subprocess.Outcome
}

func newFakeTerminal() *fakeTerminal {
	pgid := 456
	return &fakeTerminal{
		pid: 123, chunks: make(chan []byte), acks: make(chan struct{}),
		pgid: &pgid, autoExitOnKill: true, outcome: make(chan subprocess.Outcome, 1),
	}
}

type fakeOutput struct{ t *fakeTerminal }

func (o fakeOutput) Read(p []byte) (int, error) {
	if o.t.ack {
		o.t.ack = false
		o.t.acks <- struct{}{}
	}
	chunk, ok := <-o.t.chunks
	if !ok {
		return 0, io.EOF
	}
	o.t.ack = true
	return copy(p, chunk), nil
}

func (t *fakeTerminal) emitBytes(b []byte) {
	t.chunks <- b
	<-t.acks
}

func (t *fakeTerminal) emitData(s string) { t.emitBytes([]byte(s)) }

func (t *fakeTerminal) emitExit(exitCode *int, signal string) {
	t.exitOnce.Do(func() {
		close(t.chunks)
		t.outcome <- subprocess.Outcome{ExitCode: exitCode, Signal: signal}
	})
}

func (t *fakeTerminal) setPgid(pgid *int) { t.mu.Lock(); t.pgid = pgid; t.mu.Unlock() }
func (t *fakeTerminal) setWaiting(w bool) { t.mu.Lock(); t.waiting = w; t.mu.Unlock() }
func (t *fakeTerminal) snapshotWrites() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.writes...)
}
func (t *fakeTerminal) snapshotGroups() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.groups...)
}

func (t *fakeTerminal) Pid() int          { return t.pid }
func (t *fakeTerminal) Output() io.Reader { return fakeOutput{t} }
func (t *fakeTerminal) Done() (subprocess.Outcome, error) {
	outcome := <-t.outcome
	t.outcome <- outcome
	return outcome, nil
}
func (t *fakeTerminal) Settled() <-chan struct{} { return nil }
func (t *fakeTerminal) Write(data string) error {
	t.mu.Lock()
	fn, throw := t.writeFn, t.throwWrite
	t.mu.Unlock()
	if fn != nil {
		return fn(data)
	}
	if throw {
		return errors.New("write failed")
	}
	t.mu.Lock()
	t.writes = append(t.writes, data)
	t.mu.Unlock()
	return nil
}
func (t *fakeTerminal) Resize(int, int) error { return nil }
func (t *fakeTerminal) InspectActivity() (subprocess.TerminalActivity, error) {
	return subprocess.TerminalActivity{State: "unknown"}, nil
}
func (t *fakeTerminal) InspectForeground() (*subprocess.TerminalForeground, error) {
	t.mu.Lock()
	fn := t.inspectFn
	t.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return t.foreground(), nil
}
func (t *fakeTerminal) foreground() *subprocess.TerminalForeground {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pgid == nil {
		return nil
	}
	return &subprocess.TerminalForeground{ProcessGroupID: *t.pgid, InputWaiting: t.waiting}
}
func (t *fakeTerminal) signalGroup(pgid int, signal subprocess.TerminalSignal) {
	t.mu.Lock()
	t.groups = append(t.groups, strings.Join([]string{itoa(pgid), string(signal)}, ":"))
	t.mu.Unlock()
}
func (t *fakeTerminal) SignalForeground(signal subprocess.TerminalSignal) (int, error) {
	t.mu.Lock()
	fn := t.signalFn
	t.mu.Unlock()
	if fn != nil {
		return fn(signal)
	}
	foreground := t.foreground()
	if foreground == nil {
		return 0, errors.New("cannot resolve foreground process group for terminal 123")
	}
	if signal == subprocess.SIGKILL && foreground.ProcessGroupID == t.pid {
		return 0, errors.New("refusing to SIGKILL the terminal shell; terminate the terminal session instead")
	}
	t.signalGroup(foreground.ProcessGroupID, signal)
	return foreground.ProcessGroupID, nil
}
func (t *fakeTerminal) Terminate() error {
	t.mu.Lock()
	terr, throwKill, auto := t.terminateError, t.throwKill, t.autoExitOnKill
	t.mu.Unlock()
	if terr != nil {
		return terr
	}
	if throwKill {
		return errors.New("kill failed")
	}
	t.mu.Lock()
	t.kills = append(t.kills, "SIGTERM")
	t.mu.Unlock()
	if auto {
		t.emitExit(nil, "SIGTERM")
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for ; n > 0; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return s
}

func sessionConfig(mutate func(*Config)) ResolvedConfig {
	c := Config{
		BackendType: "shell", ShellDialect: "bash", ShellPath: "/bin/bash", ShellArgs: []string{}, Rows: 24, Cols: 80,
		ScrollbackLines: 10, ScrollbackMaxBytes: 128, MaxReadBytes: 64,
		// TimeoutMs bounds one send (and startup). The cases here are about
		// ordering and settle reasons, not about the shipped default, so the
		// fixture's budget is scaled with the build: -race inflates every wait it
		// has to observe, and 100ms of wall clock is a red herring under it. The
		// product's Config default is untouched.
		PollIntervalMs: 10, ExactProbeAfterMs: 20, IdleSilenceMs: 50, HandoffGraceMs: 10, PromptTailGraceMs: 0, TimeoutMs: scaledMillis(100),
		DisposeGraceMs: 20,
	}
	if mutate != nil {
		mutate(&c)
	}
	return c
}

func initialize(t *testing.T, session *LocalPtySession, term *fakeTerminal) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- session.Initialize(nil) }()
	time.Sleep(5 * time.Millisecond)
	term.emitData("\x1b]133;D;0\x07dsh> ")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("initialize: %v", err)
		}
	case <-time.After(scaledWallClock(3 * time.Second)):
		t.Fatal("initialize did not settle")
	}
}

func startSend(t *testing.T, session *LocalPtySession, request terminal.TerminalSendRequest) terminal.TerminalSendOperation {
	t.Helper()
	operation, err := session.StartSend(request)
	if err != nil {
		t.Fatalf("StartSend: %v", err)
	}
	return operation
}

type sendOutcome struct {
	result terminal.TerminalSendResult
	err    error
}

func watch(operation terminal.TerminalSendOperation) chan sendOutcome {
	ch := make(chan sendOutcome, 1)
	go func() {
		result, err := operation.Done()
		ch <- sendOutcome{result, err}
	}()
	return ch
}

func await(t *testing.T, ch chan sendOutcome) sendOutcome {
	t.Helper()
	select {
	case outcome := <-ch:
		return outcome
	case <-time.After(scaledWallClock(5 * time.Second)):
		t.Fatal("send did not settle")
		return sendOutcome{}
	}
}

func expectPending(t *testing.T, ch chan sendOutcome) {
	t.Helper()
	select {
	case outcome := <-ch:
		t.Fatalf("send settled early: %+v", outcome)
	default:
	}
}

// eventually polls cond until it holds. The poll window is an observation
// budget of the harness, not a product deadline, so the -race build scales it
// (race_enabled_test.go): a case that reorders real timers and goroutines has
// to survive the detector, and a starved machine, without turning scheduling
// delay into a semantic failure.
func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(scaledWallClock(3 * time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func closeSession(t *testing.T, session *LocalPtySession) {
	t.Helper()
	if err := session.Close("test cleanup"); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func contains(list []string, item string) bool {
	for _, entry := range list {
		if entry == item {
			return true
		}
	}
	return false
}

func TestPollsStartupAndBoundsScrollback(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	done := make(chan error, 1)
	go func() { done <- session.Initialize(nil) }()
	time.Sleep(20 * time.Millisecond)
	term.emitData(strings.Repeat("x", 200) + "\x1b]133;D;0\x07dsh> ")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	read := session.Read(terminal.TerminalReadRequest{})
	if read.Text != strings.Repeat("x", 59)+"dsh> " || !read.Truncated {
		t.Fatalf("read %+v", read)
	}
}

func TestCapturesPromptMotdWritesSubmitAndSettlesExactStdinWaits(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.IdleSilenceMs, c.TimeoutMs = 500, 2000 }))
	defer closeSession(t, session)
	initialize(t, session, term)
	if session.Motd() != "dsh> " {
		t.Fatalf("motd %q", session.Motd())
	}
	term.setWaiting(true)
	operation := startSend(t, session, terminal.TerminalSendRequest{Text: "python3", Submit: true})
	ch := watch(operation)
	eventually(t, func() bool { return len(term.snapshotWrites()) == 1 })
	if w := term.snapshotWrites(); w[0] != "python3\r" {
		t.Fatalf("writes %q", w)
	}
	pgid := 789
	term.setPgid(&pgid)
	term.emitData("Python\r\n>>> ")
	outcome := await(t, ch)
	if outcome.err != nil || outcome.result.WaitReason != terminal.WaitStdinRead || outcome.result.Viewport != "Python\n>>> " || outcome.result.SessionStatus.Kind != "running" {
		t.Fatalf("outcome %+v", outcome)
	}
	if operation.Cancel() {
		t.Fatal("cancel after settle returned true")
	}
}

func TestDoesNotReusePreWriteStdinWait(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.IdleSilenceMs, c.TimeoutMs = 1000, 3000 }))
	defer closeSession(t, session)
	initialize(t, session, term)
	term.setWaiting(true)
	ch := watch(startSend(t, session, terminal.TerminalSendRequest{Text: "echo ready", Submit: true}))
	time.Sleep(60 * time.Millisecond)
	expectPending(t, ch)
	term.setWaiting(false)
	time.Sleep(40 * time.Millisecond)
	expectPending(t, ch)
	term.setWaiting(true)
	if outcome := await(t, ch); outcome.result.WaitReason != terminal.WaitStdinRead {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestDistinguishesInferredIdleTimeoutExitSignalAndOperationReads(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.IdleSilenceMs, c.TimeoutMs = 200, 600 }))
	initialize(t, session, term)
	term.setPgid(nil)

	inferred := startSend(t, session, terminal.TerminalSendRequest{Text: "sleep"})
	ch := watch(inferred)
	term.emitData("working")
	if got := inferred.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "working"}) {
		t.Fatalf("readOutput %+v", got)
	}
	if outcome := await(t, ch); outcome.result.WaitReason != terminal.WaitInferredIdle {
		t.Fatalf("inferred %+v", outcome)
	}

	timeout := watch(startSend(t, session, terminal.TerminalSendRequest{Text: "blocked"}))
	for range 5 {
		time.Sleep(100 * time.Millisecond)
		term.emitData(".")
	}
	if outcome := await(t, timeout); outcome.result.WaitReason != terminal.WaitTimeout {
		t.Fatalf("timeout %+v", outcome)
	}

	exiting := watch(startSend(t, session, terminal.TerminalSendRequest{Text: "exit", Submit: true}))
	term.emitExit(nil, "SIGKILL")
	outcome := await(t, exiting)
	status := outcome.result.SessionStatus
	if outcome.result.WaitReason != terminal.WaitSessionExit || status.Kind != "exited" || status.ExitCode != nil || status.Signal == nil || *status.Signal != "SIGKILL" {
		t.Fatalf("exit %+v", outcome)
	}
	_, err := session.StartSend(terminal.TerminalSendRequest{})
	var terr *terminal.TerminalError
	if !errors.As(err, &terr) || terr.Code != terminal.SESSION_EXITED || !strings.Contains(err.Error(), "has exited") {
		t.Fatalf("startSend after exit: %v", err)
	}
}

func TestCancelsWithForegroundSIGINTObservesSignalAndContainsWriteFailures(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)

	signal, cancel := context.WithCancel(context.Background())
	operation := startSend(t, session, terminal.TerminalSendRequest{Text: "sleep", Submit: true, Signal: signal})
	ch := watch(operation)
	if _, err := session.StartSend(terminal.TerminalSendRequest{Text: "again", Submit: true}); err == nil || !strings.Contains(err.Error(), "active send") {
		t.Fatalf("second send: %v", err)
	}
	cancel()
	eventually(t, func() bool { return contains(term.snapshotGroups(), "456:SIGINT") })
	if contains(term.snapshotWrites(), "\x03") {
		t.Fatal("wrote ^C")
	}
	term.emitData("\x1b]133;D;130\x07dsh> ")
	await(t, ch)

	aborted, abort := context.WithCancel(context.Background())
	abort()
	_, err := session.StartSend(terminal.TerminalSendRequest{Signal: aborted})
	var named interface{ ErrorName() string }
	if err == nil || !strings.Contains(err.Error(), "aborted before write") || !errors.As(err, &named) || named.ErrorName() != "AbortError" {
		t.Fatalf("pre-aborted: %v", err)
	}

	term.mu.Lock()
	term.throwWrite = true
	term.mu.Unlock()
	failed := await(t, watch(startSend(t, session, terminal.TerminalSendRequest{Text: "x"})))
	if failed.err == nil || failed.err.Error() != "write failed" {
		t.Fatalf("write failure: %+v", failed)
	}
	term.mu.Lock()
	term.throwWrite = false
	term.mu.Unlock()
}

func TestSignalsOnlyAfterAnInFlightProviderWriteLands(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)
	gate := make(chan struct{})
	entered := make(chan struct{})
	term.writeFn = func(string) error { close(entered); <-gate; return nil }
	operation := startSend(t, session, terminal.TerminalSendRequest{Text: "must be interrupted", Submit: true})
	ch := watch(operation)
	<-entered
	if !operation.Cancel() {
		t.Fatal("cancel returned false")
	}
	time.Sleep(20 * time.Millisecond)
	if len(term.snapshotGroups()) != 0 {
		t.Fatal("signalled before the write landed")
	}
	close(gate)
	eventually(t, func() bool { return contains(term.snapshotGroups(), "456:SIGINT") })
	term.emitData("\x1b]133;D;130\x07dsh> ")
	await(t, ch)
}

func TestDoesNotSignalWhenACancelledProviderWriteRejects(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)
	gate := make(chan struct{})
	entered := make(chan struct{})
	term.writeFn = func(string) error { close(entered); <-gate; return errors.New("write failed after cancellation") }
	operation := startSend(t, session, terminal.TerminalSendRequest{Text: "rejected write", Submit: true})
	ch := watch(operation)
	<-entered
	if !operation.Cancel() {
		t.Fatal("cancel returned false")
	}
	close(gate)
	if outcome := await(t, ch); outcome.err == nil || outcome.err.Error() != "write failed after cancellation" {
		t.Fatalf("outcome %+v", outcome)
	}
	if len(term.snapshotGroups()) != 0 {
		t.Fatal("signalled after rejected write")
	}
	term.writeFn = nil
	next := await(t, watch(startSend(t, session, terminal.TerminalSendRequest{})))
	if next.result.WaitReason != terminal.WaitInferredIdle {
		t.Fatalf("next %+v", next)
	}
}

func TestKeepsWaitingForDelayedPromptTailUpToPromptTailGrace(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.PromptTailGraceMs, c.TimeoutMs = 400, 2000 }))
	defer closeSession(t, session)
	initialize(t, session, term)
	ch := watch(startSend(t, session, terminal.TerminalSendRequest{Text: "slow-render", Submit: true}))
	eventually(t, func() bool { return len(term.snapshotWrites()) == 1 })
	term.emitData("\x1b]133;D;0\x07")
	time.Sleep(100 * time.Millisecond)
	expectPending(t, ch)
	term.emitData("dsh> ")
	if outcome := await(t, ch); outcome.result.WaitReason != terminal.WaitStdinRead {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestPromptTailGraceZeroAndInvalidatedTailUsePlainSilenceBound(t *testing.T) {
	for _, tc := range []struct {
		name  string
		grace float64
		data  []string
	}{
		{"zero grace", 0, []string{"\x1b]133;D;0\x07"}},
		{"invalidated tail", 2000, []string{"\x1b]133;D;0\x07dsh> ", "partial output"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term := newFakeTerminal()
			session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.PromptTailGraceMs, c.TimeoutMs = tc.grace, 1000 }))
			defer closeSession(t, session)
			initialize(t, session, term)
			ch := watch(startSend(t, session, terminal.TerminalSendRequest{Text: "cmd", Submit: true}))
			eventually(t, func() bool { return len(term.snapshotWrites()) == 1 })
			for _, data := range tc.data {
				term.emitData(data)
			}
			if outcome := await(t, ch); outcome.result.WaitReason != terminal.WaitInferredIdle {
				t.Fatalf("outcome %+v", outcome)
			}
		})
	}
}

func TestStartupSilenceIsNotReadinessAndStartupTimesOut(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.TimeoutMs = 400 }))
	defer closeSession(t, session)
	done := make(chan error, 1)
	go func() { done <- session.Initialize(nil) }()
	time.Sleep(120 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("startup settled on silence: %v", err)
	default:
	}
	term.emitData("\x1b]133;D;0\x07dsh> ")
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	timeoutTerm := newFakeTerminal()
	timeoutSession := NewLocalPtySession(timeoutTerm, sessionConfig(nil))
	defer closeSession(t, timeoutSession)
	err := timeoutSession.Initialize(nil)
	var terr *terminal.TerminalError
	if !errors.As(err, &terr) || terr.Code != terminal.STARTUP_TIMEOUT || !strings.Contains(err.Error(), "startup timeout") {
		t.Fatalf("startup timeout: %v", err)
	}
}

func TestStartupPreservesCallerAbortReason(t *testing.T) {
	term := newFakeTerminal()
	term.setPgid(nil)
	session := NewLocalPtySession(term, sessionConfig(nil))
	// The unresolvable-foreground SIGINT is a transport failure (DSH), which
	// close then reports; only quiescence matters here.
	defer func() { _ = session.Close("test cleanup") }()
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("startup cancelled")
	done := make(chan error, 1)
	go func() { done <- session.Initialize(signal) }()
	time.Sleep(5 * time.Millisecond)
	cancel(reason)
	if err := <-done; err != reason {
		t.Fatalf("got %v", err)
	}
}

func TestSignalsVerifiedGroupsAndRefusesShellHardKill(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	if got, err := session.Signal("SIGINT"); err != nil || got != (terminal.TerminalSignalResult{Delivered: true, TargetPgid: 456}) {
		t.Fatalf("signal %+v %v", got, err)
	}
	pid := 123
	term.setPgid(&pid)
	if _, err := session.Signal("SIGKILL"); err == nil || !strings.Contains(err.Error(), "terminate the terminal session") {
		t.Fatalf("SIGKILL %v", err)
	}
	term.setPgid(nil)
	if _, err := session.Signal("SIGTERM"); err == nil || !strings.Contains(err.Error(), "cannot resolve") {
		t.Fatalf("SIGTERM %v", err)
	}
}

func TestClosesIdempotentlyAndRejectsNewWork(t *testing.T) {
	term := newFakeTerminal()
	term.throwKill = true
	session := NewLocalPtySession(term, sessionConfig(nil))
	err := session.Close("test")
	if err == nil || err.Error() != "PTY cleanup failed (test)" {
		t.Fatalf("close %v", err)
	}
	var terr *terminal.TerminalError
	if _, err := session.StartSend(terminal.TerminalSendRequest{}); !errors.As(err, &terr) || terr.Code != terminal.SESSION_CLOSING {
		t.Fatalf("startSend %v", err)
	}
	if _, err := session.Signal("SIGTERM"); !errors.As(err, &terr) || terr.Code != terminal.SESSION_CLOSING {
		t.Fatalf("signal %v", err)
	}
	term.mu.Lock()
	term.throwKill = false
	term.mu.Unlock()
	closeSession(t, session)
}

func TestReportsCleanupFailureAndPermitsRetry(t *testing.T) {
	term := newFakeTerminal()
	term.autoExitOnKill = false
	cause := errors.New("terminal cleanup failed; surviving pids: 456")
	term.terminateError = cause
	session := NewLocalPtySession(term, sessionConfig(nil))
	err := session.Close("survivor")
	if err == nil || err.Error() != "PTY cleanup failed (survivor)" || !errors.Is(err, cause) || len(term.kills) != 0 {
		t.Fatalf("close %v", err)
	}
	term.mu.Lock()
	term.terminateError, term.autoExitOnKill = nil, true
	term.mu.Unlock()
	if err := session.Close("retry"); err != nil {
		t.Fatal(err)
	}
	if len(term.kills) != 1 {
		t.Fatalf("kills %v", term.kills)
	}
}

func TestSettlesActiveSendAsSessionExitWhenClosedMidOperation(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.DisposeGraceMs = 50 }))
	initialize(t, session, term)
	ch := watch(startSend(t, session, terminal.TerminalSendRequest{Text: "run", Submit: true}))
	term.emitData("\x1b]133;D;0\x07dsh> ")
	term.mu.Lock()
	term.autoExitOnKill = false
	term.mu.Unlock()
	closing := make(chan error, 1)
	go func() { closing <- session.Close("mid-send") }()
	time.Sleep(20 * time.Millisecond)
	term.emitExit(nil, "SIGTERM")
	if outcome := await(t, ch); outcome.result.WaitReason != terminal.WaitSessionExit {
		t.Fatalf("outcome %+v", outcome)
	}
	if err := <-closing; err != nil {
		t.Fatal(err)
	}
}

func TestReadPaginationAndBounds(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.ScrollbackLines, c.ScrollbackMaxBytes, c.MaxReadBytes = 3, 12, 6 }))
	defer closeSession(t, session)
	if read := session.Read(terminal.TerminalReadRequest{}); read.Text != "" {
		t.Fatalf("empty read %+v", read)
	}
	initialize(t, session, term)
	ch := watch(startSend(t, session, terminal.TerminalSendRequest{}))
	term.emitData("一\n二\n三\n四")
	if outcome := await(t, ch); !outcome.result.Truncated {
		t.Fatalf("outcome %+v", outcome)
	}
	offset, count := 0, 3
	page := session.Read(terminal.TerminalReadRequest{Offset: &offset, Count: &count})
	if len(page.Text) > 6 || !page.Truncated {
		t.Fatalf("page %+v", page)
	}
	far := 999
	if read := session.Read(terminal.TerminalReadRequest{Offset: &far}); read.Text != "" || read.LineBegin != 999 || read.LineEnd != 999 {
		t.Fatalf("far %+v", read)
	}
	negative, zero := -1, 0
	if err := ValidateReadRequest(terminal.TerminalReadRequest{Offset: &negative}); err == nil || !strings.Contains(err.Error(), "offset") {
		t.Fatal(err)
	}
	if err := ValidateReadRequest(terminal.TerminalReadRequest{Count: &zero}); err == nil || !strings.Contains(err.Error(), "count") {
		t.Fatal(err)
	}
}

func TestReplacesInvalidUTF8(t *testing.T) {
	var d utf8Stream
	got := d.decode([]byte{'a', 0xff, 'b', 0xe7}, false) + d.decode([]byte{0x95}, false) + d.decode([]byte{0x8c}, false) + d.decode([]byte{0xe7}, true)
	if got != "a�b界�" {
		t.Fatalf("got %q", got)
	}
}

// --- session-buffer.spec.ts ---

func bufferSession(mutate func(*Config)) (*fakeTerminal, *LocalPtySession) {
	c := Config{
		BackendType: "shell", ShellDialect: "bash", ShellPath: "/bin/bash", Rows: 24, Cols: 80,
		ScrollbackLines: 10000, ScrollbackMaxBytes: 4 * 1024 * 1024, MaxReadBytes: 256 * 1024,
		PollIntervalMs: 60000, ExactProbeAfterMs: 60000, IdleSilenceMs: 60000,
		HandoffGraceMs: 60000, TimeoutMs: 60000, DisposeGraceMs: 60000,
	}
	if mutate != nil {
		mutate(&c)
	}
	term := newFakeTerminal()
	term.setPgid(nil)
	return term, NewLocalPtySession(term, c)
}

func TestBufferRetainsExactTailAcrossDefaultScrollbackLimit(t *testing.T) {
	const limit = 4 * 1024 * 1024
	term, session := bufferSession(func(c *Config) { c.MaxReadBytes = limit })
	operation := startSend(t, session, terminal.TerminalSendRequest{})
	ch := watch(operation)
	chunk := strings.Repeat("a", 4096)
	for range limit / len(chunk) {
		term.emitData(chunk)
	}
	if read := session.Read(terminal.TerminalReadRequest{}); read != (terminal.TerminalReadResult{Text: strings.Repeat("a", limit), TotalLines: 1, LineBegin: 0, LineEnd: 1}) {
		t.Fatalf("read len %d truncated %v", len(read.Text), read.Truncated)
	}
	term.emitData("界😀TAIL")
	retained := strings.Repeat("a", limit-11) + "界😀TAIL"
	if read := session.Read(terminal.TerminalReadRequest{}); read != (terminal.TerminalReadResult{Text: retained, TotalLines: 1, LineBegin: 0, LineEnd: 1, Truncated: true}) {
		t.Fatal("retained tail mismatch")
	}
	if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{Delta: retained, Truncated: true}) {
		t.Fatal("operation delta mismatch")
	}
	if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{}) {
		t.Fatalf("second delta %+v", got)
	}
	term.emitData("é")
	if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "é"}) {
		t.Fatalf("é delta %+v", got)
	}
	term.emitData("done")
	zero := 0
	term.emitExit(&zero, "")
	outcome := await(t, ch)
	if outcome.result.Viewport != "done" || outcome.result.WaitReason != terminal.WaitSessionExit || !outcome.result.Truncated ||
		outcome.result.SessionStatus.Kind != "exited" || *outcome.result.SessionStatus.ExitCode != 0 || outcome.result.SessionStatus.Signal != nil {
		t.Fatalf("outcome %+v", outcome)
	}
	if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "done"}) {
		t.Fatalf("final delta %+v", got)
	}
}

func TestBufferCountsTrailingEmptyLinesAndKeepsTruncationSticky(t *testing.T) {
	term, session := bufferSession(func(c *Config) { c.ScrollbackLines, c.ScrollbackMaxBytes, c.MaxReadBytes = 3, 64, 64 })
	defer closeSession(t, session)
	term.emitData("a\nb\n")
	if read := session.Read(terminal.TerminalReadRequest{}); read != (terminal.TerminalReadResult{Text: "a\nb\n", TotalLines: 3, LineEnd: 3}) {
		t.Fatalf("read %+v", read)
	}
	term.emitData("\n")
	if read := session.Read(terminal.TerminalReadRequest{}); read != (terminal.TerminalReadResult{Text: "b\n\n", TotalLines: 3, LineEnd: 3, Truncated: true}) {
		t.Fatalf("read %+v", read)
	}
	one, two, three := 1, 2, 3
	if read := session.Read(terminal.TerminalReadRequest{Count: &one}); read != (terminal.TerminalReadResult{Text: "", TotalLines: 3, Truncated: true}) {
		t.Fatalf("read %+v", read)
	}
	if read := session.Read(terminal.TerminalReadRequest{Offset: &two, Count: &one}); read.Text != "b" {
		t.Fatalf("read %+v", read)
	}
	if read := session.Read(terminal.TerminalReadRequest{Offset: &three}); !read.Truncated {
		t.Fatalf("read %+v", read)
	}
	term.emitData("c")
	if read := session.Read(terminal.TerminalReadRequest{}); read.Text != "b\n\nc" || !read.Truncated {
		t.Fatalf("read %+v", read)
	}
}

func TestBufferDecodesSplitUTF8AndBoundsOversizedChunk(t *testing.T) {
	term, session := bufferSession(func(c *Config) { c.ScrollbackMaxBytes, c.MaxReadBytes = 11, 11 })
	operation := startSend(t, session, terminal.TerminalSendRequest{})
	ch := watch(operation)
	term.emitData("abc")
	encoded := []byte("界😀éz")
	term.emitBytes(encoded[:5])
	term.emitBytes(encoded[5:7])
	term.emitBytes(encoded[7:])
	if read := session.Read(terminal.TerminalReadRequest{}); read.Text != "c界😀éz" {
		t.Fatalf("read %q", read.Text)
	}
	if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "c界😀éz", Truncated: true}) {
		t.Fatalf("delta %+v", got)
	}
	term.emitData(strings.Repeat("界😀", 1000) + "éEND")
	if read := session.Read(terminal.TerminalReadRequest{}); read.Text != "😀éEND" {
		t.Fatalf("read %q", read.Text)
	}
	if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "😀éEND", Truncated: true}) {
		t.Fatalf("delta %+v", got)
	}
	term.emitData("ok")
	zero := 0
	term.emitExit(&zero, "")
	if outcome := await(t, ch); outcome.result.Viewport != "ok" {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestBufferResetsOperationTruncationIndependently(t *testing.T) {
	term, session := bufferSession(func(c *Config) { c.ScrollbackMaxBytes, c.MaxReadBytes = 128, 5 })
	operation := startSend(t, session, terminal.TerminalSendRequest{})
	ch := watch(operation)
	for range 4 {
		term.emitData("123456")
		if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "23456", Truncated: true}) {
			t.Fatalf("delta %+v", got)
		}
		if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{}) {
			t.Fatalf("delta %+v", got)
		}
		term.emitData("é")
		if got := operation.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "é"}) {
			t.Fatalf("delta %+v", got)
		}
	}
	zero := 0
	term.emitExit(&zero, "")
	outcome := await(t, ch)
	if outcome.result.Viewport != "" || outcome.result.Truncated || outcome.result.WaitReason != terminal.WaitSessionExit {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestBufferRetainsTinyChunksThroughRollovers(t *testing.T) {
	const limit = 5000
	b := newBoundedTextBuffer(limit, 0)
	text := strings.Repeat("0123456789", 1000)
	for i := range len(text) {
		b.append(text[i : i+1])
		switch i + 1 {
		case 1, 4096, 4097, 5000, 5001, 8193, len(text):
			got, truncated := b.snapshot()
			if got != text[max(0, i+1-limit):i+1] || truncated != (i+1 > limit) {
				t.Fatalf("at %d: len %d truncated %v", i+1, len(got), truncated)
			}
		}
	}
	if got := b.consume(); got != (terminal.TerminalSendRead{Delta: text[len(text)-limit:], Truncated: true}) {
		t.Fatal("consume mismatch")
	}
	if got := b.consume(); got != (terminal.TerminalSendRead{}) {
		t.Fatalf("consume %+v", got)
	}
}
