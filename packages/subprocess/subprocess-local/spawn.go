// Port of DSH packages/subprocess/subprocess-local/src/spawn.ts.
//
// Process plumbing for the local subprocess service: ordinary process launch
// with per-stream stdio dispositions, tail-keep collection with spill files,
// provider-owned range signalling, and common termination scheduling. POSIX
// owners stage TERM before KILL; Windows owners terminate immediately. This
// layer reacts to cancellation; callers own deadlines, teardown ladders, and
// cause classification.

package subprocesslocal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// SpawnInternals are injectable process, spill, and platform operations.
type SpawnInternals struct {
	// SpillDir is the directory for spill files (defaults to a private temp dir).
	SpillDir string
	// OnSpillFailure receives spill failures; bare callers get a stderr line.
	OnSpillFailure SpillFailureReporter
	// Taskkill is the Windows tree-termination runner (defaults to `taskkill /PID <pid> /T /F`).
	Taskkill func(pid int)
	// Platform overrides the host platform (Node vocabulary) for signalling decisions.
	Platform string
	// LinuxProcessGroupLiveMember overrides the `/proc` live-member probe.
	LinuxProcessGroupLiveMember func(processGroupID, knownMember int) (member int, found bool)
}

// LocalSubprocessHandle adds the local-only synchronous final termination
// used by the owning service; it is absent from the public seam.
type LocalSubprocessHandle interface {
	subprocess.Handle
	// TerminateForHostExit force-terminates the current tree synchronously.
	TerminateForHostExit()
}

// hostPlatform is process.platform for the running host.
func hostPlatform() string { return nodePlatform(runtime.GOOS) }

// sleepTick is the liveness-poll cadence for tree-exit waits.
func sleepTick() { time.Sleep(15 * time.Millisecond) }

// AbortError is the pre-aborted spawn failure (DSH `Error` named `AbortError`).
type AbortError struct{ Message string }

func (e *AbortError) Error() string { return e.Message }

// ErrorName reports the DSH error name.
func (e *AbortError) ErrorName() string { return "AbortError" }

// ValidateSubprocessSpec validates the synchronous portion of one ordinary
// spawn request.
func ValidateSubprocessSpec(spec subprocess.SpawnSpec) error {
	if math.IsNaN(spec.GraceMs) || math.IsInf(spec.GraceMs, 0) || spec.GraceMs <= 0 || spec.GraceMs > timeout.MaxTimerDelayMs {
		return fmt.Errorf("subprocess graceMs must be a positive finite number no greater than %d", timeout.MaxTimerDelayMs)
	}
	if spec.Signal != nil && spec.Signal.Err() != nil {
		reason := "aborted"
		// DSH uses `signal.reason ?? 'aborted'`; a plain cancellation carries
		// Go's context.Canceled, which is that same reason-less case, so it
		// keeps DSH's fallback word instead of leaking "context canceled".
		if cause := context.Cause(spec.Signal); cause != nil && !errors.Is(cause, context.Canceled) {
			reason = cause.Error()
		}
		return &AbortError{Message: "aborted before spawn: " + reason}
	}
	if len(spec.Argv) == 0 || spec.Argv[0] == "" {
		return subprocess.NewSubprocessError("invalid argv: expected a non-empty program name at argv[0]", subprocess.CodeInvalidArgv, nil)
	}
	return nil
}

