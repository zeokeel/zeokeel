// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/worker.ts.
//
// Managed Node process shared by temporary and owner-retained evaluations.
// DSH runs this on one event loop; here one mutex guards the worker and its
// active evaluation, and callbacks arrive from the control reader, the
// output readers, timers, and the exit watcher.

package ptcruntimenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

func messageOf(err error) string {
	if err == nil {
		return "undefined"
	}
	return err.Error()
}

// workerServices are the provider services one process uses.
type workerServices struct {
	files      fs.FileSystem
	subprocess subprocess.Runtime
	sandbox    sandbox.SandboxProvider
	// bootstrap materializes the embedded bootstrap on the host.
	bootstrap func() (string, error)
}

// completionFuture is a validated run result (DSH `evaluation.completion`).
type completionFuture struct {
	done   chan struct{}
	result ProgramResult
	err    error
}

// evaluation is one program run on a worker; fields are guarded by the worker mutex.
type evaluation struct {
	settled      bool
	completion   *completionFuture
	data         ProgramBootData
	spec         ptcruntime.PtcRunSpec
	bindings     bindingSet
	bindingCtx   context.Context
	pending      int
	pendingBytes int
	ledger       *OutputLedger
	output       []ptcruntime.PtcOutput
	result       chan ptcruntime.PtcRunResult
	timer        *time.Timer
	stopAbort    func() bool
}

// termination is DSH's memoized `termination` promise.
type termination struct {
	done    chan struct{}
	drained bool
	err     error
}

// ProgramWorker is one managed process; all mutable program state belongs to
// this process alone.
type ProgramWorker struct {
	ctx      cordis.Context
	config   *ResolvedConfig
	services workerServices
	launch   LaunchConfig
	// Policy is the authority retained for the lifetime of this process.
	Policy       sandbox.SandboxExecutionPolicy
	mode         *ExecutionMode
	retainsState bool

	unregister func()
	controller context.Context
	abort      context.CancelFunc

	mu                    sync.Mutex
	confined              *sandbox.ConfinedArgv
	handle                subprocess.Handle
	channel               *processRPC
	stdout, stderrStream  *outputStream
	active                *evaluation
	running               bool
	cleanupPending        bool
	ready                 bool
	stderr                string
	controlFailure        *string
	terminating           *termination
	starting              chan struct{}
	exitOutcome           *subprocess.Outcome
	images                map[string]attachment.ImageAttachmentRef
	pendingInitialization *string
	closed                bool
}

func newProgramWorker(ctx cordis.Context, config *ResolvedConfig, services workerServices, launch LaunchConfig, policy sandbox.SandboxExecutionPolicy,
	processes *PolicyProcesses, mode *ExecutionMode, retainsState bool, pendingInitialization *string) *ProgramWorker {
	controller, abort := context.WithCancel(context.Background())
	w := &ProgramWorker{
		ctx: ctx, config: config, services: services, launch: launch, Policy: policy, mode: mode, retainsState: retainsState,
		controller: controller, abort: abort, images: map[string]attachment.ImageAttachmentRef{}, pendingInitialization: pendingInitialization,
	}
	w.unregister = processes.Register(policy, w.Dispose)
	return w
}

// Closed reports whether the process was closed.
func (w *ProgramWorker) Closed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

// CleanupComplete reports whether termination succeeded and this process no
// longer needs cleanup retries.
func (w *ProgramWorker) CleanupComplete() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed && !w.cleanupPending
}

// reserve is DSH `assertIdle` plus the synchronous `running = true` that
// follows it: reuse is rejected until the previous evaluation and required
// cleanup settle.
func (w *ProgramWorker) reserve() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running {
		return ptcruntime.NewPtcRuntimeError("persistent PTC does not accept concurrent runs for one state owner", ptcruntime.PTC_RUNTIME_CONFLICT, nil)
	}
	if w.cleanupPending {
		return ptcruntime.NewPtcRuntimeError("persistent PTC environment cleanup is incomplete; release the owner before running another program", ptcruntime.PTC_RUNTIME_UNAVAILABLE, nil)
	}
	w.running = true
	return nil
}

