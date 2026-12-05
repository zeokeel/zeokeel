// Port of DSH packages/sdk/client/tests/dispose.spec.ts: deterministic ladder
// coverage against a scriptable fake child, so each escalation tier's timing is
// driven exactly (client_test.go also exercises the same ladder against a real
// subprocess end to end).

package sdkclient

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// lethalTrigger is what fells a scripted fake child.
type lethalTrigger string

// Scripted lethal triggers.
const (
	triggerEOF     lethalTrigger = "eof"
	triggerSIGTERM lethalTrigger = "SIGTERM"
	triggerSIGKILL lethalTrigger = "SIGKILL"
)

// fakeChildScript scripts one fake child.
type fakeChildScript struct {
	// diesOn is the one trigger that exits the child; omitted means only
	// SIGKILL fells it (SIGKILL is always lethal).
	diesOn lethalTrigger
	// delayMs is the delay between the lethal trigger and the exit edge.
	delayMs int
	// synchronousExit completes the exit inside the triggering call.
	synchronousExit bool
	// noStdin models a child spawned without a stdin pipe.
	noStdin bool
	// forceResult is the forced kill's acceptance when it does not fell the
	// child (default accepted).
	forceResult *bool
	// forceError is the forced kill's error (Go's Process.Kill returns instead
	// of emitting).
	forceError error
	// forceNoExit models a stubbed kill that never fells the child.
	forceNoExit bool
}

// fakeChild is the scriptable stand-in for a spawned runtime process.
type fakeChild struct {
	script fakeChildScript

	mu         sync.Mutex
	exited     bool
	exitedCh   chan struct{}
	closedOnce sync.Once
	stdinEnded bool
	kills      []lethalTrigger
}

// newFakeChild builds one scripted child.
func newFakeChild(script fakeChildScript) *fakeChild {
	return &fakeChild{script: script, exitedCh: make(chan struct{})}
}

// hasExited implements disposalChild.
func (c *fakeChild) hasExited() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exited
}

// closeStdin implements disposalChild.
func (c *fakeChild) closeStdin() {
	if c.script.noStdin {
		return
	}
	c.mu.Lock()
	c.stdinEnded = true
	c.mu.Unlock()
	c.maybeDie(triggerEOF)
}

// signalGraceful implements disposalChild.
func (c *fakeChild) signalGraceful() error {
	c.mu.Lock()
	c.kills = append(c.kills, triggerSIGTERM)
	c.mu.Unlock()
	c.maybeDie(triggerSIGTERM)
	return nil
}

// forceKill implements disposalChild.
func (c *fakeChild) forceKill() (bool, error) {
	if c.script.forceError != nil {
		return false, c.script.forceError
	}
	c.mu.Lock()
	c.kills = append(c.kills, triggerSIGKILL)
	c.mu.Unlock()
	if !c.script.forceNoExit {
		c.maybeDie(triggerSIGKILL)
	}
	accepted := true
	if c.script.forceResult != nil {
		accepted = *c.script.forceResult
	}
	return accepted, nil
}

// exitEdge implements disposalChild.
func (c *fakeChild) exitEdge() <-chan struct{} { return c.exitedCh }

// maybeDie performs the scripted exit when trigger is lethal.
func (c *fakeChild) maybeDie(trigger lethalTrigger) {
	if trigger != triggerSIGKILL && c.script.diesOn != trigger {
		return
	}
	exit := func() {
		c.mu.Lock()
		alreadyExited := c.exited
		c.exited = true
		c.mu.Unlock()
		if alreadyExited {
			return
		}
		c.closedOnce.Do(func() { close(c.exitedCh) })
	}
	if c.script.synchronousExit || c.script.delayMs == 0 {
		exit()
		return
	}
	go func() {
		time.Sleep(time.Duration(c.script.delayMs) * time.Millisecond)
		exit()
	}()
}

// recordedKills lists the signals the ladder sent.
func (c *fakeChild) recordedKills() []lethalTrigger {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]lethalTrigger{}, c.kills...)
}

