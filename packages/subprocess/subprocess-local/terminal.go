// Port of DSH packages/subprocess/subprocess-local/src/terminal.ts.
//
// Local terminal-process implementation for the subprocess seam. DSH drives
// node-pty; Go drives a ptyProcess (creack/pty on POSIX, ConPTY on Windows).

package subprocesslocal

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// ptyProcess is the PTY backend surface the handle drives (node-pty's IPty).
type ptyProcess interface {
	Pid() int
	// Read reads terminal output; it fails once the terminal has no writers.
	Read(p []byte) (int, error)
	// Write delivers bytes to the terminal input.
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	// Kill signals the top-level process (Windows: terminates it).
	Kill(signal subprocess.TerminalSignal) error
	// Wait blocks until the top-level process exits.
	Wait() subprocess.Outcome
	// Close releases the terminal after exit.
	Close()
}

// outputHighWaterMark is the PassThrough buffering bound before the PTY
// reader pauses (node-pty pause/resume).
const outputHighWaterMark = 16 * 1024

// exitOutputDrain bounds how long queued terminal output is still accepted
// after the top-level process exits.
const exitOutputDrain = 100 * time.Millisecond

// terminalOutput is the handle's output stream: an in-memory queue with
// backpressure toward the PTY reader, ending after queued output.
type terminalOutput struct {
	mu       sync.Mutex
	cond     *sync.Cond
	queue    []byte
	ended    bool
	draining bool
}

func newTerminalOutput() *terminalOutput {
	output := &terminalOutput{}
	output.cond = sync.NewCond(&output.mu)
	return output
}

// push queues data, blocking (pausing the PTY) while the queue is over the
// high-water mark unless teardown started draining.
func (o *terminalOutput) push(data []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ended {
		return
	}
	o.queue = append(o.queue, data...)
	// Over the mark, the producer pauses (node-pty pause/resume) until a
	// consumer drains the queue or teardown resumes it.
	for len(o.queue) >= outputHighWaterMark && !o.draining && !o.ended {
		o.cond.Wait()
	}
	o.cond.Broadcast()
}

// drain stops backpressure (teardown resumes a paused terminal).
func (o *terminalOutput) drain() {
	o.mu.Lock()
	o.draining = true
	o.cond.Broadcast()
	o.mu.Unlock()
}

func (o *terminalOutput) end() {
	o.mu.Lock()
	o.ended = true
	o.cond.Broadcast()
	o.mu.Unlock()
}

func (o *terminalOutput) Read(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for len(o.queue) == 0 && !o.ended {
		o.cond.Wait()
	}
	if len(o.queue) == 0 {
		return 0, io.EOF
	}
	n := copy(p, o.queue)
	o.queue = o.queue[n:]
	o.cond.Broadcast()
	return n, nil
}

// shellActivityObserver is the ShellActivity subset the handle uses.
type shellActivityObserver interface {
	Inspect(pid int) subprocess.TerminalActivity
	Invalidate()
	Dispose()
}

// LocalTerminalHandle is a local terminal whose fallback process-session
// ownership stays below the PTY backend.
type LocalTerminalHandle struct {
	terminal              ptyProcess
	inspector             ProcessInspector
	graceMs               float64
	platform              string
	managedOwner          BoundProcessOwner
	resolveManagedOutcome func(subprocess.Outcome) (subprocess.Outcome, error)
	shellActivity         shellActivityObserver
	onQuiescence          func()
	observeShellExit      bool

	pid     int
	output  *terminalOutput
	outcome *promise[subprocess.Outcome]

	mu                  sync.Mutex
	cleanup             *promise[struct{}]
	managedOwnerCleaned bool
	exited              bool
	trackedDescendants  []ProcessIdentity
	activityRevision    int
	activityKey         string
	quiescent           bool
	managedRangeEmpty   bool
	rootIdentity        *ProcessIdentity
	pumpEnded           chan struct{}
}