func graceDuration(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// observedReader wraps a caller-owned pipe so the handle can observe its end
// (DSH listens for the stream's end/close/error events).
type observedReader struct {
	io.ReadCloser
	once   sync.Once
	closed chan struct{}
}

func newObservedReader(reader io.ReadCloser) *observedReader {
	return &observedReader{ReadCloser: reader, closed: make(chan struct{})}
}

func (o *observedReader) settle() { o.once.Do(func() { close(o.closed) }) }

func (o *observedReader) Read(p []byte) (int, error) {
	n, err := o.ReadCloser.Read(p)
	if err != nil {
		o.settle()
	}
	return n, err
}

func (o *observedReader) Close() error {
	err := o.ReadCloser.Close()
	o.settle()
	return err
}

// localHandle is the common stdio, outcome, abort, and termination lifecycle.
type localHandle struct {
	spec   subprocess.SpawnSpec
	launch ManagedProcessLaunch

	stdin     io.WriteCloser
	stdout    io.ReadCloser
	stderr    io.ReadCloser
	collected subprocess.CollectedOutputs
	done      *promise[subprocess.Outcome]

	mu                 sync.Mutex
	graceTimer         *time.Timer
	terminationStarted bool
	rangeExitObserved  bool
	rangeObservation   *promise[struct{}]
	settled            bool
	stopAbort          chan struct{}
	stopAbortOnce      sync.Once
	cleanupScheduled   bool
	stopCollectors     func()
}

var _ LocalSubprocessHandle = (*localHandle)(nil)

func (h *localHandle) Stdin() io.WriteCloser                  { return h.stdin }
func (h *localHandle) Stdout() io.ReadCloser                  { return h.stdout }
func (h *localHandle) Stderr() io.ReadCloser                  { return h.stderr }
func (h *localHandle) Control() io.ReadWriteCloser            { return h.launch.Control }
func (h *localHandle) Collected() subprocess.CollectedOutputs { return h.collected }
func (h *localHandle) Done() (subprocess.Outcome, error)      { return h.done.wait() }
func (h *localHandle) Settled() <-chan struct{}               { return h.done.done }

// BindManagedProcess binds platform launch facts to the stdio, outcome,
// abort, and termination lifecycle.
func BindManagedProcess(spec subprocess.SpawnSpec, launch ManagedProcessLaunch, binding ManagedProcessBinding) LocalSubprocessHandle {
	return bindManagedProcess(spec, launch, binding, nil)
}

// bindManagedProcess binds the launch lifecycle. `beforeSettle` observes the
// settled outcome before any waiter can read it (the scope selector records a
// not-started verdict there).
func bindManagedProcess(spec subprocess.SpawnSpec, launch ManagedProcessLaunch, binding ManagedProcessBinding, beforeSettle func(subprocess.Outcome, error)) *localHandle {
	h := &localHandle{spec: spec, launch: launch, done: newObservedPromise[subprocess.Outcome](beforeSettle), stopAbort: make(chan struct{})}

	var waits []<-chan struct{}
	var collectorStreams []io.Closer
	var collectors []*OutputCollector
	bindOutput := func(mode subprocess.OutputMode, stream io.ReadCloser, label string) (io.ReadCloser, subprocess.OutputReader) {
		if stream == nil || mode.Kind == subprocess.OutputInherit {
			return nil, nil
		}
		if mode.IsCollect() {
			var spill *SpillOptions
			if mode.Collect.Spill != nil {
				spill = &SpillOptions{MaxBytes: mode.Collect.Spill.MaxBytes, Dir: binding.SpillDir, OnFailure: binding.OnSpillFailure}
			}
			collector := NewOutputCollector(mode.Collect.MaxBytes, label, spill)
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				buffer := make([]byte, 64*1024)
				for {
					n, err := stream.Read(buffer)
					if n > 0 {
						collector.Push(buffer[:n])
					}
					if err != nil {
						return
					}
				}
			}()
			waits = append(waits, ended)
			collectorStreams = append(collectorStreams, stream)
			collectors = append(collectors, collector)
			return nil, collector
		}
		observed := newObservedReader(stream)
		waits = append(waits, observed.closed)
		return observed, nil
	}
	var stdoutReader, stderrReader subprocess.OutputReader
	h.stdout, stdoutReader = bindOutput(spec.Stdio.Stdout, launch.Stdout, "stdout")
	h.stderr, stderrReader = bindOutput(spec.Stdio.Stderr, launch.Stderr, "stderr")
	h.collected = subprocess.CollectedOutputs{Stdout: stdoutReader, Stderr: stderrReader}
	var stopOnce sync.Once
	h.stopCollectors = func() {
		stopOnce.Do(func() {
			for _, stream := range collectorStreams {
				_ = stream.Close()
			}
			for _, collector := range collectors {
				collector.Seal()
			}
		})
	}
	outputStreamsClosed := make(chan struct{})
	go func() {
		for _, wait := range waits {
			<-wait
		}
		close(outputStreamsClosed)
	}()

	if spec.Signal != nil {
		go func() {
			select {
			case <-spec.Signal.Done():
				h.terminateWithReason(context.Cause(spec.Signal))
			case <-h.stopAbort:
			}
		}()
	}

	switch spec.Stdio.Stdin.Kind {
	case subprocess.StdinPipe:
		h.stdin = launch.Stdin
	case subprocess.StdinData:
		if launch.Stdin != nil {
			// Batch stdin is written and closed up front; write errors (EPIPE)
			// are best-effort.
			go func() {
				_, _ = io.WriteString(launch.Stdin, spec.Stdio.Stdin.Data)
				_ = launch.Stdin.Close()
			}()
		}
	}

	go func() {
		outcome, err := launch.Direct.wait()
		if err != nil {
			h.mu.Lock()
			h.settled = true
			h.mu.Unlock()
			h.Terminate()
			h.stopCollectors()
			h.done.reject(err)
			return
		}
		if len(waits) > 0 {
			drain := time.NewTimer(graceDuration(spec.GraceMs))
			select {
			case <-drain.C:
			case <-outputStreamsClosed:
				drain.Stop()
			}
		}
		h.mu.Lock()
		h.settled = true
		h.mu.Unlock()
		// Only harness-collected pipes are force-closed at the drain boundary.
		h.stopCollectors()
		h.done.resolve(outcome)
	}()
	return h
}

