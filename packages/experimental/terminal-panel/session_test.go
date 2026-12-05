// Port of DSH packages/experimental/terminal-panel/tests/session.spec.ts.
//
// Sends, reads, signals and release over a scripted Agent terminal on a
// fake clock (a testing/synctest bubble).

package terminalpanel

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"

	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

var testSendOptions = PanelSendOptions{PromptSilenceMs: 300, ProbeIntervalMs: 1000, IdleSilenceMs: 3000, TimeoutMs: 30_000, MaxReadBytes: 1000}

var launched = sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: "/workspace"}

type policyBox struct {
	current sandbox.SandboxExecutionPolicy
}

func newSession(f *fakeTerminal, override func(*PanelSendOptions)) (*fakeTerminal, *PanelTerminalSession, *policyBox) {
	if f == nil {
		f = newFakeTerminal()
	}
	options := testSendOptions
	if override != nil {
		override(&options)
	}
	policy := &policyBox{current: launched}
	panel := NewPanelTerminalSession(f, "motd", options, PanelTerminalPolicy{Launched: launched, Current: func() (sandbox.SandboxExecutionPolicy, error) { return policy.current, nil }})
	return f, panel, policy
}

func mustSend(t *testing.T, panel *PanelTerminalSession, request terminal.TerminalSendRequest) terminal.TerminalSendOperation {
	t.Helper()
	send, err := panel.StartSend(request)
	if err != nil {
		t.Fatal(err)
	}
	return send
}

func done(t *testing.T, send terminal.TerminalSendOperation) terminal.TerminalSendResult {
	t.Helper()
	result, err := send.Done()
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func running() terminal.TerminalSessionStatus { return terminal.Running }

func fg(group int, waiting bool) *subprocess.TerminalForeground {
	return &subprocess.TerminalForeground{ProcessGroupID: group, InputWaiting: waiting}
}

func takenOverRefusal() error {
	return terminalcontroller.NewAgentTerminalError(terminalcontroller.AgentTerminalUserControl, "The user has taken over this terminal")
}

// sends

func TestSendReturnsStdinReadOnceOutputIsQuietAndTheShellOwnsTheForeground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "ls", Submit: true})
		advance(10)
		if got := f.snapshot().writes; !reflect.DeepEqual(got, []string{"ls\r"}) {
			t.Fatalf("writes = %q", got)
		}
		f.output(" ls", "notes.txt", "$")
		advance(299)
		if result, _ := settled(t, send); result != nil {
			t.Fatalf("settled early: %+v", result)
		}
		advance(1)
		want := terminal.TerminalSendResult{Viewport: "$ ls\nnotes.txt\n$", WaitReason: "stdin_read", SessionStatus: running()}
		if got := done(t, send); !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v", got)
		}
		snap := f.snapshot()
		if snap.inspects != 1 || snap.drains != 2 || !f.allMarksDisposed() {
			t.Fatalf("inspects=%d drains=%d disposed=%v", snap.inspects, snap.drains, f.allMarksDisposed())
		}
	})
}

func TestSendReportsAQuietCommandAsInferredIdleProbingAtMostOncePerInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.foreground = fg(200, false) })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "sleep 20", Submit: true})
		advance(2999)
		if result, _ := settled(t, send); result != nil {
			t.Fatalf("settled early: %+v", result)
		}
		if got := f.snapshot().inspects; got != 3 {
			t.Fatalf("inspects = %d", got)
		}
		advance(1)
		if got := done(t, send).WaitReason; got != "inferred_idle" {
			t.Fatal(got)
		}
	})
}

func TestSendReturnsStdinReadWhenAForegroundProgramWaitsForInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.foreground = fg(300, true) })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "python3", Submit: true})
		advance(300)
		if got := done(t, send).WaitReason; got != "stdin_read" {
			t.Fatal(got)
		}
	})
}

func TestSendRestartsTheSilenceWhenOutputArrivesDuringAnInspection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) {
			f.inspectOnce = append(f.inspectOnce, func() (*subprocess.TerminalForeground, error) {
				f.output("", "late output")
				return fg(shellPid, false), nil
			})
		})
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "make", Submit: true})
		advance(300)
		if result, _ := settled(t, send); result != nil {
			t.Fatalf("settled early: %+v", result)
		}
		advance(999)
		if result, _ := settled(t, send); result != nil {
			t.Fatalf("settled early: %+v", result)
		}
		advance(1)
		if got := done(t, send); got.WaitReason != "stdin_read" || got.Viewport != "$\nlate output" {
			t.Fatalf("%+v", got)
		}
		if got := f.snapshot().inspects; got != 2 {
			t.Fatalf("inspects = %d", got)
		}
	})
}

