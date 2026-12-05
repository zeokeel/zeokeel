// Port of the terminal-protocol cases of DSH
// packages/terminal/terminal-bash/tests/session.spec.ts: the emulator's
// replies must reach the shell before caller input and before readiness
// settles, and a send keeps ownership while a reply is being drained.
//
// DSH drives these with fake timers and a recording emulator double; the Go
// port drives the same paths with real timers plus gates on the provider
// write/inspection, so the interleavings are deterministic without a fake
// clock.

package terminalbash

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// setWriteFn installs a provider-write override (DSH `terminal.write = ...`).
func (t *fakeTerminal) setWriteFn(fn func(string) error) {
	t.mu.Lock()
	t.writeFn = fn
	t.mu.Unlock()
}

// setInspectFn installs a foreground-inspection override.
func (t *fakeTerminal) setInspectFn(fn func() (*subprocess.TerminalForeground, error)) {
	t.mu.Lock()
	t.inspectFn = fn
	t.mu.Unlock()
}

// recordWrite appends to the recorded writes without going through Write.
func (t *fakeTerminal) recordWrite(data string) {
	t.mu.Lock()
	t.writes = append(t.writes, data)
	t.mu.Unlock()
}

// gateWrite records every write immediately and holds each terminal-protocol
// reply (DSH's chunked reply write) until the returned channel is closed.
func gateWrite(t *fakeTerminal) chan struct{} {
	release := make(chan struct{})
	t.setWriteFn(func(data string) error {
		t.recordWrite(data)
		if strings.HasPrefix(data, "\x1b[") {
			<-release
		}
		return nil
	})
	return release
}

func gatedInspection(ready <-chan struct{}, foreground *subprocess.TerminalForeground) func() (*subprocess.TerminalForeground, error) {
	return func() (*subprocess.TerminalForeground, error) {
		<-ready
		return foreground, nil
	}
}

// waitForSend blocks until the session holds an active send, so emitting output
// afterwards exercises the send path rather than the idle reader (DSH's
// single-threaded startSend makes this ordering implicit).
func waitForSend(t *testing.T, session *LocalPtySession) {
	t.Helper()
	eventually(t, func() bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return session.active != nil
	})
}

func foregroundAt(pgid int, waiting bool) *subprocess.TerminalForeground {
	return &subprocess.TerminalForeground{ProcessGroupID: pgid, InputWaiting: waiting}
}

// TestAnswersSplitCursorQueryBeforeReadiness pins that a DSR split across
// output chunks is answered, and that the reply's provider write settling is
// part of readiness: startup does not complete while the reply is in flight.
func TestAnswersSplitCursorQueryBeforeReadiness(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	release := gateWrite(term)

	done := make(chan error, 1)
	go func() { done <- session.Initialize(nil) }()
	waitForSend(t, session)
	term.emitData("\x1b]133;D;0\x07dsh> \x1b[")
	term.emitData("6n")
	eventually(t, func() bool { return contains(term.snapshotWrites(), "\x1b[1;6R") })

	select {
	case err := <-done:
		t.Fatalf("startup settled while the reply was pending: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("initialize: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not settle after the reply")
	}
	if motd := session.Motd(); motd != "dsh> " {
		t.Fatalf("motd %q", motd)
	}
}

// TestDrainsRepliesBeforeCallerInput pins the write order: a reply that is
// already being written when a send starts must finish before caller input.
func TestDrainsRepliesBeforeCallerInput(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)

	// Writes are recorded at entry; a reply write holds the provider until
	// released, so caller input cannot land in between.
	var mu sync.Mutex
	var writes []string
	gate := make(chan struct{})
	term.setWriteFn(func(data string) error {
		mu.Lock()
		writes = append(writes, data)
		mu.Unlock()
		if strings.HasPrefix(data, "\x1b[") {
			<-gate
		}
		return nil
	})

	term.emitData("\x1b[6n")
	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(writes) == 1 && writes[0] == "\x1b[1;6R"
	})
	operation := startSend(t, session, terminal.TerminalSendRequest{Text: "caller input", Submit: true})
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	before := append([]string(nil), writes...)
	mu.Unlock()
	if len(before) != 1 {
		t.Fatalf("caller input overtook the reply: %q", before)
	}
	close(gate)

	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, write := range writes {
			if write == "caller input\r" {
				return true
			}
		}
		return false
	})
	mu.Lock()
	order := append([]string(nil), writes...)
	mu.Unlock()
	if len(order) != 2 || order[0] != "\x1b[1;6R" || order[1] != "caller input\r" {
		t.Fatalf("write order %q", order)
	}
	term.emitData("\x1b]133;D;0\x07dsh> ")
	if outcome := await(t, watch(operation)); outcome.err != nil || outcome.result.WaitReason != terminal.WaitStdinRead {
		t.Fatalf("outcome %+v", outcome)
	}
}