var _ subprocess.TerminalHandle = (*LocalTerminalHandle)(nil)

func newLocalTerminalHandle(
	terminal ptyProcess,
	inspector ProcessInspector,
	graceMs float64,
	platform string,
	managedOwner BoundProcessOwner,
	resolveManagedOutcome func(subprocess.Outcome) (subprocess.Outcome, error),
	shellActivity shellActivityObserver,
	onQuiescence func(),
	observeShellExit bool,
	beforeSettle func(subprocess.Outcome, error),
) *LocalTerminalHandle {
	h := &LocalTerminalHandle{
		terminal: terminal, inspector: inspector, graceMs: graceMs, platform: platform,
		managedOwner: managedOwner, resolveManagedOutcome: resolveManagedOutcome,
		shellActivity: shellActivity, onQuiescence: onQuiescence, observeShellExit: observeShellExit,
		pid: terminal.Pid(), output: newTerminalOutput(), outcome: newObservedPromise[subprocess.Outcome](beforeSettle),
		pumpEnded: make(chan struct{}),
	}
	if snapshot, err := inspector.Snapshot(); err == nil {
		for _, member := range snapshot.Tree(h.pid) {
			if member.Pid == h.pid {
				identity := member
				h.rootIdentity = &identity
				break
			}
		}
	}
	go h.pump()
	go h.awaitExit()
	return h
}

func (h *LocalTerminalHandle) pump() {
	defer close(h.pumpEnded)
	buffer := make([]byte, 32*1024)
	for {
		n, err := h.terminal.Read(buffer)
		if n > 0 {
			h.output.push(buffer[:n])
		}
		if err != nil {
			return
		}
	}
}

func (h *LocalTerminalHandle) awaitExit() {
	outcome := h.terminal.Wait()
	// The exit event publishes `running === false` immediately (DSH sets
	// `exited` in its onExit handler); only the queued-output delivery is
	// bounded by the drain below. Conflating the two made teardown report a
	// phantom survivor while output was still draining.
	h.mu.Lock()
	already := h.exited
	h.exited = true
	h.mu.Unlock()
	if already {
		return
	}
	if h.managedOwner != nil && h.observeShellExit {
		go func() {
			if h.managedOwner.WaitForExit() == nil {
				h.mu.Lock()
				h.managedRangeEmpty = true
				h.mu.Unlock()
			}
		}()
	}
	// Queued output is delivered before the stream ends.
	select {
	case <-h.pumpEnded:
	case <-time.After(exitOutputDrain):
	}
	h.output.end()
	if h.resolveManagedOutcome != nil {
		resolved, err := h.resolveManagedOutcome(outcome)
		if err != nil {
			h.outcome.reject(err)
			return
		}
		outcome = resolved
	}
	h.outcome.resolve(outcome)
}

// Pid is the top-level terminal process id.
func (h *LocalTerminalHandle) Pid() int { return h.pid }

// Output is the terminal output stream.
func (h *LocalTerminalHandle) Output() io.Reader { return h.output }

// OutputPending reports whether terminal output exists that a reader of
// Output has not received yet (queued here or still in the PTY). Go-only:
// Node delivers PTY data before later timers, so DSH's readiness probe never
// observes a prompt that was written but not yet delivered.
func (h *LocalTerminalHandle) OutputPending() bool {
	h.output.mu.Lock()
	queued := len(h.output.queue) > 0
	h.output.mu.Unlock()
	if queued {
		return true
	}
	if probe, ok := h.terminal.(interface{ pendingOutput() int }); ok {
		return probe.pendingOutput() > 0
	}
	return false
}

// Done blocks until the top-level process exits.
func (h *LocalTerminalHandle) Done() (subprocess.Outcome, error) { return h.outcome.wait() }

// Settled is closed once Done would not block.
func (h *LocalTerminalHandle) Settled() <-chan struct{} { return h.outcome.done }

// Running reports whether the top-level exit has not been published.
func (h *LocalTerminalHandle) Running() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.exited
}