func TestSendTreatsAFailedInspectionAsUnknownAndKeepsWaitingForSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.inspectErr = errors.New("ps failed") })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "make", Submit: true})
		advance(3000)
		if got := done(t, send).WaitReason; got != "inferred_idle" {
			t.Fatal(got)
		}
	})
}

func TestSendReturnsAtTheDeadlineWhileOutputKeepsArriving(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, func(o *PanelSendOptions) { o.TimeoutMs = 1000; o.IdleSilenceMs = 500 })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "yes", Submit: true})
		for tick := 0; tick < 10; tick++ {
			advance(100)
			f.output("", "y")
		}
		if got := done(t, send).WaitReason; got != "timeout" {
			t.Fatal(got)
		}
	})
}

func TestSendReportsTheEndOfTheShellAsSessionExitWithItsExitCode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "exit 3", Submit: true})
		advance(10)
		f.update(func(info *terminalcontroller.WebTerminalInfo) { info.State = "exited"; info.ExitCode = intp(3) })
		got := done(t, send)
		if got.WaitReason != "session_exit" || got.SessionStatus.Kind != "exited" || got.SessionStatus.ExitCode == nil ||
			*got.SessionStatus.ExitCode != 3 || got.SessionStatus.Signal != nil {
			t.Fatalf("%+v", got)
		}
	})
}

func TestSendReturnsNoViewportWhenTheScreenIsReleasedBeforeSettlement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "exit", Submit: true})
		advance(10)
		f.set(func(f *fakeTerminal) { f.released = true })
		f.update(func(info *terminalcontroller.WebTerminalInfo) { info.State = "failed"; info.ExitCode = nil })
		want := terminal.TerminalSendResult{Viewport: "", WaitReason: "session_exit", SessionStatus: terminal.TerminalSessionStatus{Kind: "exited"}}
		if got := done(t, send); !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v", got)
		}
	})
}

func TestSendRejectsWhenTheScreenIsGoneBeforeTheSendStartsOrRenderingFailsUnexpectedly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closed, closedPanel, _ := newSession(nil, nil)
		closed.set(func(f *fakeTerminal) { f.released = true })
		if _, err := mustSend(t, closedPanel, terminal.TerminalSendRequest{Text: "ls", Submit: true}).Done(); !isAgentCode(err, "unavailable") {
			t.Fatal(err)
		}
		broken, brokenPanel, _ := newSession(nil, nil)
		send := mustSend(t, brokenPanel, terminal.TerminalSendRequest{Text: "ls", Submit: true})
		advance(10)
		broken.set(func(f *fakeTerminal) { f.renderFailure = errors.New("emulator failed") })
		broken.update(func(info *terminalcontroller.WebTerminalInfo) { info.State = "exited"; info.ExitCode = intp(0) })
		if _, err := send.Done(); err == nil || err.Error() != "emulator failed" {
			t.Fatal(err)
		}
	})
}

func TestSendWritesNothingForAnEmptySendAndWritesTextWithoutEnterWhenSubmitIsFalse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		poll := mustSend(t, panel, terminal.TerminalSendRequest{Text: "", Submit: false})
		advance(300)
		if got := done(t, poll).WaitReason; got != "stdin_read" {
			t.Fatal(got)
		}
		if got := f.snapshot().writes; len(got) != 0 {
			t.Fatalf("writes = %q", got)
		}
		partial := mustSend(t, panel, terminal.TerminalSendRequest{Text: `echo "`, Submit: false})
		advance(300)
		done(t, partial)
		if got := f.snapshot().writes; !reflect.DeepEqual(got, []string{`echo "`}) {
			t.Fatalf("writes = %q", got)
		}
	})
}

// incremental output

