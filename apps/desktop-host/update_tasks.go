// Port of DSH apps/desktop-host/src/update-tasks.ts.
//
// Desktop installation admission and task inspection for the shared Web Host:
// whether stopping the Host now would interrupt work, and the admission lock
// an in-place update takes so admitted writes can finish before the final work
// check.

package desktophost

import (
	"context"
	"errors"
	"net/http"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// HasDesktopActiveTasks reports whether stopping the Host now would interrupt
// work: a generating or tool-running agent (including subagents and turns
// waiting for approval), queued inbox messages, or a running or stopping
// background job.
func HasDesktopActiveTasks(liveAgents []agent.Agent, registry jobs.JobRegistry) bool {
	for _, live := range liveAgents {
		if live.Status() == agent.StatusRunning {
			return true
		}
		inbox := live.Inbox()
		if inbox != nil && (len(inbox.NextTurn()) > 0 || len(inbox.NextStep()) > 0) {
			return true
		}
	}
	// The global roster plus each agent's own jobs, exactly as DSH passes
	// undefined followed by every live agent id.
	if hasRunningJob(registry, nil) {
		return true
	}
	for _, live := range liveAgents {
		id := live.ID()
		if hasRunningJob(registry, &id) {
			return true
		}
	}
	return false
}

// hasRunningJob reports one running or stopping job in caller's roster.
func hasRunningJob(registry jobs.JobRegistry, caller *session.SessionID) bool {
	if registry == nil {
		return false
	}
	for _, job := range registry.List(caller) {
		if job.Status == jobs.StatusRunning || job.Status == jobs.StatusStopping {
			return true
		}
	}
	return false
}

// AdmissionLock is the update admission state machine: it refuses new API
// requests while locked, drains admitted requests, and rechecks work after the
// drain. DSH keeps it in the `installDesktopUpdateTaskControl` closure; Go keeps
// it a value so the state machine is testable without a booted tree.
type AdmissionLock struct {
	mu         sync.Mutex
	cond       *sync.Cond
	locked     bool
	generation int
	stopped    bool
	pending    int
}

// NewAdmissionLock returns an unlocked admission lock.
func NewAdmissionLock() *AdmissionLock {
	lock := &AdmissionLock{}
	lock.cond = sync.NewCond(&lock.mu)
	return lock
}

// Middleware is the `connection/request` listener: while locked, every new
// request is answered 503 without reaching the shared API; admitted requests
// are counted until they finish.
func (l *AdmissionLock) Middleware(w http.ResponseWriter, r *http.Request, next func() error) error {
	l.mu.Lock()
	if l.locked {
		l.mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return nil
	}
	l.pending++
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.pending--
		l.cond.Broadcast()
		l.mu.Unlock()
	}()
	return next()
}

// Stop marks the lock stopped so a drain in progress fails instead of claiming
// an admission state the Host no longer holds.
func (l *AdmissionLock) Stop() {
	l.mu.Lock()
	l.stopped = true
	l.cond.Broadcast()
	l.mu.Unlock()
}

// Apply performs one admission action. `lock` drains admitted requests before
// the final work check; `unlock` releases admission; `inspect` only reports.
func (l *AdmissionLock) Apply(action string, signal context.Context, active func() bool) (bool, error) {
	if signal != nil {
		select {
		case <-signal.Done():
			return false, signal.Err()
		default:
		}
	}
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		return false, errors.New("desktop update: Host is stopping")
	}
	if action == UpdateUnlock {
		l.locked = false
		l.generation++
	}
	if action == UpdateLock {
		l.locked = true
		generation := l.generation + 1
		l.generation = generation
		// Read requests are not tasks; admitted writes must finish before the
		// final work check.
		for l.pending > 0 && !l.stopped {
			l.cond.Wait()
		}
		stopping := l.stopped
		superseded := generation != l.generation
		l.mu.Unlock()
		if stopping {
			return false, errors.New("desktop update: Host is stopping")
		}
		if superseded {
			return false, errors.New("desktop update: admission lock was superseded")
		}
		return active(), nil
	}
	l.mu.Unlock()
	return active(), nil
}

// InstallDesktopUpdateTaskControl registers update admission on the owning
// Host context.
//
// The returned inspector refuses new API requests while locked, drains
// admitted requests, and rechecks work.
func InstallDesktopUpdateTaskControl(ctx cordis.Context) (func(context.Context, string) (bool, error), error) {
	lock := NewAdmissionLock()
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() { lock.Stop() }}
	}); err != nil {
		return nil, err
	}
	if _, err := connection.OnRequest(ctx, lock.Middleware); err != nil {
		return nil, err
	}
	inspect := func(signal context.Context, action string) (bool, error) {
		registry, hasAgents := ctx.Get(agent.Key)
		jobRegistry, hasJobs := ctx.Get(jobs.Key)
		if !hasAgents || !hasJobs {
			return false, errors.New("desktop update: task services are unavailable")
		}
		return lock.Apply(action, signal, func() bool {
			return HasDesktopActiveTasks(registry.List(), jobRegistry)
		})
	}
	return inspect, nil
}