var errTerminalExited = errors.New("terminal process has exited")

// Write writes text to the terminal input.
func (h *LocalTerminalHandle) Write(data string) error {
	if !h.Running() {
		return errTerminalExited
	}
	if h.shellActivity != nil {
		h.shellActivity.Invalidate()
	}
	_, err := h.terminal.Write([]byte(data))
	return err
}

// Resize changes the terminal dimensions.
func (h *LocalTerminalHandle) Resize(cols, rows int) error {
	if !h.Running() {
		return errTerminalExited
	}
	return h.terminal.Resize(cols, rows)
}

// InspectForeground inspects the current foreground process group.
func (h *LocalTerminalHandle) InspectForeground() (*subprocess.TerminalForeground, error) {
	snapshot, err := h.inspector.Snapshot()
	if err != nil {
		return nil, err
	}
	h.descendants(snapshot)
	group, ok := h.inspector.ForegroundPgid(h.pid)
	if !ok {
		return nil, nil
	}
	return &subprocess.TerminalForeground{ProcessGroupID: group, InputWaiting: h.inspector.IsStdinWaiting(group, h.pid)}, nil
}

// InspectActivity observes command activity without interpreting output.
func (h *LocalTerminalHandle) InspectActivity() (subprocess.TerminalActivity, error) {
	h.mu.Lock()
	quiescentNow := h.quiescent
	h.mu.Unlock()
	state := "unknown"
	if quiescentNow {
		state = "idle"
	}
	revision := 0
	if !quiescentNow {
		func() {
			shell := subprocess.TerminalActivity{State: "unknown"}
			if h.shellActivity != nil {
				shell = h.shellActivity.Inspect(h.pid)
			}
			revision = shell.Revision
			observed, err := h.inspector.Snapshot()
			if err != nil {
				state = "unknown"
				return
			}
			descendants := h.descendants(observed)
			var root *ProcessIdentity
			for _, member := range observed.Tree(h.pid) {
				if member.Pid == h.pid {
					identity := member
					root = &identity
				}
			}
			complete, verified := observed.Complete()
			h.mu.Lock()
			exited, rangeEmpty := h.exited, h.managedRangeEmpty
			h.mu.Unlock()
			switch {
			case exited && rangeEmpty:
				state = "idle"
			case len(descendants) > 0:
				state = "busy"
			case exited && h.managedOwner == nil && h.platform == "linux" && verified && complete && root == nil:
				state = "idle"
				for _, member := range observed.Session(h.pid) {
					if observed.Alive(member) {
						state = "busy"
						break
					}
				}
			case verified && complete && root != nil && h.rootIdentity != nil && root.Started == h.rootIdentity.Started:
				foreground, ok := h.inspector.ForegroundPgid(h.pid)
				switch {
				case !ok:
					state = "unknown"
				case foreground == h.pid:
					state = shell.State
				default:
					state = "busy"
				}
				if state == "idle" && h.managedOwner != nil {
					counter, ok := h.managedOwner.(taskCounter)
					tasks, counted := 0, false
					if ok {
						tasks, counted = counter.InspectTaskCount()
					}
					switch {
					case !counted || tasks < 1:
						state = "unknown"
					case tasks == 1:
						state = "idle"
					default:
						state = "busy"
					}
				}
			}
		}()
	}
	key := strconv.Itoa(revision) + ":" + state
	h.mu.Lock()
	defer h.mu.Unlock()
	if key != h.activityKey {
		h.activityKey = key
		h.activityRevision++
	}
	return subprocess.TerminalActivity{State: state, Revision: h.activityRevision}, nil
}