func (h *localHandle) scheduleOwnerCleanup() bool {
	cleanup, ok := h.launch.Owner.(ownerCleanup)
	if !ok {
		return false
	}
	h.mu.Lock()
	if h.cleanupScheduled {
		h.mu.Unlock()
		return true
	}
	h.cleanupScheduled = true
	h.mu.Unlock()
	go func() {
		<-h.done.done
		containOwnerCleanup(cleanup)
	}()
	return true
}

// containOwnerCleanup runs an owner's release hook, containing a thrown
// failure the way DSH's `void done.finally(...).catch(...)` does: settlement
// is already published, so a failing release must not become an uncaught
// panic that takes the host down.
func containOwnerCleanup(cleanup ownerCleanup) {
	defer func() {
		if failure := recover(); failure != nil {
			fmt.Fprintf(os.Stderr, "dsh-subprocess-local: managed-owner cleanup failed: %v\n", failure)
		}
	}()
	cleanup.Cleanup()
}

// observeRangeExit starts or reuses the managed-range exit observer. A failed
// read before direct settlement can be retried; the first confirmed absence
// is the permanent no-more-signals boundary.
func (h *localHandle) observeRangeExit() *promise[struct{}] {
	h.mu.Lock()
	if h.rangeObservation != nil {
		observation := h.rangeObservation
		h.mu.Unlock()
		return observation
	}
	observation := newPromise[struct{}]()
	h.rangeObservation = observation
	h.mu.Unlock()
	go func() {
		if err := h.launch.Owner.WaitForExit(); err != nil {
			h.mu.Lock()
			settled := h.settled
			h.mu.Unlock()
			if !settled || !h.scheduleOwnerCleanup() {
				h.mu.Lock()
				if h.rangeObservation == observation {
					h.rangeObservation = nil
				}
				h.mu.Unlock()
			}
			observation.reject(err)
			return
		}
		h.mu.Lock()
		h.rangeExitObserved = true
		if h.graceTimer != nil {
			h.graceTimer.Stop()
			h.graceTimer = nil
		}
		h.mu.Unlock()
		h.stopAbortOnce.Do(func() { close(h.stopAbort) })
		h.scheduleOwnerCleanup()
		observation.resolve(struct{}{})
	}()
	return observation
}

func (h *localHandle) kill(signal subprocess.TerminalSignal, cancellationReason error) {
	h.mu.Lock()
	observed := h.rangeExitObserved
	h.mu.Unlock()
	if observed {
		return
	}
	h.launch.Owner.Signal(signal, cancellationReason)
}

func (h *localHandle) terminateWithReason(cancellationReason error) {
	h.mu.Lock()
	if h.rangeExitObserved || h.terminationStarted {
		h.mu.Unlock()
		return
	}
	h.terminationStarted = true
	h.mu.Unlock()
	// The TERM is this call's own request, so it precedes the escalation
	// ladder: DSH signals here synchronously, before the range-exit
	// observation can resolve (`await owner.waitForExit()` yields a microtask,
	// so `kill('SIGTERM')` always runs first). Starting the observation on a
	// goroutine without that ordering let a range that vanished while the
	// observation started cancel the TERM itself, not just its escalation.
	h.launch.Owner.Signal(subprocess.SIGTERM, cancellationReason)
	h.observeRangeExit()
	h.mu.Lock()
	if !h.rangeExitObserved {
		h.graceTimer = time.AfterFunc(graceDuration(h.spec.GraceMs), func() {
			h.mu.Lock()
			h.graceTimer = nil
			h.mu.Unlock()
			h.kill(subprocess.SIGKILL, nil)
		})
	}
	h.mu.Unlock()
}