// TestResamplesForegroundAfterProtocolActivity pins that a foreground
// inspection which raced a reply is repeated before readiness is decided.
func TestResamplesForegroundAfterProtocolActivity(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)

	ready := make(chan struct{})
	var mu sync.Mutex
	inspections := 0
	term.setInspectFn(func() (*subprocess.TerminalForeground, error) {
		mu.Lock()
		inspections++
		count := inspections
		mu.Unlock()
		if count == 1 {
			<-ready // hold the first inspection while output produces a reply
		}
		return foregroundAt(456, true), nil
	})
	release := gateWrite(term)

	operation := startSend(t, session, terminal.TerminalSendRequest{Text: "caller input", Submit: true})
	term.emitData("\x1b[6n")
	eventually(t, func() bool { return contains(term.snapshotWrites(), "\x1b[1;6R") })
	close(ready)
	close(release)

	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return inspections >= 2
	})
	term.emitData("\x1b]133;D;0\x07dsh> ")
	if outcome := await(t, watch(operation)); outcome.err != nil || outcome.result.WaitReason != terminal.WaitStdinRead {
		t.Fatalf("outcome %+v", outcome)
	}
}

// TestRetainsOwnershipWhileAFailedInspectionDrainsAReply pins that the send
// slot stays taken while a reply is drained after an inspection failure, and
// that the failure is the operation's error.
//
// The case deliberately holds the reply write open until the inspection has
// failed, so the send's own deadline is not part of the interleaving: it is set
// well outside the case's observation window (scaled with the build, product
// default untouched) so that a slow machine cannot settle the operation as a
// timeout and turn a scheduling delay into an ownership verdict. What the case
// asserts is unchanged: the inspection failure is the operation's error.
func TestRetainsOwnershipWhileAFailedInspectionDrainsAReply(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(func(c *Config) { c.TimeoutMs = scaledMillis(2000) }))
	defer closeSession(t, session)
	initialize(t, session, term)

	ready := make(chan struct{})
	term.setInspectFn(func() (*subprocess.TerminalForeground, error) {
		<-ready
		return nil, errors.New("inspection failed with reply pending")
	})
	release := gateWrite(term)

	operation := startSend(t, session, terminal.TerminalSendRequest{Text: "caller input", Submit: true})
	term.emitData("\x1b[6n")
	eventually(t, func() bool { return contains(term.snapshotWrites(), "\x1b[1;6R") })
	close(ready)
	eventually(t, func() bool {
		_, err := session.StartSend(terminal.TerminalSendRequest{Text: "successor", Submit: true})
		return err != nil
	})
	close(release)
	if _, err := session.StartSend(terminal.TerminalSendRequest{Text: "successor", Submit: true}); err == nil {
		t.Fatal("a successor send took over while the failed reply drained")
	}
	outcome := await(t, watch(operation))
	if outcome.err == nil || !strings.Contains(outcome.err.Error(), "inspection failed with reply pending") {
		t.Fatalf("outcome %+v: the failed inspection must settle the operation (a send deadline settling it instead means the case held the drain past its own budget, not that ownership leaked)", outcome)
	}
}