// SignalForeground delivers a signal to the current foreground process group.
func (h *LocalTerminalHandle) SignalForeground(signal subprocess.TerminalSignal) (int, error) {
	if h.shellActivity != nil {
		h.shellActivity.Invalidate()
	}
	foreground, err := h.InspectForeground()
	if err != nil {
		return 0, err
	}
	if foreground == nil {
		return 0, fmt.Errorf("cannot resolve foreground process group for terminal %d", h.pid)
	}
	if signal == subprocess.SIGKILL && foreground.ProcessGroupID == h.pid {
		return 0, errors.New("refusing to SIGKILL the terminal shell; terminate the terminal session instead")
	}
	if h.platform == "win32" {
		if signal == subprocess.SIGINT {
			// Windows has no process-group signalling: a `\x03` input write
			// is the Ctrl-C delivery path the console host turns into a
			// console-wide CTRL_C event.
			_, err := h.terminal.Write([]byte{0x03})
			return foreground.ProcessGroupID, err
		}
		if signal == subprocess.SIGTSTP || signal == subprocess.SIGHUP {
			return 0, fmt.Errorf("signal %s is unsupported on Windows; only SIGINT, SIGTERM, and SIGKILL are available", signal)
		}
	}
	if err := h.inspector.SignalGroup(foreground.ProcessGroupID, signal); err != nil {
		return 0, err
	}
	return foreground.ProcessGroupID, nil
}

// Terminate idempotently terminates every observable session member and
// awaits quiescence. A failed attempt can be retried.
func (h *LocalTerminalHandle) Terminate() error {
	h.mu.Lock()
	if h.cleanup != nil {
		cleanup := h.cleanup
		h.mu.Unlock()
		_, err := cleanup.wait()
		return err
	}
	cleanup := newPromise[struct{}]()
	h.cleanup = cleanup
	h.mu.Unlock()
	h.output.drain()
	err := h.closeOnce()
	if err != nil {
		h.mu.Lock()
		h.cleanup = nil
		h.mu.Unlock()
		cleanup.reject(err)
		return err
	}
	h.mu.Lock()
	h.quiescent = true
	h.mu.Unlock()
	if h.shellActivity != nil {
		h.shellActivity.Dispose()
	}
	h.terminal.Close()
	if h.onQuiescence != nil {
		h.onQuiescence()
	}
	cleanup.resolve(struct{}{})
	return nil
}

// TerminateForHostExit force-terminates the observable session synchronously.
func (h *LocalTerminalHandle) TerminateForHostExit() {
	h.forceStopDescendants()
	h.forceStopShell()
	h.forceStopDescendants()
	if h.managedOwner != nil {
		h.managedOwner.TerminateForHostExit()
	}
}

func (h *LocalTerminalHandle) forceStopShell() {
	if !h.Running() {
		return
	}
	if h.rootIdentity != nil {
		_ = h.inspector.SignalProcess(*h.rootIdentity, subprocess.SIGKILL)
		return
	}
	_ = h.terminal.Kill(subprocess.SIGKILL)
}

func survivors(members []ProcessIdentity, observed ProcessSnapshot) []ProcessIdentity {
	var out []ProcessIdentity
	for _, member := range members {
		if observed.Alive(member) {
			out = append(out, member)
		}
	}
	return out
}

func unionMembers(groups ...[]ProcessIdentity) []ProcessIdentity {
	var members []ProcessIdentity
	seen := map[string]bool{}
	for _, group := range groups {
		for _, member := range group {
			key := strconv.Itoa(member.Pid) + ":" + member.Started
			if seen[key] {
				continue
			}
			seen[key] = true
			members = append(members, member)
		}
	}
	return members
}

// descendants adopts newly scanned members only while the root pid provably
// still carries the spawned shell's start identity.
func (h *LocalTerminalHandle) descendants(observed ProcessSnapshot) []ProcessIdentity {
	tree := observed.Tree(h.pid)
	var root *ProcessIdentity
	for _, member := range tree {
		if member.Pid == h.pid {
			identity := member
			root = &identity
		}
	}
	rootVerified := h.rootIdentity != nil && root != nil && root.Started == h.rootIdentity.Started
	h.mu.Lock()
	defer h.mu.Unlock()
	groups := [][]ProcessIdentity{h.trackedDescendants}
	if rootVerified {
		groups = append(groups, tree, observed.Session(h.pid))
	}
	var filtered []ProcessIdentity
	for _, member := range unionMembers(groups...) {
		if member.Pid != h.pid {
			filtered = append(filtered, member)
		}
	}
	h.trackedDescendants = survivors(filtered, observed)
	return h.trackedDescendants
}

