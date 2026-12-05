// Port of DSH packages/api/terminal-controller/src/retention.ts.
//
// Window holds and conservative idle reclamation for one terminal owner:
// exactly one owner orders holds, observation, and retryable process cleanup.

package terminalcontroller

import (
	"context"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// TerminalRetentionPolicy is the validated Host timing policy for unattended
// terminal cleanup.
type TerminalRetentionPolicy struct {
	UnattendedTimeoutMs    int64
	ActivityPollIntervalMs int64
	CleanupRetryMs         int64
}

type idleState struct {
	since, observedAt time.Time
	revision          int
}

// TerminalRetention holds one terminal for windows and reclaims it when
// confirmed idle and unattended.
type TerminalRetention struct {
	policy    TerminalRetentionPolicy
	inspect   func() (TerminalActivity, error)
	terminate func() error
	failed    func(error)

	lifetime context.Context
	abort    context.CancelFunc

	mu          sync.Mutex
	holders     map[*struct{}]bool
	epoch       int
	timer       *time.Timer
	observing   chan struct{}
	idle        *idleState
	closing     bool
	disposed    bool
	cleanup     chan struct{}
	cleanupErr  error
	cleanupDone bool
}

func newTerminalRetention(policy TerminalRetentionPolicy, inspect func() (TerminalActivity, error), terminate func() error, failed func(error)) *TerminalRetention {
	lifetime, abort := context.WithCancel(context.Background())
	r := &TerminalRetention{policy: policy, inspect: inspect, terminate: terminate, failed: failed,
		lifetime: lifetime, abort: abort, holders: map[*struct{}]bool{}}
	r.mu.Lock()
	r.schedule(0)
	r.mu.Unlock()
	return r
}

// Retain holds the terminal for one physical Remote stream: an
// acknowledgement, then an open stream until cancellation or closure.
func (r *TerminalRetention) Retain(signal context.Context, yield func(TerminalRetentionFrame) error) error {
	if err := context.Cause(signal); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closing || r.disposed {
		r.mu.Unlock()
		return gateway.NewRemoteError(CodeUnavailable, "Terminal is closing or unavailable", map[string]any{})
	}
	holder := &struct{}{}
	r.holders[holder] = true
	r.invalidateLocked()
	r.cancelTimer()
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.holders[holder] {
			delete(r.holders, holder)
			r.invalidateLocked()
			r.schedule(0)
		}
		r.mu.Unlock()
	}()
	if err := yield(TerminalRetentionFrame{Type: "retained"}); err != nil {
		return err
	}
	select {
	case <-signal.Done():
	case <-r.lifetime.Done():
	}
	return nil
}

// Invalidate invalidates outstanding idle observations before accepting input.
func (r *TerminalRetention) Invalidate() {
	r.mu.Lock()
	r.invalidateLocked()
	r.mu.Unlock()
}

func (r *TerminalRetention) invalidateLocked() { r.epoch++; r.idle = nil }

// Close starts or joins cleanup; failure keeps the identity closed and
// schedules one retry.
func (r *TerminalRetention) Close() error {
	r.mu.Lock()
	if r.cleanup != nil {
		done := r.cleanup
		r.mu.Unlock()
		<-done
		r.mu.Lock()
		err := r.cleanupErr
		r.mu.Unlock()
		return err
	}
	if r.cleanupDone {
		r.mu.Unlock()
		return nil
	}
	r.closing = true
	r.invalidateLocked()
	r.abort()
	r.cancelTimer()
	done := make(chan struct{})
	r.cleanup = done
	r.mu.Unlock()
	err := r.terminate()
	r.mu.Lock()
	r.cleanupErr = err
	if err != nil {
		r.cleanup = nil
		r.schedule(r.policy.CleanupRetryMs)
	} else {
		r.cleanupDone = true
	}
	r.mu.Unlock()
	close(done)
	return err
}

// Dispose stops timers and streams and awaits observation and final cleanup.
func (r *TerminalRetention) Dispose() error {
	r.mu.Lock()
	r.disposed = true
	r.cancelTimer()
	observing := r.observing
	r.mu.Unlock()
	err := r.Close()
	if observing != nil {
		<-observing
	}
	return err
}

func (r *TerminalRetention) cancelTimer() {
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

// schedule must be called with r.mu held.
func (r *TerminalRetention) schedule(delayMs int64) {
	if r.disposed || r.timer != nil {
		return
	}
	if !r.closing && (len(r.holders) > 0 || r.policy.UnattendedTimeoutMs == 0) {
		return
	}
	r.timer = time.AfterFunc(time.Duration(delayMs)*time.Millisecond, func() {
		r.mu.Lock()
		r.timer = nil
		closing := r.closing
		r.mu.Unlock()
		if closing {
			if err := r.Close(); err != nil {
				r.failed(err)
			}
			return
		}
		r.observe()
	})
}

func (r *TerminalRetention) observe() {
	r.mu.Lock()
	if r.observing != nil {
		r.mu.Unlock()
		return
	}
	epoch := r.epoch
	done := make(chan struct{})
	r.observing = done
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.observing = nil
		if !r.closing {
			r.schedule(r.policy.ActivityPollIntervalMs)
		}
		r.mu.Unlock()
		close(done)
	}()
	activity, err := r.inspect()
	if err != nil {
		activity = TerminalActivity{State: "unknown"}
	}
	r.mu.Lock()
	if r.disposed || r.closing || len(r.holders) > 0 || epoch != r.epoch {
		r.mu.Unlock()
		return
	}
	now := time.Now()
	if activity.State != "idle" {
		r.idle = nil
		r.mu.Unlock()
		return
	}
	poll := time.Duration(r.policy.ActivityPollIntervalMs) * time.Millisecond
	if r.idle == nil || r.idle.revision != activity.Revision || now.Sub(r.idle.observedAt) > 2*poll {
		r.idle = &idleState{since: now, observedAt: now, revision: activity.Revision}
	} else {
		r.idle.observedAt = now
	}
	expired := now.Sub(r.idle.since) >= time.Duration(r.policy.UnattendedTimeoutMs)*time.Millisecond
	r.mu.Unlock()
	if expired {
		if err := r.Close(); err != nil {
			r.failed(err)
		}
	}
}

// TerminalActivity is a shell lifecycle observation (DSH
// SubprocessTerminalActivity).
type TerminalActivity = subprocess.TerminalActivity