// TestRetainsATimedOutSendUntilItsReplySettles pins that a timeout settles the
// operation but keeps the slot while the reply write is still pending.
func TestRetainsATimedOutSendUntilItsReplySettles(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)

	release := gateWrite(term)
	operation := startSend(t, session, terminal.TerminalSendRequest{})
	term.emitData("\x1b[6n")
	eventually(t, func() bool { return contains(term.snapshotWrites(), "\x1b[1;6R") })

	outcome := await(t, watch(operation))
	if outcome.err != nil || outcome.result.WaitReason != terminal.WaitTimeout {
		t.Fatalf("outcome %+v", outcome)
	}
	if _, err := session.StartSend(terminal.TerminalSendRequest{Text: "successor", Submit: true}); err == nil {
		t.Fatal("the timed-out send released its slot with the reply pending")
	}
	close(release)
	eventually(t, func() bool {
		successor, err := session.StartSend(terminal.TerminalSendRequest{})
		if err != nil {
			return false
		}
		successor.Cancel()
		return true
	})
}

// TestContainsProtocolResponseFailures pins that a failed reply write is a
// transport failure: the operation fails and the session is exited.
func TestContainsProtocolResponseFailures(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	term.mu.Lock()
	term.throwWrite = true
	term.mu.Unlock()

	operation := startSend(t, session, terminal.TerminalSendRequest{})
	term.emitData("\x1b[6n")
	outcome := await(t, watch(operation))
	if outcome.err == nil || !strings.Contains(outcome.err.Error(), "write failed") {
		t.Fatalf("outcome %+v", outcome)
	}
	if status := session.Status(); status.Kind != "exited" {
		t.Fatalf("status %+v", status)
	}
	// Close reports the transport failure, as DSH's closeOnce rethrows it.
	if err := session.Close("test cleanup"); err == nil || !strings.Contains(err.Error(), "write failed") {
		t.Fatalf("close: %v", err)
	}
}

// TestIgnoresProtocolFailuresAfterClosingStarts pins that a reply write that
// fails once the session is closing does not turn into a transport failure.
func TestIgnoresProtocolFailuresAfterClosingStarts(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)
	session.mu.Lock()
	session.closing = true
	session.mu.Unlock()
	term.mu.Lock()
	term.throwWrite = true
	term.mu.Unlock()

	term.emitData("\x1b[6n")
	eventually(t, func() bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return session.protoEmulator == 0 && session.protoResponses == 0
	})
	session.mu.Lock()
	session.closing = false
	session.mu.Unlock()
	if status := session.Status(); status.Kind != "running" {
		t.Fatalf("status %+v", status)
	}
}

// TestCloseStopsProtocolWork pins that closing the session drops queued parse
// work and reports the provider failure that terminate produced.
func TestCloseStopsProtocolWork(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	initialize(t, session, term)
	session.mu.Lock()
	session.queueProtocolData("output\x1b[6n")
	session.closeProtocol()
	queued := len(session.protoData)
	pending := session.protocolWorkPending()
	session.mu.Unlock()
	if queued != 0 || pending {
		t.Fatalf("queued %d pending %v after closeProtocol", queued, pending)
	}
	if err := session.Close("test cleanup"); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// TestDrainProtocolWaitsForQueuedReplies pins the drain contract directly: it
// returns only after the reply write finished.
func TestDrainProtocolWaitsForQueuedReplies(t *testing.T) {
	term := newFakeTerminal()
	session := NewLocalPtySession(term, sessionConfig(nil))
	defer closeSession(t, session)
	initialize(t, session, term)
	release := gateWrite(term)

	session.mu.Lock()
	session.queueProtocolData("\x1b[6n")
	session.mu.Unlock()
	eventually(t, func() bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return session.protoResponses > 0
	})
	drained := make(chan struct{})
	go func() { session.drainTerminalProtocol(); close(drained) }()
	select {
	case <-drained:
		t.Fatal("drain returned while the reply write was pending")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not return after the reply write")
	}
	if writes := term.snapshotWrites(); len(writes) != 1 || writes[0] != "\x1b[1;6R" {
		t.Fatalf("writes %q", writes)
	}
}