func TestIncrementalOutputDeliversCompleteLinesOnceAndLeavesTheRestForTheViewport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.foreground = fg(200, false) })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "make", Submit: true})
		advance(10)
		expectRead := func(want terminal.TerminalSendRead) {
			t.Helper()
			if got := send.ReadOutput(); got != want {
				t.Fatalf("read = %+v, want %+v", got, want)
			}
		}
		expectRead(terminal.TerminalSendRead{})
		f.output(" make", "compiling a", "compiling b", "progress 10%")
		expectRead(terminal.TerminalSendRead{Delta: "$ make\ncompiling a\ncompiling b\n"})
		expectRead(terminal.TerminalSendRead{})
		f.output("0", "done", "$")
		expectRead(terminal.TerminalSendRead{Delta: "progress 10%0\ndone\n"})
		f.set(func(f *fakeTerminal) { f.foreground = fg(shellPid, false) })
		advance(1000)
		if got := done(t, send); got.Viewport != "$" || got.Truncated {
			t.Fatalf("%+v", got)
		}
		expectRead(terminal.TerminalSendRead{})
	})
}

func TestIncrementalOutputReportsDroppedScrollbackAndBoundsDeltasAndViewports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, func(o *PanelSendOptions) { o.MaxReadBytes = 8 })
		f.set(func(f *fakeTerminal) { f.foreground = fg(200, false) })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "cat", Submit: true})
		advance(10)
		f.output("", "old", "kept", "x")
		f.trim(1)
		if got := send.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "ld\nkept\n", Truncated: true}) {
			t.Fatalf("%+v", got)
		}
		f.output("", "y", "z")
		f.trim(3)
		if got := send.ReadOutput(); got != (terminal.TerminalSendRead{Delta: "y\n", Truncated: true}) {
			t.Fatalf("%+v", got)
		}
		f.output("", "w")
		f.trim(2)
		if got := send.ReadOutput(); got != (terminal.TerminalSendRead{Truncated: true}) {
			t.Fatalf("%+v", got)
		}
		f.output("", "终端输出", "$")
		f.set(func(f *fakeTerminal) { f.foreground = fg(shellPid, false) })
		advance(1000)
		if got := done(t, send); got.Viewport != "输出\n$" || !got.Truncated {
			t.Fatalf("%+v", got)
		}
	})
}

// cancellation

func TestCancellationInterruptsTheCommandItsInputStartedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.foreground = fg(200, false) })
		signal, abort := context.WithCancel(context.Background())
		defer abort()
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "sleep 20", Submit: true, Signal: signal})
		advance(10)
		abort()
		synctest.Wait()
		if !send.Cancel() {
			t.Fatal("cancel refused")
		}
		advance(0)
		if got := f.snapshot().signals; !reflect.DeepEqual(got, []subprocess.TerminalSignal{"SIGINT"}) {
			t.Fatalf("signals = %q", got)
		}
		f.output("^C", "$")
		f.set(func(f *fakeTerminal) { f.foreground = fg(shellPid, false) })
		advance(300)
		if got := done(t, send).WaitReason; got != "stdin_read" {
			t.Fatal(got)
		}
		if send.Cancel() {
			t.Fatal("cancel after settlement")
		}
	})
}

func TestCancellationSkipsTheWriteWhenCancelledBeforeItAndContainsARefusedInterrupt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		drained := make(chan struct{})
		f.set(func(f *fakeTerminal) { f.drainGates = append(f.drainGates, drained) })
		early := mustSend(t, panel, terminal.TerminalSendRequest{Text: "rm -rf build", Submit: true})
		if got := early.ReadOutput(); got != (terminal.TerminalSendRead{}) {
			t.Fatalf("%+v", got)
		}
		if !early.Cancel() {
			t.Fatal("cancel refused")
		}
		close(drained)
		advance(300)
		if got := done(t, early).WaitReason; got != "stdin_read" {
			t.Fatal(got)
		}
		if snap := f.snapshot(); len(snap.writes) != 0 || len(snap.signals) != 0 {
			t.Fatalf("writes=%q signals=%q", snap.writes, snap.signals)
		}
		f.set(func(f *fakeTerminal) { f.signalErrs = append(f.signalErrs, takenOverRefusal()) })
		late := mustSend(t, panel, terminal.TerminalSendRequest{Text: "make", Submit: true})
		advance(10)
		if !late.Cancel() {
			t.Fatal("cancel refused")
		}
		advance(300)
		if got := done(t, late).WaitReason; got != "stdin_read" {
			t.Fatal(got)
		}
	})
}