func (h *LocalTerminalHandle) snapshotOrError() (ProcessSnapshot, error) {
	return h.inspector.Snapshot()
}

func (h *LocalTerminalHandle) waitForMembers(members []ProcessIdentity) ([]ProcessIdentity, error) {
	if len(members) == 0 {
		return nil, nil
	}
	until := time.Now().Add(graceDuration(h.graceMs))
	snapshot, err := h.snapshotOrError()
	if err != nil {
		return nil, err
	}
	remaining := survivors(members, snapshot)
	for len(remaining) > 0 && time.Now().Before(until) {
		time.Sleep(min(25*time.Millisecond, max(time.Millisecond, time.Until(until))))
		if snapshot, err = h.snapshotOrError(); err != nil {
			return nil, err
		}
		remaining = survivors(members, snapshot)
	}
	return remaining, nil
}

func (h *LocalTerminalHandle) signalMembers(members []ProcessIdentity, signal subprocess.TerminalSignal) {
	for _, member := range members {
		// The exact identity is rechecked; a same-tick exit is success.
		_ = h.inspector.SignalProcess(member, signal)
	}
}

func (h *LocalTerminalHandle) forceStopDescendants() {
	h.mu.Lock()
	members := h.trackedDescendants
	h.mu.Unlock()
	if snapshot, err := h.inspector.Snapshot(); err == nil {
		members = h.descendants(snapshot)
	}
	h.signalMembers(members, subprocess.SIGKILL)
}

func (h *LocalTerminalHandle) stopDescendants() ([]ProcessIdentity, error) {
	snapshot, err := h.snapshotOrError()
	if err != nil {
		return nil, err
	}
	captured := h.descendants(snapshot)
	h.signalMembers(captured, subprocess.SIGTERM)
	capturedSurvivors, err := h.waitForMembers(captured)
	if err != nil {
		return nil, err
	}
	if snapshot, err = h.snapshotOrError(); err != nil {
		return nil, err
	}
	members := unionMembers(capturedSurvivors, h.descendants(snapshot))
	h.signalMembers(members, subprocess.SIGKILL)
	remaining, err := h.waitForMembers(members)
	if err != nil {
		return nil, err
	}
	observed, err := h.snapshotOrError()
	if err != nil {
		return nil, err
	}
	return survivors(unionMembers(remaining, h.descendants(observed)), observed), nil
}

func (h *LocalTerminalHandle) waitDoneOrGrace() {
	select {
	case <-h.outcome.done:
	case <-time.After(graceDuration(h.graceMs)):
	}
}

func (h *LocalTerminalHandle) stopShell() error {
	if h.platform == "win32" {
		return h.stopShellWindows()
	}
	if h.Running() {
		_ = h.terminal.Kill(subprocess.SIGTERM)
		h.waitDoneOrGrace()
	}
	if h.Running() {
		_ = h.terminal.Kill(subprocess.SIGKILL)
		h.waitDoneOrGrace()
	}
	if h.Running() {
		return fmt.Errorf("terminal cleanup failed; surviving pid: %d", h.pid)
	}
	return nil
}

func (h *LocalTerminalHandle) shellGone() bool {
	return !h.Running() || (h.rootIdentity != nil && !h.inspector.IsAlive(*h.rootIdentity))
}