// Terminate begins the provider's termination procedure. Idempotent.
func (h *localHandle) Terminate() {
	h.terminateWithReason(errors.New("subprocess terminated before target start"))
}

// TerminateForHostExit synchronously forces final termination.
func (h *localHandle) TerminateForHostExit() { h.launch.Owner.TerminateForHostExit() }

// WaitForExit waits until the managed range is empty.
func (h *localHandle) WaitForExit(ctx context.Context) (bool, error) {
	h.mu.Lock()
	observed := h.rangeExitObserved
	h.mu.Unlock()
	if observed {
		return true, nil
	}
	return waitWithAbort(h.observeRangeExit(), ctx)
}

// fallbackOwner is the detached PGID (POSIX) / taskkill (Windows) owner.
type fallbackOwner struct {
	platform        string
	pid             int
	process         *os.Process
	taskkill        func(pid int)
	groupLiveMember func(processGroupID, knownMember int) (int, bool)
	direct          *promise[subprocess.Outcome]

	mu          sync.Mutex
	stopped     bool
	observation *promise[struct{}]
	liveMember  int
}

func (o *fallbackOwner) alive() bool {
	o.mu.Lock()
	stopped := o.stopped
	o.mu.Unlock()
	if stopped || o.pid <= 0 {
		return false
	}
	if o.platform == "win32" {
		return !o.direct.settled()
	}
	alive, definite := groupAlive(o.pid)
	if !definite {
		return !o.direct.settled()
	}
	if !alive {
		return false
	}
	if o.direct.settled() && o.platform == "linux" {
		o.mu.Lock()
		known := o.liveMember
		o.mu.Unlock()
		member, found := o.groupLiveMember(o.pid, known)
		if found && member == 0 {
			return false
		}
		if member > 0 {
			o.mu.Lock()
			o.liveMember = member
			o.mu.Unlock()
		}
	}
	return true
}

func (o *fallbackOwner) signalTree(signal subprocess.TerminalSignal) {
	if o.pid <= 0 {
		return
	}
	if o.platform == "win32" {
		o.taskkill(o.pid)
		return
	}
	if err := signalGroup(o.pid, signal); err != nil && o.process != nil {
		_ = signalProcess(o.process, signal)
	}
}

func (o *fallbackOwner) Signal(signal subprocess.TerminalSignal, _ error) {
	if !o.alive() {
		o.mu.Lock()
		o.stopped = true
		o.mu.Unlock()
		return
	}
	o.signalTree(signal)
}

func (o *fallbackOwner) WaitForExit() error {
	o.mu.Lock()
	if o.stopped {
		o.mu.Unlock()
		return nil
	}
	if o.observation == nil {
		observation := newPromise[struct{}]()
		o.observation = observation
		go func() {
			for o.alive() {
				sleepTick()
			}
			o.mu.Lock()
			o.stopped = true
			o.mu.Unlock()
			observation.resolve(struct{}{})
		}()
	}
	observation := o.observation
	o.mu.Unlock()
	_, err := observation.wait()
	return err
}

func (o *fallbackOwner) TerminateForHostExit() {
	o.mu.Lock()
	stopped := o.stopped
	o.mu.Unlock()
	if !stopped {
		o.signalTree(subprocess.SIGKILL)
	}
}

// lookPathIn resolves a bare program against the child's PATH (libuv
// searches the PATH of the environment handed to the child).
func lookPathIn(program string, env map[string]string, cwd string) (string, error) {
	if hostPlatform() == "win32" {
		if resolved, ok := ResolveWindowsExecutable(program, cwd, env, nil, nil); ok {
			return resolved, nil
		}
		return "", &exec.Error{Name: program, Err: exec.ErrNotFound}
	}
	if strings.Contains(program, "/") {
		return program, nil
	}
	for _, directory := range filepath.SplitList(env["PATH"]) {
		if directory == "" {
			directory = "."
		}
		candidate := filepath.Join(directory, program)
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(cwd, candidate)
		}
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", &exec.Error{Name: program, Err: exec.ErrNotFound}
}

func environList(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	list := make([]string, 0, len(keys))
	for _, key := range keys {
		list = append(list, key+"="+env[key])
	}
	return list
}