// Run evaluates a program, retaining this process only for an enabled state
// owner. The caller has reserved the worker.
func (w *ProgramWorker) Run(spec ptcruntime.PtcRunSpec, bindings bindingSet, bindingCtx context.Context) ptcruntime.PtcRunResult {
	defer func() {
		w.mu.Lock()
		w.running = false
		w.mu.Unlock()
	}()
	runSandbox := &ptcruntime.PtcRunSandbox{Mode: w.Policy.Mode, Denied: false}
	result := w.evaluate(spec, bindings, bindingCtx)
	w.mu.Lock()
	confined := w.confined
	w.mu.Unlock()
	if confined != nil {
		runSandbox.Enforcement = confined.Enforcement
		if result.Error != nil && result.Error.Kind != "sandbox-unavailable" {
			message := strings.ToLower(result.Error.Message)
			for _, signature := range confined.DenialSignatures {
				if strings.Contains(message, strings.ToLower(signature)) {
					runSandbox.Denied = true
					break
				}
			}
		}
	}
	result.Sandbox = runSandbox
	return result
}

func (w *ProgramWorker) message(message string) string {
	if w.retainsState {
		return message + "; retained variables were cleared"
	}
	return message
}

func formatTimeout(spec ptcruntime.PtcRunSpec) string {
	if spec.TimeoutMs == nil {
		return "null"
	}
	return formatJSNumber(*spec.TimeoutMs)
}

func signalAborted(signal context.Context) bool {
	return signal != nil && signal.Err() != nil
}

func signalReason(signal context.Context) string {
	if signal == nil {
		return "undefined"
	}
	if cause := context.Cause(signal); cause != nil {
		return cause.Error()
	}
	return messageOf(signal.Err())
}