// TestDisposeReturnsImmediatelyForAnAlreadyExitedChild sends no EOF and no
// signals to a child that already exited.
func TestDisposeReturnsImmediatelyForAnAlreadyExitedChild(t *testing.T) {
	child := newFakeChild(fakeChildScript{})
	child.mu.Lock()
	child.exited = true
	child.mu.Unlock()
	close(child.exitedCh)
	if err := disposeLadder(child, 1_000, 1_000, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if child.stdinEnded {
		t.Fatal("stdin was closed")
	}
	if kills := child.recordedKills(); len(kills) != 0 {
		t.Fatalf("kills = %v", kills)
	}
}

// TestDisposeTierOneQuiescesOnStdinEOF sends no signal to a cooperative child.
func TestDisposeTierOneQuiescesOnStdinEOF(t *testing.T) {
	child := newFakeChild(fakeChildScript{diesOn: triggerEOF, delayMs: 5})
	if err := disposeLadder(child, 1_000, 1_000, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if !child.stdinEnded {
		t.Fatal("stdin was not closed")
	}
	if kills := child.recordedKills(); len(kills) != 0 {
		t.Fatalf("kills = %v", kills)
	}
	if !child.hasExited() {
		t.Fatal("the cooperative child never exited")
	}
}

// TestDisposeRecognizesASynchronousEOFExit recognizes a child that exits inside
// the EOF call.
func TestDisposeRecognizesASynchronousEOFExit(t *testing.T) {
	child := newFakeChild(fakeChildScript{diesOn: triggerEOF, synchronousExit: true})
	if err := disposeLadder(child, 1_000, 1_000, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if !child.hasExited() {
		t.Fatal("the child never exited")
	}
	if kills := child.recordedKills(); len(kills) != 0 {
		t.Fatalf("kills = %v", kills)
	}
}

// TestDisposeTierTwoHonorsSIGTERM dies on the middle rung for an EOF-ignoring
// child.
func TestDisposeTierTwoHonorsSIGTERM(t *testing.T) {
	child := newFakeChild(fakeChildScript{diesOn: triggerSIGTERM, delayMs: 5})
	if err := disposeLadder(child, 20, 1_000, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if !child.stdinEnded {
		t.Fatal("stdin was not closed")
	}
	if kills := child.recordedKills(); len(kills) != 1 || kills[0] != triggerSIGTERM {
		t.Fatalf("kills = %v", kills)
	}
}

// TestDisposeRecognizesASynchronousSIGTERMExit recognizes a child that exits
// inside the SIGTERM call.
func TestDisposeRecognizesASynchronousSIGTERMExit(t *testing.T) {
	child := newFakeChild(fakeChildScript{diesOn: triggerSIGTERM, synchronousExit: true})
	if err := disposeLadder(child, 20, 1_000, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if kills := child.recordedKills(); len(kills) != 1 || kills[0] != triggerSIGTERM {
		t.Fatalf("kills = %v", kills)
	}
}

// TestDisposeTierThreeKillsASIGTERMTrappingChild resolves only after the exit
// even though the child delays its post-SIGKILL exit.
func TestDisposeTierThreeKillsASIGTERMTrappingChild(t *testing.T) {
	child := newFakeChild(fakeChildScript{delayMs: 5})
	if err := disposeLadder(child, 20, 20, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	kills := child.recordedKills()
	if len(kills) != 2 || kills[0] != triggerSIGTERM || kills[1] != triggerSIGKILL {
		t.Fatalf("kills = %v", kills)
	}
	if !child.hasExited() {
		t.Fatal("dispose resolved before the child actually exited")
	}
}

// TestDisposeRecognizesAChildAlreadyGoneWhenTheFinalWaitBegins covers a child
// that exits synchronously on the forced kill.
func TestDisposeRecognizesAChildAlreadyGoneWhenTheFinalWaitBegins(t *testing.T) {
	child := newFakeChild(fakeChildScript{synchronousExit: true})
	if err := disposeLadder(child, 20, 20, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	kills := child.recordedKills()
	if len(kills) != 2 || kills[0] != triggerSIGTERM || kills[1] != triggerSIGKILL {
		t.Fatalf("kills = %v", kills)
	}
}

// TestDisposeAcceptsALateExitMarkerBeforeTheFinalForcedWait accepts an exit
// edge that lands just after the graceful signal.
func TestDisposeAcceptsALateExitMarkerBeforeTheFinalForcedWait(t *testing.T) {
	child := &lateMarkerChild{fakeChild: newFakeChild(fakeChildScript{})}
	if err := disposeLadder(child, 1, 50, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	kills := child.recordedKills()
	if len(kills) != 1 || kills[0] != triggerSIGTERM {
		t.Fatalf("kills = %v", kills)
	}
}

// lateMarkerChild exits just after the graceful signal.
type lateMarkerChild struct{ *fakeChild }

// signalGraceful marks the exit asynchronously, like DSH's microtask marker.
func (c *lateMarkerChild) signalGraceful() error {
	c.mu.Lock()
	c.kills = append(c.kills, triggerSIGTERM)
	c.mu.Unlock()
	go func() {
		time.Sleep(2 * time.Millisecond)
		c.mu.Lock()
		c.exited = true
		c.mu.Unlock()
		c.closedOnce.Do(func() { close(c.exitedCh) })
	}()
	return nil
}

// TestDisposeWalksTheLadderWithoutAStdinPipe proceeds to the signal when the
// child was spawned without stdin.
func TestDisposeWalksTheLadderWithoutAStdinPipe(t *testing.T) {
	child := newFakeChild(fakeChildScript{noStdin: true, diesOn: triggerSIGTERM, delayMs: 5})
	if err := disposeLadder(child, 20, 1_000, false); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if kills := child.recordedKills(); len(kills) != 1 || kills[0] != triggerSIGTERM {
		t.Fatalf("kills = %v", kills)
	}
}

// TestDisposeSkipsTheRedundantSIGTERMTierOnWindows sends only the forced signal
// on Windows.
func TestDisposeSkipsTheRedundantSIGTERMTierOnWindows(t *testing.T) {
	child := newFakeChild(fakeChildScript{diesOn: triggerSIGTERM, delayMs: 5})
	if err := disposeLadder(child, 20, 1_000, true); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if kills := child.recordedKills(); len(kills) != 1 || kills[0] != triggerSIGKILL {
		t.Fatalf("kills = %v", kills)
	}
}

// TestDisposePropagatesAForcedTerminationError surfaces the termination error
// without waiting for the grace.
func TestDisposePropagatesAForcedTerminationError(t *testing.T) {
	failure := errors.New("kill EPERM")
	child := newFakeChild(fakeChildScript{forceError: failure})
	started := time.Now()
	err := disposeLadder(child, 1, 1_000, true)
	if !errors.Is(err, failure) {
		t.Fatalf("error = %v, want the termination failure", err)
	}
	if !strings.HasPrefix(err.Error(), "SIGKILL failed") {
		t.Fatalf("message = %q", err.Error())
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("dispose waited %s after a terminated kill", elapsed)
	}
}

// TestDisposeBoundsARefusedForcedTermination reports the refused disposition
// when the forced signal produces no error and no exit.
func TestDisposeBoundsARefusedForcedTermination(t *testing.T) {
	refused := false
	child := newFakeChild(fakeChildScript{forceResult: &refused, forceNoExit: true})
	err := disposeLadder(child, 1, 10, true)
	if err == nil || !strings.Contains(err.Error(), "did not exit within 10ms after SIGKILL was refused") {
		t.Fatalf("error = %v", err)
	}
}

// TestDisposeBoundsAnAcceptedForcedTermination reports the accepted disposition
// when an accepted kill never reports exit.
func TestDisposeBoundsAnAcceptedForcedTermination(t *testing.T) {
	accepted := true
	child := newFakeChild(fakeChildScript{forceResult: &accepted, forceNoExit: true})
	err := disposeLadder(child, 1, 10, true)
	if err == nil || !strings.Contains(err.Error(), "did not exit within 10ms after SIGKILL was accepted") {
		t.Fatalf("error = %v", err)
	}
}
