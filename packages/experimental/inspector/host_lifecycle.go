// Port of DSH packages/experimental/inspector/src/host/bridge/lifecycle.ts.
//
// DSH tracks a `node:worker_threads` Worker: readiness arrives over its control
// port, a failure rejects startup, and an unexpected exit is reported once to
// the owner. The in-process Worker's readiness is its constructor's return and it
// cannot exit on its own, so this owner keeps the same observable contract —
// ready / failed startup / one shutdown with a bounded wait — without a thread
// (PARITY 偏差: 线程模型).

package inspector

import (
	"fmt"
	"sync"
	"time"
)

// WorkerLifecycle tracks one Worker's readiness and shutdown.
type WorkerLifecycle struct {
	runtime  *WorkerRuntime
	startErr error
	stopped  chan struct{}
	once     sync.Once
}

// StartWorkerLifecycle starts the Worker and records its readiness or failure.
func StartWorkerLifecycle(config WorkerConfig, hostPort *MessagePort) *WorkerLifecycle {
	runtime, err := StartInspectorWorker(config, hostPort)
	return &WorkerLifecycle{runtime: runtime, startErr: err, stopped: make(chan struct{})}
}

// WaitForReady returns the Worker's bound endpoint, or the startup failure.
//
// The timeout is accepted for source parity: an in-process construction either
// has already returned or already failed, so the deadline can never expire.
func (l *WorkerLifecycle) WaitForReady(timeoutMs int) (EndpointInfo, error) {
	if l.startErr != nil {
		return EndpointInfo{}, fmt.Errorf("inspector Worker failed: %w", l.startErr)
	}
	if l.runtime == nil {
		return EndpointInfo{}, fmt.Errorf("inspector Worker failed: no runtime")
	}
	return l.runtime.Endpoint(), nil
}

// Stop gracefully closes the Worker and fails when it cannot stop within the
// deadline.
func (l *WorkerLifecycle) Stop(timeoutMs int) error {
	var err error
	finished := make(chan struct{})
	go func() {
		l.once.Do(func() {
			if l.runtime != nil {
				err = l.runtime.Close()
			}
			close(l.stopped)
		})
		close(finished)
	}()
	select {
	case <-finished:
		return err
	case <-time.After(time.Duration(timeoutMs) * time.Millisecond):
		return fmt.Errorf("inspector Worker did not stop within %dms and was terminated", timeoutMs)
	}
}

// Terminate closes the Worker during failed initialization.
func (l *WorkerLifecycle) Terminate() error {
	return l.Stop(DefaultStopTimeoutMs)
}