// session operations

func TestSessionRefusesSendsThatCannotStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		first := mustSend(t, panel, terminal.TerminalSendRequest{Text: "make", Submit: true})
		var terminalErr *terminal.TerminalError
		if _, err := panel.StartSend(terminal.TerminalSendRequest{Text: "ls", Submit: true}); !errors.As(err, &terminalErr) || terminalErr.Code != terminal.SEND_ACTIVE {
			t.Fatal(err)
		}
		advance(300)
		done(t, first)
		aborted, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := panel.StartSend(terminal.TerminalSendRequest{Text: "ls", Submit: true, Signal: aborted}); err == nil || !strings.Contains(err.Error(), "aborted before write") {
			t.Fatal(err)
		}
		f.update(func(info *terminalcontroller.WebTerminalInfo) { info.Control = "user" })
		if _, err := panel.StartSend(terminal.TerminalSendRequest{Text: "ls", Submit: true}); err == nil || err.Error() != TAKEN_OVER {
			t.Fatal(err)
		}
		f.update(func(info *terminalcontroller.WebTerminalInfo) { info.State = "exited"; info.ExitCode = intp(0) })
		if _, err := panel.StartSend(terminal.TerminalSendRequest{Text: "ls", Submit: true}); err == nil || !strings.Contains(err.Error(), "has exited") {
			t.Fatal(err)
		}
	})
}

func TestSessionRefusesInputOncePolicyChangesAndKeepsReadsSignalsAndClosing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, policy := newSession(nil, nil)
		policy.current = sandbox.SandboxExecutionPolicy{Mode: "read-only", WorkspaceRoot: "/workspace"}
		if _, err := panel.StartSend(terminal.TerminalSendRequest{Text: "rm -rf build", Submit: true}); err == nil || err.Error() != POLICY_CHANGED {
			t.Fatal(err)
		}
		if got := f.snapshot().writes; len(got) != 0 {
			t.Fatalf("writes = %q", got)
		}
		if page, err := panel.ReadChecked(terminal.TerminalReadRequest{}); err != nil || page.Text != "$" {
			t.Fatal(page, err)
		}
		if got, err := panel.Signal("SIGINT"); err != nil || got != (terminal.TerminalSignalResult{Delivered: true, TargetPgid: 77}) {
			t.Fatal(got, err)
		}
		policy.current = launched
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "ls", Submit: true})
		advance(300)
		if got := done(t, send).WaitReason; got != "stdin_read" {
			t.Fatal(got)
		}
		policy.current = sandbox.SandboxExecutionPolicy{Mode: "danger-full-access", WorkspaceRoot: "/workspace"}
		if _, err := panel.StartSend(terminal.TerminalSendRequest{Text: "ls", Submit: true}); err == nil || err.Error() != POLICY_CHANGED {
			t.Fatal(err)
		}
		if err := panel.Close("model request"); err != nil {
			t.Fatal(err)
		}
		if got := f.snapshot().closes; got != 1 {
			t.Fatalf("closes = %d", got)
		}
	})
}

func TestSessionExplainsATakeoverThatRefusesTheWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.writeErrors = append(f.writeErrors, takenOverRefusal()) })
		if _, err := mustSend(t, panel, terminal.TerminalSendRequest{Text: "ls", Submit: true}).Done(); err == nil || err.Error() != TAKEN_OVER {
			t.Fatal(err)
		}
	})
}