func (w *ProgramWorker) evaluate(spec ptcruntime.PtcRunSpec, bindings bindingSet, bindingCtx context.Context) ptcruntime.PtcRunResult {
	ledger := NewOutputLedger(w.config.MaxOutputBytes)
	w.mu.Lock()
	if w.exitOutcome != nil {
		outcome := *w.exitOutcome
		w.mu.Unlock()
		var failure ptcruntime.PtcRunFailure
		if signalAborted(spec.Signal) {
			failure = ptcruntime.PtcRunFailure{Kind: "abort", Message: w.message("execution canceled")}
		} else {
			failure = ptcruntime.PtcRunFailure{Kind: "worker-exit", Message: w.message(w.exitMessage(outcome))}
		}
		if _, err := w.terminate(); err != nil {
			return ledger.Failure(nil, ptcruntime.PtcRunFailure{Kind: "worker-exit", Message: "managed process cleanup failed: " + messageOf(err)})
		}
		return ledger.Failure(nil, failure)
	}
	w.stderr = ""
	names := make([]ProgramNamespace, 0, len(bindings.order))
	for _, global := range bindings.order {
		namespace := bindings.byName[global]
		functionNames := sortedFunctionNames(namespace.Functions)
		names = append(names, ProgramNamespace{Global: namespace.Global, Names: functionNames, ErrorClass: namespace.ErrorClass})
	}
	ev := &evaluation{
		data: ProgramBootData{
			ProgramFormat: w.mode.Format, RetainsState: w.retainsState, Initialization: w.pendingInitialization,
			MaxOutputBytes: w.config.MaxOutputBytes, DiscardCompletion: spec.DiscardCompletion, Namespaces: names,
		},
		spec: spec, bindings: bindings, bindingCtx: bindingCtx, ledger: ledger,
		result: make(chan ptcruntime.PtcRunResult, 1),
	}
	w.active = ev
	if spec.TimeoutMs != nil {
		ev.timer = time.AfterFunc(millis(*spec.TimeoutMs), func() {
			w.mu.Lock()
			started := ev.completion != nil
			w.mu.Unlock()
			phase := "before code started"
			if started {
				phase = "during execution"
			}
			w.finish(ev, &ptcruntime.PtcRunFailure{Kind: "timeout", Message: fmt.Sprintf("execution timed out %s (%sms)", phase, formatTimeout(spec))}, nil, false, !started)
		})
	}
	w.mu.Unlock()
	onAbort := func() {
		w.mu.Lock()
		started := ev.completion != nil
		w.mu.Unlock()
		message := "execution canceled"
		if !w.retainsState {
			message = signalReason(spec.Signal)
		}
		w.finish(ev, &ptcruntime.PtcRunFailure{Kind: "abort", Message: message}, nil, false, !started)
	}
	if signalAborted(spec.Signal) {
		onAbort()
	} else {
		if spec.Signal != nil {
			stop := context.AfterFunc(spec.Signal, onAbort)
			w.mu.Lock()
			ev.stopAbort = stop
			w.mu.Unlock()
		}
		code, err := w.mode.StripTypes(spec.Program)
		if err != nil {
			// A parse failure before startup has no process state or authority to retain.
			w.mu.Lock()
			ready := w.ready
			w.mu.Unlock()
			w.finish(ev, &ptcruntime.PtcRunFailure{Kind: "exception", Message: messageOf(err)}, nil, false, !ready)
			return <-ev.result
		}
		w.mu.Lock()
		ev.data.Code = code
		ready := w.ready
		settled := ev.settled
		w.mu.Unlock()
		if !settled {
			if ready {
				w.dispatch(ev)
			} else {
				starting := make(chan struct{})
				w.mu.Lock()
				w.starting = starting
				w.mu.Unlock()
				go func() {
					err := w.start(spec.Cwd)
					close(starting)
					if err != nil {
						kind := "worker-exit"
						var unavailable *sandbox.SandboxUnavailableError
						w.mu.Lock()
						confined := w.confined
						w.mu.Unlock()
						if errors.As(err, &unavailable) || (confined != nil && sandbox.IsRunnerSpawnFailure(err, confined.Argv[0], spec.Cwd)) {
							kind = "sandbox-unavailable"
						}
						w.fail(kind, messageOf(err))
					}
				}()
			}
		}
	}
	return <-ev.result
}

func sortedFunctionNames(functions map[string]ptcruntime.PtcBindingFunction) []string {
	names := make([]string, 0, len(functions))
	for name := range functions {
		names = append(names, name)
	}
	sortStrings(names)
	return names
}

// admit admits one output entry for the active evaluation (lock held).
func (w *ProgramWorker) admitLocked(ev *evaluation, entry ptcruntime.PtcOutput) {
	if ev.ledger.Truncated {
		return
	}
	if !ev.ledger.Admit(entry, &ev.output) {
		w.truncateOutputLocked(ev)
	}
}

// truncateOutputLocked records truncation and notifies the program (lock held).
func (w *ProgramWorker) truncateOutputLocked(ev *evaluation) {
	ev.ledger.Truncated = true
	channel := w.channel
	if ev.settled || w.closed || channel == nil || channel.Closed() {
		return
	}
	go func() {
		if err := channel.Event("discardOutput"); err != nil {
			w.mu.Lock()
			relevant := w.active == ev && !ev.settled && !w.closed && !channel.Closed()
			w.mu.Unlock()
			if relevant {
				w.fail("protocol", "failed to send output-discard notification: "+messageOf(err))
			}
		}
	}()
}

