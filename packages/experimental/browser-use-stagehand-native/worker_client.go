// Port of DSH packages/experimental/browser-use-stagehand-native/src/worker-client.ts:
// the client side of one attachment worker.
//
// The worker is an in-process driver instance (worker.go), so "termination"
// releases its CDP connection instead of killing a thread. Everything else is
// DSH's contract: initialization is awaited through a `ready` frame, cleanup
// sends `close` and is bounded by the shutdown grace, an undrained close
// reports STAGEHAND_CLEANUP_FAILED, and a worker that exited fails active and
// later operations.

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// WorkerClosedMessage is DSH's text for a call on a closed worker.
const WorkerClosedMessage = "Stagehand browser Worker is closed"

// CleanupTimedOutMessage is DSH's timer rejection text for the close race.
const CleanupTimedOutMessage = "Stagehand connection cleanup timed out"

// CleanupWarningPrefix is the warning DSH logs when SDK cleanup did not finish.
const CleanupWarningPrefix = "Stagehand SDK cleanup did not finish: "

// errCleanupTimedOut is DSH's timer rejection for the close race.
var errCleanupTimedOut = errors.New(CleanupTimedOutMessage)

// DrainMessagePrefix is the drain failure DSH reports.
const DrainMessagePrefix = "Stagehand SDK requests did not drain: "

// WorkerPeer is the client-side view of one attachment worker (DSH's `Worker`
// object: postMessage, terminate, and its exit/error notifications).
type WorkerPeer interface {
	// Send posts one frame (DSH `worker.postMessage`).
	Send(frame any) error
	// Terminate stops the worker and returns its exit code.
	Terminate() (int, error)
	// Exit closes when the worker terminated.
	Exit() <-chan struct{}
	// ExitCode is the exit code once Exit closed.
	ExitCode() int
	// ExitError is the worker's uncaught failure, when it had one.
	ExitError() error
}

// workerFactory starts one attachment worker (DSH `new Worker(entry, {...})`).
// It is the package seam that replaces DSH's Worker fixture.
var workerFactory = func(data WorkerData, lookup llmLookup) (WorkerPeer, error) {
	worker, err := StartWorker(data, lookup)
	if err != nil {
		return nil, err
	}
	return worker, nil
}

// promise is one settle-once result (DSH's Promise in the same places).
type promise[T any] struct {
	done  chan struct{}
	once  sync.Once
	value T
	err   error
}

// newPromise creates one unsettled promise.
func newPromise[T any]() *promise[T] { return &promise[T]{done: make(chan struct{})} }

// resolve settles the promise with a value.
func (p *promise[T]) resolve(value T) {
	p.once.Do(func() {
		p.value = value
		close(p.done)
	})
}

// reject settles the promise with a failure.
func (p *promise[T]) reject(err error) {
	p.once.Do(func() {
		p.err = err
		close(p.done)
	})
}

// await waits for settlement.
func (p *promise[T]) await() (T, error) {
	<-p.done
	return p.value, p.err
}

// settled reports whether the promise settled without blocking.
func (p *promise[T]) settled() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// result reads a settled promise's outcome.
func (p *promise[T]) result() (T, error) {
	<-p.done
	return p.value, p.err
}