func TestSessionReadsNewestRelativePagesWithinTheByteBoundAndValidatesPositions(t *testing.T) {
	f, panel, _ := newSession(nil, nil)
	f.set(func(f *fakeTerminal) { f.screen = []string{"one", "two", "$"} })
	if page, err := panel.ReadChecked(terminal.TerminalReadRequest{}); err != nil || page.Text != "one\ntwo\n$" || page.TotalLines != 3 {
		t.Fatal(page, err)
	}
	last := func() terminalcontroller.TerminalScreenRequest {
		reads := f.snapshot().reads
		return reads[len(reads)-1]
	}
	if got := last(); got != (terminalcontroller.TerminalScreenRequest{Offset: 0, Count: 500, MaxBytes: 1000}) {
		t.Fatalf("%+v", got)
	}
	if _, err := panel.ReadChecked(terminal.TerminalReadRequest{Offset: intp(1), Count: intp(1)}); err != nil {
		t.Fatal(err)
	}
	if got := last(); got != (terminalcontroller.TerminalScreenRequest{Offset: 1, Count: 1, MaxBytes: 1000}) {
		t.Fatalf("%+v", got)
	}
	if _, err := panel.ReadChecked(terminal.TerminalReadRequest{Offset: intp(-1)}); err == nil || !strings.Contains(err.Error(), "offset") {
		t.Fatal(err)
	}
	if _, err := panel.ReadChecked(terminal.TerminalReadRequest{Count: intp(0)}); err == nil || !strings.Contains(err.Error(), "count") {
		t.Fatal(err)
	}
}

func TestSessionSignalsTheForegroundGroupUntilThePersonTakesOver(t *testing.T) {
	f, panel, _ := newSession(nil, nil)
	if got, err := panel.Signal("SIGTERM"); err != nil || got != (terminal.TerminalSignalResult{Delivered: true, TargetPgid: 77}) {
		t.Fatal(got, err)
	}
	f.set(func(f *fakeTerminal) { f.signalErrs = append(f.signalErrs, takenOverRefusal()) })
	if _, err := panel.Signal("SIGINT"); err == nil || err.Error() != TAKEN_OVER {
		t.Fatal(err)
	}
	f.set(func(f *fakeTerminal) {
		f.signalErrs = append(f.signalErrs, terminalcontroller.NewAgentTerminalError(terminalcontroller.AgentTerminalNotRunning, "The terminal is not running"))
	})
	if _, err := panel.Signal("SIGINT"); !isAgentCode(err, "not-running") {
		t.Fatal(err)
	}
}

func TestSessionReportsStatusAndTheShellProcessID(t *testing.T) {
	f, panel, _ := newSession(nil, nil)
	if pid := panel.Pid(); pid == nil || *pid != shellPid || panel.Motd() != "motd" {
		t.Fatal(pid, panel.Motd())
	}
	if got := panel.Status(); !reflect.DeepEqual(got, running()) {
		t.Fatalf("%+v", got)
	}
	f.update(func(info *terminalcontroller.WebTerminalInfo) { info.State = "exited"; info.ExitCode = intp(2) })
	if got := panel.Status(); got.Kind != "exited" || got.ExitCode == nil || *got.ExitCode != 2 || got.Signal != nil {
		t.Fatalf("%+v", got)
	}
}

// closing

func TestClosingClosesATerminalTheAgentControlsAndSettlesItsSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.foreground = fg(200, false) })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "npm run dev", Submit: true})
		advance(10)
		if err := panel.Close("model request"); err != nil {
			t.Fatal(err)
		}
		if got := f.snapshot().closes; got != 1 {
			t.Fatalf("closes = %d", got)
		}
		if got := done(t, send); got.WaitReason != "session_exit" || got.SessionStatus.Kind != "exited" {
			t.Fatalf("%+v", got)
		}
		if _, err := panel.StartSend(terminal.TerminalSendRequest{Text: "ls", Submit: true}); err == nil || !strings.Contains(err.Error(), "closing") {
			t.Fatal(err)
		}
		if _, err := panel.Signal("SIGINT"); err == nil || !strings.Contains(err.Error(), "closing") {
			t.Fatal(err)
		}
	})
}

func TestClosingReleasesATerminalThePersonTookOverWithoutEndingIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, panel, _ := newSession(nil, nil)
		f.set(func(f *fakeTerminal) { f.foreground = fg(200, false) })
		send := mustSend(t, panel, terminal.TerminalSendRequest{Text: "npm run dev", Submit: true})
		advance(10)
		f.update(func(info *terminalcontroller.WebTerminalInfo) { info.Control = "user" })
		if err := panel.Close("model request"); err != nil {
			t.Fatal(err)
		}
		if got := f.snapshot().closes; got != 0 {
			t.Fatalf("closes = %d", got)
		}
		if got := done(t, send); got.WaitReason != "session_exit" || got.SessionStatus.Kind != "running" {
			t.Fatalf("%+v", got)
		}
	})
}