func (h *LocalTerminalHandle) stopShellWindows() error {
	if !h.shellGone() && h.rootIdentity != nil {
		_ = h.inspector.SignalProcess(*h.rootIdentity, subprocess.SIGTERM)
		h.waitForWindowsShellExit()
	}
	if !h.shellGone() && h.rootIdentity == nil {
		_ = h.terminal.Kill(subprocess.SIGKILL)
		h.waitDoneOrGrace()
	}
	if !h.shellGone() && h.rootIdentity != nil {
		_ = h.inspector.SignalProcess(*h.rootIdentity, subprocess.SIGKILL)
		h.waitForWindowsShellExit()
	}
	if !h.shellGone() {
		return fmt.Errorf("terminal cleanup failed; surviving pid: %d", h.pid)
	}
	return nil
}

func (h *LocalTerminalHandle) waitForWindowsShellExit() {
	until := time.Now().Add(graceDuration(h.graceMs))
	for h.Running() && time.Now().Before(until) {
		if h.rootIdentity != nil && !h.inspector.IsAlive(*h.rootIdentity) {
			return
		}
		time.Sleep(min(25*time.Millisecond, max(time.Millisecond, time.Until(until))))
	}
}

func survivingPids(members []ProcessIdentity) string {
	pids := make([]string, len(members))
	for index, member := range members {
		pids[index] = strconv.Itoa(member.Pid)
	}
	return strings.Join(pids, ", ")
}

func (h *LocalTerminalHandle) closeOnce() error {
	if h.managedOwner != nil {
		err := h.closeManagedRange(h.managedOwner)
		go func() {
			<-h.outcome.done
			h.cleanupManagedOwner()
		}()
		return err
	}
	remaining, err := h.stopDescendants()
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return fmt.Errorf("terminal cleanup failed; surviving pids: %s", survivingPids(remaining))
	}
	if err := h.stopShell(); err != nil {
		return err
	}
	if remaining, err = h.stopDescendants(); err != nil {
		return err
	}
	if len(remaining) > 0 {
		return fmt.Errorf("terminal cleanup failed; surviving pids: %s", survivingPids(remaining))
	}
	h.settleExitIfGone()
	return nil
}

func (h *LocalTerminalHandle) cleanupManagedOwner() {
	h.mu.Lock()
	if h.managedOwnerCleaned {
		h.mu.Unlock()
		return
	}
	h.managedOwnerCleaned = true
	h.mu.Unlock()
	if cleanup, ok := h.managedOwner.(ownerCleanup); ok {
		containOwnerCleanup(cleanup)
	}
}

func (h *LocalTerminalHandle) closeManagedRange(owner BoundProcessOwner) error {
	owner.Signal(subprocess.SIGTERM, nil)
	observation := make(chan error, 1)
	go func() { observation <- owner.WaitForExit() }()
	select {
	case err := <-observation:
		if err != nil {
			owner.Signal(subprocess.SIGKILL, nil)
			if finalErr := owner.WaitForExit(); finalErr != nil {
				return errors.Join(fmt.Errorf("terminal managed-range cleanup failed"), err, finalErr)
			}
			return err
		}
	case <-time.After(graceDuration(h.graceMs)):
		owner.Signal(subprocess.SIGKILL, nil)
		if err := <-observation; err != nil {
			return err
		}
	}
	if h.Running() {
		h.waitDoneOrGrace()
	}
	if h.Running() {
		return fmt.Errorf("terminal cleanup failed; surviving pid: %d", h.pid)
	}
	return nil
}

// settleExitIfGone: an externally taskkilled Windows shell may never fire the
// exit notification; teardown has verified the shell's absence, so a missing
// exit event is itself the outcome.
func (h *LocalTerminalHandle) settleExitIfGone() {
	if h.platform != "win32" {
		return
	}
	h.mu.Lock()
	if h.exited || (h.rootIdentity != nil && h.inspector.IsAlive(*h.rootIdentity)) {
		h.mu.Unlock()
		return
	}
	h.exited = true
	h.mu.Unlock()
	h.output.end()
	h.outcome.resolve(subprocess.Outcome{})
}