// SpawnSubprocess spawns one detached PGID/taskkill fallback and binds the
// common lifecycle.
func SpawnSubprocess(spec subprocess.SpawnSpec, internals SpawnInternals) (LocalSubprocessHandle, error) {
	binding, err := PrepareManagedProcessBinding(internals.SpillDir, internals.OnSpillFailure)
	if err != nil {
		return nil, err
	}
	platform := internals.Platform
	if platform == "" {
		platform = hostPlatform()
	}
	env, err := TargetEnvironment(spec.Argv, spec.Cwd, spec.Env, spec.Stdio.Control)
	if err != nil {
		return nil, err
	}
	direct := newPromise[subprocess.Outcome]()
	launch := ManagedProcessLaunch{Direct: direct}

	cmd := &exec.Cmd{Args: append([]string(nil), spec.Argv...), Dir: spec.Cwd, Env: environList(env)}
	var parentEnds, childEnds []io.Closer
	closeAll := func(list []io.Closer) {
		for _, closer := range list {
			_ = closer.Close()
		}
	}
	if spec.Stdio.Stdin.Kind != subprocess.StdinIgnore {
		reader, writer, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		cmd.Stdin = reader
		childEnds = append(childEnds, reader)
		parentEnds = append(parentEnds, writer)
		launch.Stdin = writer
	}
	output := func(mode subprocess.OutputMode, inherit *os.File) (io.ReadCloser, *os.File, error) {
		if mode.Kind == subprocess.OutputInherit {
			return nil, inherit, nil
		}
		reader, writer, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		childEnds = append(childEnds, writer)
		parentEnds = append(parentEnds, reader)
		return reader, writer, nil
	}
	var stdoutFile, stderrFile *os.File
	if launch.Stdout, stdoutFile, err = output(spec.Stdio.Stdout, os.Stdout); err != nil {
		closeAll(parentEnds)
		closeAll(childEnds)
		return nil, err
	}
	if launch.Stderr, stderrFile, err = output(spec.Stdio.Stderr, os.Stderr); err != nil {
		closeAll(parentEnds)
		closeAll(childEnds)
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = stdoutFile, stderrFile
	if spec.Stdio.Control == "pipe" {
		parent, child, err := controlPair()
		if err != nil {
			closeAll(parentEnds)
			closeAll(childEnds)
			return nil, err
		}
		cmd.ExtraFiles = make([]*os.File, subprocess.SubprocessControlFD-2)
		cmd.ExtraFiles[subprocess.SubprocessControlFD-3] = child
		childEnds = append(childEnds, child)
		launch.Control = parent
	}
	configureDetached(cmd, platform)

	var startErr error
	cmd.Path, startErr = lookPathIn(spec.Argv[0], env, spec.Cwd)
	if startErr == nil {
		startErr = cmd.Start()
		// Node reports the spawn file as passed (`spawn <argv[0]> ENOENT`,
		// error.path = argv[0]), not the PATH-resolved one; consumers that
		// attribute a failure to argv[0] (dsh-sandbox IsRunnerSpawnFailure)
		// depend on that.
		var pathErr *fs.PathError
		if errors.As(startErr, &pathErr) && pathErr.Op == "fork/exec" && pathErr.Path != spec.Argv[0] {
			pathErr.Path = spec.Argv[0]
		}
	}
	closeAll(childEnds)
	owner := &fallbackOwner{platform: platform, direct: direct, taskkill: internals.Taskkill, groupLiveMember: internals.LinuxProcessGroupLiveMember}
	if owner.taskkill == nil {
		owner.taskkill = TaskkillProcessTree
	}
	if owner.groupLiveMember == nil {
		owner.groupLiveMember = func(group, known int) (int, bool) {
			return LinuxProcessGroupLiveMember(group, known, defaultInspectorInternals())
		}
	}
	if startErr != nil {
		// Node reports spawn failures asynchronously through `error`; the
		// handle exists and its outcome rejects.
		if spec.Stdio.Stdin.Kind == subprocess.StdinPipe && launch.Stdin != nil {
			_ = launch.Stdin.Close()
		}
		for _, stream := range []io.ReadCloser{launch.Stdout, launch.Stderr} {
			if stream != nil {
				_ = stream.Close()
			}
		}
		direct.reject(startErr)
	} else {
		owner.pid = cmd.Process.Pid
		owner.process = cmd.Process
		go func() {
			_ = cmd.Wait()
			direct.resolve(outcomeOf(cmd.ProcessState))
		}()
	}
	launch.Owner = owner
	return bindManagedProcess(spec, launch, binding, nil), nil
}