func TestClosingLeavesATerminalTakenOverDuringClosingAndReportsOtherCloseFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raced, racedPanel, _ := newSession(nil, nil)
		raced.set(func(f *fakeTerminal) { f.closeErrs = append(f.closeErrs, takenOverRefusal()) })
		if err := racedPanel.Close("model request"); err != nil {
			t.Fatal(err)
		}
		failed, failedPanel, _ := newSession(nil, nil)
		failed.set(func(f *fakeTerminal) { f.foreground = fg(200, false) })
		send := mustSend(t, failedPanel, terminal.TerminalSendRequest{Text: "npm run dev", Submit: true})
		advance(10)
		failed.set(func(f *fakeTerminal) { f.closeErrs = append(f.closeErrs, errors.New("cleanup failed")) })
		if err := failedPanel.Close("model request"); err == nil || err.Error() != "cleanup failed" {
			t.Fatal(err)
		}
		result, err := settled(t, send)
		if err != nil || result == nil || result.WaitReason != "session_exit" || result.SessionStatus.Kind != "running" {
			t.Fatal(result, err)
		}
	})
}

// helpers

func TestSamePolicyComparesModeWorkspaceRootAndExtraWritableRoots(t *testing.T) {
	roots := launched
	roots.AdditionalWritableRoots = []string{"/a", "/b"}
	swapped := launched
	swapped.AdditionalWritableRoots = []string{"/b", "/a"}
	readOnly := launched
	readOnly.Mode = "read-only"
	elsewhere := launched
	elsewhere.WorkspaceRoot = "/elsewhere"
	for _, tc := range []struct {
		left, right sandbox.SandboxExecutionPolicy
		want        bool
	}{
		{launched, launched, true}, {roots, swapped, true}, {launched, readOnly, false}, {launched, elsewhere, false}, {roots, launched, false},
	} {
		if got := SamePolicy(tc.left, tc.right); got != tc.want {
			t.Fatalf("%+v vs %+v = %v", tc.left, tc.right, got)
		}
	}
}

func TestModelErrorPassesErrorsOtherThanATakeoverThroughUnchanged(t *testing.T) {
	failure := errors.New("provider failed")
	if ModelError(failure) != failure {
		t.Fatal("changed")
	}
	unavailable := terminalcontroller.NewAgentTerminalError(terminalcontroller.AgentTerminalUnavailable, "The terminal was closed")
	if ModelError(unavailable) != error(unavailable) {
		t.Fatal("changed")
	}
	if got := ModelError(terminalcontroller.NewAgentTerminalError(terminalcontroller.AgentTerminalUserControl, "taken")); got.Error() != TAKEN_OVER {
		t.Fatal(got)
	}
}

func TestStatusOfMapsAFailedLaunchToAnExitWithoutACode(t *testing.T) {
	info := newFakeTerminal().Info()
	info.State = "failed"
	info.ExitCode = nil
	if got := StatusOf(info); !reflect.DeepEqual(got, terminal.TerminalSessionStatus{Kind: "exited"}) {
		t.Fatalf("%+v", got)
	}
}

// failingChanged wraps a terminal whose next change wait fails.
type failingChanged struct {
	*fakeTerminal
	failure error
}

func (f *failingChanged) Changed(signal context.Context, after int64) (int64, error) {
	if f.failure != nil {
		err := f.failure
		f.failure = nil
		return 0, err
	}
	return f.fakeTerminal.Changed(signal, after)
}

func TestChangedWithinReturnsAtOnceForAnObservedChangeAndRethrowsUnexpectedWaitFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeTerminal()
		f.output("", "x")
		if changed, err := ChangedWithin(f, 0, 1000, context.Background()); err != nil || !changed {
			t.Fatal(changed, err)
		}
		failing := &failingChanged{fakeTerminal: f, failure: errors.New("wait failed")}
		if _, err := ChangedWithin(failing, f.Revision(), 1000, context.Background()); err == nil || err.Error() != "wait failed" {
			t.Fatal(err)
		}
		stop, cancel := context.WithCancel(context.Background())
		result := make(chan bool, 1)
		go func() {
			changed, _ := ChangedWithin(f, f.Revision(), 1000, stop)
			result <- changed
		}()
		synctest.Wait()
		cancel()
		if <-result {
			t.Fatal("reported a change")
		}
	})
}