// BrowserWorkerRuntime is one live Session's attachment worker and its
// lifetime (DSH's returned `NativeBrowserRuntime`).
type BrowserWorkerRuntime struct {
	peer     WorkerPeer
	config   NativeBrowserConfig
	lifetime context.Context
	warn     func(string)

	closed    atomic.Bool
	stopping  atomic.Bool
	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

// OpenBrowserWorker connects Stagehand through an isolated worker that
// receives no ambient environment (DSH `openBrowserWorker`).
func OpenBrowserWorker(c context.Context, config NativeBrowserConfig, warn func(string), lookup llmLookup) (*BrowserWorkerRuntime, error) {
	if err := waitError(c); err != nil {
		return nil, err
	}
	// The worker boundary validates its own configuration, exactly as DSH's
	// `worker.ts` parses `workerData` before opening anything.
	data, err := ParseWorkerData(workerDataValue(config))
	if err != nil {
		return nil, err
	}
	peer, err := workerFactory(data, lookup)
	if err != nil {
		return nil, err
	}
	lifetime, abortLifetime := context.WithCancelCause(context.Background())
	runtime := &BrowserWorkerRuntime{
		peer: peer, config: config, lifetime: lifetime, warn: warn,
		closeDone: make(chan struct{}),
	}
	runtime.watchExit(abortLifetime)
	// A caller cancellation during initialization terminates the worker.
	stopOpening := context.AfterFunc(c, func() { _, _ = peer.Terminate() })
	defer stopOpening()
	if _, err := Request(peer, "ready", nil, lifetime); err != nil {
		failure := err
		if cause := context.Cause(lifetime); cause != nil {
			failure = cause
		}
		_, _ = peer.Terminate()
		if cause := context.Cause(c); cause != nil {
			return nil, cause
		}
		return nil, failure
	}
	if err := waitError(c); err != nil {
		_, _ = peer.Terminate()
		return nil, err
	}
	if cause := context.Cause(lifetime); cause != nil {
		_, _ = peer.Terminate()
		return nil, cause
	}
	return runtime, nil
}

// workerDataValue projects one resolved configuration as the untrusted worker
// payload (DSH's `workerData` object).
func workerDataValue(config NativeBrowserConfig) map[string]any {
	value := map[string]any{
		"headless":           config.Headless,
		"mode":               config.Mode,
		"operationTimeoutMs": config.OperationTimeoutMs,
		"shutdownGraceMs":    config.ShutdownGraceMs,
	}
	model := map[string]any{"modelName": config.Model.ModelName, "apiKey": config.Model.APIKey}
	if config.Model.Headers != nil {
		headers := make(map[string]any, len(config.Model.Headers))
		for name, header := range config.Model.Headers {
			headers[name] = header
		}
		model["headers"] = headers
	}
	value["model"] = model
	if config.CDPEndpoint != "" {
		value["cdpEndpoint"] = config.CDPEndpoint
	}
	if config.ExecutablePath != "" {
		value["executablePath"] = config.ExecutablePath
	}
	return value
}

// watchExit turns one worker exit into the lifetime abort DSH's listeners
// produce.
func (r *BrowserWorkerRuntime) watchExit(abort context.CancelCauseFunc) {
	go func() {
		<-r.peer.Exit()
		// DSH removes its listeners once cleanup finished, so a close's own
		// termination does not abort the lifetime.
		if r.stopping.Load() {
			return
		}
		if err := r.peer.ExitError(); err != nil {
			abort(NewStagehandError(err.Error(), CodeWorkerFailed, err))
			return
		}
		abort(NewStagehandError(fmt.Sprintf("Stagehand browser Worker exited (%d)", r.peer.ExitCode()), CodeWorkerFailed, nil))
	}()
}

// Execute runs one operation through the worker (DSH's `execute`).
func (r *BrowserWorkerRuntime) Execute(c context.Context, method BrowserMethod, args json.RawMessage) (any, error) {
	if err := waitError(c); err != nil {
		return nil, err
	}
	if cause := context.Cause(r.lifetime); cause != nil {
		return nil, cause
	}
	if r.closed.Load() {
		return nil, NewStagehandError(WorkerClosedMessage, CodeWorkerFailed, nil)
	}
	// A canceled operation closes the connection, so work the upstream API
	// cannot abort stops with the transport; a later call reconnects.
	stop := context.AfterFunc(c, func() { _ = r.Close() })
	defer stop()
	value, err := Request(r.peer, string(method), args, r.lifetime)
	if err != nil {
		if cause := context.Cause(c); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	if cause := context.Cause(c); cause != nil {
		return nil, cause
	}
	return value, nil
}

// Close releases the connection: it awaits SDK drainage, then terminates the
// worker. A drained close permits a later reconnection; an undrained one
// reports STAGEHAND_CLEANUP_FAILED (DSH's `close`).
func (r *BrowserWorkerRuntime) Close() error {
	r.closeOnce.Do(func() {
		r.closed.Store(true)
		go func() {
			r.closeErr = r.drainAndTerminate()
			close(r.closeDone)
		}()
	})
	<-r.closeDone
	return r.closeErr
}

// drainAndTerminate runs the bounded close sequence.
func (r *BrowserWorkerRuntime) drainAndTerminate() error {
	grace := r.config.ShutdownGrace()
	if grace <= 0 {
		grace = 5 * time.Second
	}
	// DSH races the close request against a timer that rejects with the cleanup
	// message; a context deadline cause carries the same text through Request.
	drainCtx, cancel := context.WithDeadlineCause(r.lifetime, time.Now().Add(grace), errCleanupTimedOut)
	_, drainErr := Request(r.peer, "close", nil, drainCtx)
	cancel()
	var failure error
	if drainErr != nil {
		if errors.Is(drainErr, errCleanupTimedOut) {
			drainErr = errCleanupTimedOut
		}
		if r.warn != nil {
			r.warn(CleanupWarningPrefix + drainErr.Error())
		}
		failure = NewStagehandDrainError(DrainMessagePrefix+drainErr.Error(), drainErr)
	}
	// DSH's `finally { await terminate(); worker.removeAllListeners() }`: the
	// listeners stop only after termination, and a termination failure replaces
	// the drain failure.
	r.stopping.Store(true)
	if _, err := r.peer.Terminate(); err != nil {
		return err
	}
	return failure
}

// IsDrainFailure reports whether err is a StagehandDrainError (DSH
// `instanceof StagehandDrainError`).
func IsDrainFailure(err error) bool {
	var drain *StagehandDrainError
	return errors.As(err, &drain)
}