// finish settles an evaluation once and starts its cleanup (DSH `evaluation.finish`).
func (w *ProgramWorker) finish(ev *evaluation, failure *ptcruntime.PtcRunFailure, value any, hasValue, discard bool) {
	w.mu.Lock()
	if ev.settled {
		w.mu.Unlock()
		return
	}
	ev.settled = true
	if ev.timer != nil {
		ev.timer.Stop()
	}
	if ev.stopAbort != nil {
		ev.stopAbort()
	}
	initializationIncomplete := w.pendingInitialization != nil
	if initializationIncomplete && failure != nil && failure.Kind == "exception" {
		failure = &ptcruntime.PtcRunFailure{Kind: failure.Kind, Message: w.message(failure.Message)}
	}
	w.mu.Unlock()
	go func() {
		completed, err := w.cleanupEvaluation(ev, failure, value, hasValue, discard, initializationIncomplete)
		w.mu.Lock()
		if err != nil {
			completed = ev.ledger.Failure(ev.output, ptcruntime.PtcRunFailure{Kind: "worker-exit", Message: "managed process cleanup failed: " + messageOf(err)})
		}
		if w.active == ev {
			w.active = nil
		}
		w.mu.Unlock()
		ev.result <- completed
	}()
}

func (w *ProgramWorker) cleanupEvaluation(ev *evaluation, failure *ptcruntime.PtcRunFailure, value any, hasValue, discard, initializationIncomplete bool) (ptcruntime.PtcRunResult, error) {
	interrupted := failure != nil && (failure.Kind == "timeout" || failure.Kind == "abort")
	preserved := w.retainsState && !initializationIncomplete && !discard
	if preserved && interrupted {
		preserved = w.interruptEvaluation(ev)
	}
	drained := true
	if !preserved {
		var err error
		if drained, err = w.terminate(); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
	}
	if interrupted && w.retainsState {
		state := "cleared"
		if preserved {
			state = "preserved"
		}
		failure = &ptcruntime.PtcRunFailure{Kind: failure.Kind, Message: failure.Message + "; retained variables were " + state}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var completed ptcruntime.PtcRunResult
	if failure != nil {
		completed = ev.ledger.Failure(ev.output, *failure)
	} else {
		completed = ev.ledger.Success(ev.output, value, hasValue)
	}
	if !drained {
		return ev.ledger.Failure(ev.output, ptcruntime.PtcRunFailure{Kind: "worker-exit", Message: "managed process exited but its output did not drain cleanly"}), nil
	}
	return completed, nil
}

// interruptEvaluation reports true when evaluation settlement was confirmed
// with the process still available for reuse.
func (w *ProgramWorker) interruptEvaluation(ev *evaluation) bool {
	w.mu.Lock()
	channel, completion, closed := w.channel, ev.completion, w.closed
	w.mu.Unlock()
	if channel == nil || channel.Closed() || closed || completion == nil {
		return false
	}
	timer := time.NewTimer(millis(w.config.StopGraceMs))
	defer timer.Stop()
	if err := channel.Event("revoke"); err != nil {
		return false
	}
	select {
	case <-completion.done:
		if completion.err != nil {
			// Only a validated run result confirms settlement.
			return false
		}
		return w.controller.Err() == nil
	case <-timer.C:
		return false
	case <-w.controller.Done():
		return false
	}
}

// Dispose cancels active work and awaits managed process termination and
// output drainage.
func (w *ProgramWorker) Dispose(context.Context) error {
	w.mu.Lock()
	active := w.active
	w.mu.Unlock()
	if active != nil {
		w.finish(active, &ptcruntime.PtcRunFailure{Kind: "abort", Message: "PTC environment disposed"}, nil, false, true)
	}
	_, err := w.terminate()
	return err
}

// terminate terminates the process; it reports whether its output pipes
// drained cleanly. A failure clears the memo so cleanup can be retried.
func (w *ProgramWorker) terminate() (bool, error) {
	w.mu.Lock()
	if t := w.terminating; t != nil {
		w.mu.Unlock()
		<-t.done
		return t.drained, t.err
	}
	w.closed = true
	w.images = map[string]attachment.ImageAttachmentRef{}
	w.cleanupPending = true
	t := &termination{done: make(chan struct{})}
	w.terminating = t
	channel, starting := w.channel, w.starting
	w.mu.Unlock()
	w.abort()
	if channel != nil {
		channel.Close()
	}
	if starting != nil {
		// Evaluation reports startup failure; cleanup still owns any process already created.
		<-starting
	}
	w.mu.Lock()
	handle, stdout, stderr := w.handle, w.stdout, w.stderrStream
	w.mu.Unlock()
	drained := true
	var err error
	if handle != nil {
		drained, err = terminateProcess(handle, w.config.GraceMs, stdout, stderr)
	}
	if err != nil {
		w.mu.Lock()
		w.terminating = nil
		w.mu.Unlock()
	} else {
		if w.unregister != nil {
			w.unregister()
		}
		w.mu.Lock()
		w.cleanupPending = false
		w.mu.Unlock()
		if !drained {
			w.ctx.Logger().Warn("Node process exited but its output did not drain cleanly", nil)
		}
	}
	t.drained, t.err = drained, err
	close(t.done)
	return drained, err
}

// fail finishes the active evaluation with a process failure, or terminates
// an idle process.
func (w *ProgramWorker) fail(kind, message string) {
	w.mu.Lock()
	active, closed := w.active, w.closed
	w.mu.Unlock()
	if active != nil {
		w.finish(active, &ptcruntime.PtcRunFailure{Kind: kind, Message: w.message(message)}, nil, false, true)
		return
	}
	if !closed {
		w.ctx.Logger().Warn(message, nil)
	}
	go func() {
		if _, err := w.terminate(); err != nil {
			w.ctx.Logger().Warn(messageOf(err), nil)
		}
	}()
}

func (w *ProgramWorker) dispatch(ev *evaluation) {
	w.mu.Lock()
	channel := w.channel
	future := &completionFuture{done: make(chan struct{})}
	ev.completion = future
	cwd, data := ev.spec.Cwd, ev.data
	w.mu.Unlock()
	if channel == nil {
		return
	}
	reply := channel.Call("run", cwd, data)
	go func() {
		answer := <-reply
		if answer.err != nil {
			future.err = answer.err
		} else {
			future.result, future.err = ReadProgramResult(answer.result)
		}
		close(future.done)
		if future.err != nil {
			w.mu.Lock()
			relevant := w.active == ev && !ev.settled && !channel.Closed()
			w.mu.Unlock()
			if relevant {
				w.fail("protocol", messageOf(future.err))
			}
			return
		}
		result := future.result
		w.mu.Lock()
		if ev.settled {
			w.mu.Unlock()
			return
		}
		if w.pendingInitialization != nil && result.Error == nil {
			w.mu.Unlock()
			w.fail("protocol", "environment initialization completed without Host acceptance")
			return
		}
		if result.OutputTruncated {
			w.truncateOutputLocked(ev)
		}
		stdout, stderr := w.stdout, w.stderrStream
		w.mu.Unlock()
		// Raw stdio can be queued beside the RPC result on separate pipes.
		deadline := time.Now().Add(50 * time.Millisecond)
		stdout.quiesce(deadline)
		stderr.quiesce(deadline)
		w.finish(ev, result.Error, result.Value, result.HasValue, false)
	}()
}

func (w *ProgramWorker) withControlFailure(message string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.controlFailure == nil {
		return message
	}
	return message + "; control channel failed: " + *w.controlFailure
}

func (w *ProgramWorker) exitMessage(outcome subprocess.Outcome) string {
	code := "null"
	if outcome.ExitCode != nil {
		code = fmt.Sprint(*outcome.ExitCode)
	}
	signal := "null"
	if outcome.Signal != "" {
		signal = outcome.Signal
	}
	w.mu.Lock()
	stderr := w.stderr
	w.mu.Unlock()
	message := fmt.Sprintf("Node process exited (%s, signal %s)", code, signal)
	if stderr != "" {
		message += ": " + stderr
	}
	return w.withControlFailure(message)
}

func (w *ProgramWorker) registerImage(image *ptcruntime.PtcImage) PtcImageWire {
	id := string(crypto.RandomUUID())
	w.mu.Lock()
	w.images[id] = image.Attachment
	w.mu.Unlock()
	return PtcImageWire{Kind: "image", ID: id, AttachmentID: string(image.Attachment.AttachmentID), Path: image.Path, Width: image.Attachment.Width, Height: image.Attachment.Height}
}

func (w *ProgramWorker) start(cwd string) error {
	executable, err := w.services.subprocess.ResolveExecutable(w.controller, w.launch.Executable, nil)
	if err != nil {
		return err
	}
	if w.Closed() {
		return nil
	}
	packaged := w.launch.Kind == LaunchEmbedded
	heapFlag := "--max-old-space-size=" + formatJSNumber(w.config.MaxOldGenerationSizeMb)
	argv := []string{executable}
	if !packaged {
		argv = append(argv, heapFlag)
	}
	bootstrap, err := BootstrapArgs(w.services.files, w.launch, w.config.MaxMessageBytes, w.services.bootstrap)
	if err != nil {
		return err
	}
	argv = append(argv, bootstrap...)
	policy := w.Policy
	if policy.Mode != sandbox.ModeDangerFullAccess {
		confined, err := w.services.sandbox.Confine(w.controller, argv, policy)
		if err != nil {
			return err
		}
		w.mu.Lock()
		w.confined = &confined
		w.mu.Unlock()
	}
	if w.Closed() {
		return nil
	}
	env := map[string]*string{}
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		upper := strings.ToUpper(key)
		if !STARTUP_ENVIRONMENT_NAMES[upper] && upper != "ELECTRON_RUN_AS_NODE" {
			env[key] = nil
		}
	}
	if packaged {
		env["DSH_PTC_RUNTIME_NODE"] = subprocess.Str("1")
		env["NODE_OPTIONS"] = subprocess.Str(heapFlag + " --experimental-vm-modules")
	}
	w.mu.Lock()
	spawnArgv := argv
	if w.confined != nil {
		spawnArgv = w.confined.Argv
	}
	w.mu.Unlock()
	handle, err := w.services.subprocess.Spawn(subprocess.SpawnSpec{
		Argv: spawnArgv, Cwd: cwd, Env: env, GraceMs: w.config.GraceMs,
		Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Pipe(), Stderr: subprocess.Pipe(), Control: "pipe"},
	})
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.handle = handle
	w.mu.Unlock()
	if handle.Control() == nil || handle.Stdout() == nil || handle.Stderr() == nil {
		return errors.New("subprocess provider did not supply the requested control and output pipes")
	}
	streams := make([]*outputStream, 2)
	for index, reader := range []interface {
		Read([]byte) (int, error)
		Close() error
	}{handle.Stdout(), handle.Stderr()} {
		isStderr := index == 1
		streams[index] = newOutputStream(reader, func(text string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if isStderr {
				w.stderr = tailBytes(w.stderr+text, int(w.config.MaxOutputBytes))
			}
			if w.active != nil {
				w.admitLocked(w.active, ptcruntime.PtcOutput{Type: "text", Text: text})
			}
		}, func(err error) { w.fail("worker-exit", err.Error()) })
	}
	w.mu.Lock()
	w.stdout, w.stderrStream = streams[0], streams[1]
	w.mu.Unlock()
	maxMessageBytes := int(w.config.MaxMessageBytes)
	var channel *processRPC
	// A rejected wire call closes its endpoint before birpc can answer it.
	refuse := func(message string) error {
		w.fail("protocol", message)
		return errors.New(message)
	}
	functions := map[string]rpcMethod{
		"ready": func(args []json.RawMessage, reply func(any, error)) {
			defer reply(nil, nil)
			if !argIsNumber(args, 0, PROGRAM_PROTOCOL_VERSION) {
				w.fail("protocol", "bootstrap protocol mismatch; upgrade launch.bootstrapPath with the host")
				return
			}
			w.mu.Lock()
			if w.ready || w.active == nil {
				w.mu.Unlock()
				w.fail("protocol", "duplicate program readiness")
				return
			}
			w.ready = true
			active := w.active
			w.mu.Unlock()
			w.dispatch(active)
		},
		"initialized": func(_ []json.RawMessage, reply func(any, error)) {
			w.mu.Lock()
			ev := w.active
			if !w.ready || ev == nil || w.pendingInitialization == nil {
				w.mu.Unlock()
				reply(nil, refuse("unexpected environment initialization acknowledgement"))
				return
			}
			if ev.settled || signalAborted(ev.spec.Signal) {
				w.mu.Unlock()
				reply(nil, errors.New("PTC evaluation ended before initialization completed"))
				return
			}
			w.pendingInitialization = nil
			w.mu.Unlock()
			reply(nil, nil)
		},
		"log": func(args []json.RawMessage, reply func(any, error)) {
			defer reply(nil, nil)
			text, isString := argString(args, 0)
			w.mu.Lock()
			if !w.ready || w.active == nil || !isString {
				w.mu.Unlock()
				w.fail("protocol", "invalid program log")
				return
			}
			if !w.active.settled {
				w.admitLocked(w.active, ptcruntime.PtcOutput{Type: "text", Text: text})
			}
			w.mu.Unlock()
		},
		"image": func(args []json.RawMessage, reply func(any, error)) {
			defer reply(nil, nil)
			id, isString := argString(args, 0)
			w.mu.Lock()
			image, known := w.images[id]
			if !w.ready || w.active == nil || !isString || !known {
				w.mu.Unlock()
				w.fail("protocol", "invalid program image")
				return
			}
			if !w.active.settled {
				attached := image
				w.admitLocked(w.active, ptcruntime.PtcOutput{Type: "image", Attachment: &attached})
			}
			w.mu.Unlock()
		},
		"outputLimit": func(_ []json.RawMessage, reply func(any, error)) {
			defer reply(nil, nil)
			w.mu.Lock()
			if !w.ready || w.active == nil {
				w.mu.Unlock()
				w.fail("protocol", "idle PTC output limit")
				return
			}
			w.truncateOutputLocked(w.active)
			w.mu.Unlock()
		},
		"invoke": func(args []json.RawMessage, reply func(any, error)) {
			w.mu.Lock()
			ev := w.active
			if !w.ready || ev == nil {
				w.mu.Unlock()
				reply(nil, refuse("binding call arrived without an active PTC evaluation"))
				return
			}
			if ev.settled {
				w.mu.Unlock()
				reply(nil, errors.New("PTC evaluation ended before the binding completed"))
				return
			}
			global, _ := argString(args, 0)
			name, _ := argString(args, 1)
			var fn ptcruntime.PtcBindingFunction
			if namespace, ok := ev.bindings.get(global); ok {
				fn = namespace.Functions[name]
			}
			if !w.mode.RetainsState && fn == nil {
				w.mu.Unlock()
				reply(nil, refuse("program requested an undeclared binding"))
				return
			}
			var wire json.RawMessage
			if len(args) > 2 {
				wire = args[2]
			}
			decoded, ok := decodeBindingArgs(wire)
			if !ok {
				w.mu.Unlock()
				reply(nil, refuse("binding arguments must be lossless JSON"))
				return
			}
			size := len(wire)
			if float64(ev.pending) >= w.config.MaxPendingCalls || ev.pendingBytes+size > maxMessageBytes {
				w.mu.Unlock()
				reply(nil, refuse("pending binding calls exceed configured limits"))
				return
			}
			ev.pending++
			ev.pendingBytes += size
			bindingCtx := ev.bindingCtx
			w.mu.Unlock()
			go func() {
				value, err := InvokeBinding(bindingCtx, fn, decoded, w.registerImage)
				w.mu.Lock()
				ev.pending--
				ev.pendingBytes -= size
				settled := ev.settled
				w.mu.Unlock()
				// A late binding result must not fill the pipe shared with the next evaluation.
				if settled {
					reply(nil, errors.New("PTC evaluation ended before the binding completed"))
					return
				}
				if err != nil {
					reply(nil, err)
					return
				}
				reply(value, nil)
			}()
		},
	}
	channel = newProcessRPC(handle.Control(), maxMessageBytes, functions, func(err error, kind string) {
		if kind == rpcFailureProtocol {
			w.fail("protocol", err.Error())
			return
		}
		if kind == rpcFailureIO {
			message := err.Error()
			w.mu.Lock()
			w.controlFailure = &message
			w.mu.Unlock()
		}
		go func() {
			w.mu.Lock()
			terminate := !w.closed && w.exitOutcome == nil
			w.mu.Unlock()
			if terminate {
				handle.Terminate()
			}
		}()
	})
	w.mu.Lock()
	w.channel = channel
	closed := w.closed
	w.mu.Unlock()
	if closed {
		channel.Close()
	}
	go func() {
		outcome, err := handle.Done()
		if err != nil {
			w.mu.Lock()
			confined := w.confined
			w.mu.Unlock()
			kind := "worker-exit"
			if confined != nil && sandbox.IsRunnerSpawnFailure(err, confined.Argv[0], cwd) {
				kind = "sandbox-unavailable"
			}
			w.fail(kind, w.withControlFailure(messageOf(err)))
			return
		}
		w.mu.Lock()
		w.exitOutcome = &outcome
		w.mu.Unlock()
		drainOutput(streams[0], w.config.GraceMs)
		drainOutput(streams[1], w.config.GraceMs)
		// The RPC result can already be queued when process exit arrives.
		select {
		case <-channel.readerDone:
		case <-time.After(millis(w.config.GraceMs)):
		}
		w.mu.Lock()
		closed, confined, stderr := w.closed, w.confined, w.stderr
		w.mu.Unlock()
		if !closed {
			kind := "worker-exit"
			if confined != nil && sandbox.ClassifyRunnerFailure(outcome.ExitCode, stderr, confined.RunnerFailureRules) != nil {
				kind = "sandbox-unavailable"
			}
			w.fail(kind, w.exitMessage(outcome))
		}
	}()
	return nil
}

// tailBytes keeps the last max bytes of text on a rune boundary (DSH `slice(-max)`).
func tailBytes(text string, max int) string {
	if len(text) <= max {
		return text
	}
	start := len(text) - max
	for start < len(text) && (text[start]&0xC0) == 0x80 {
		start++
	}
	return text[start:]
}

func argString(args []json.RawMessage, index int) (string, bool) {
	if index >= len(args) {
		return "", false
	}
	var text string
	if json.Unmarshal(args[index], &text) != nil || len(args[index]) == 0 || args[index][0] != '"' {
		return "", false
	}
	return text, true
}

func argIsNumber(args []json.RawMessage, index int, expected float64) bool {
	if index >= len(args) {
		return false
	}
	var number float64
	raw := strings.TrimSpace(string(args[index]))
	if raw == "" || raw[0] == '"' || json.Unmarshal(args[index], &number) != nil {
		return false
	}
	return number == expected
}

func sortStrings(values []string) { sort.Strings(values) }

// release undoes reserve when the run is rejected before it starts.
func (w *ProgramWorker) release() {
	w.mu.Lock()
	w.running = false
	w.mu.Unlock()
}
