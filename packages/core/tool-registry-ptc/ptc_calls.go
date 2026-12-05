// Port of DSH packages/core/tool-registry-ptc/src/ptc-calls.ts.
//
// Cancellation and settlement of complete PTC calls, including nested tools.

package toolregistryptc

import (
	"context"
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

type ptcCall struct {
	mode   sandbox.SandboxMode
	cancel context.CancelCauseFunc
	signal context.Context
	done   chan struct{}
}

// PtcReset is one host reset shared by concurrent reset requests.
type PtcReset struct {
	done    chan struct{}
	err     error
	settled bool
}

// Wait returns after release and all canceled calls settle; the error is
// the release or notice failure.
func (r *PtcReset) Wait() error {
	<-r.done
	return r.err
}

// Done is closed when the reset settles.
func (r *PtcReset) Done() <-chan struct{} { return r.done }

// PtcCalls serializes recovery with complete calls, including their
// nested-tool cleanup.
type PtcCalls struct {
	mu       sync.Mutex
	calls    map[session.SessionID]map[*ptcCall]struct{}
	resets   map[session.SessionID]*PtcReset
	disposed bool
}

// NewPtcCalls observes policy changes and disposal for the owning registry
// context ctx.
func NewPtcCalls(ctx cordis.Context) (*PtcCalls, error) {
	c := &PtcCalls{calls: map[session.SessionID]map[*ptcCall]struct{}{}, resets: map[session.SessionID]*PtcReset{}}
	_, err := scope.OnWithOptions(ctx, session.EventSessionEvent, cordis.EventOptions{Global: true}, func(args []cordis.Value) cordis.EventResult {
		if len(args) < 2 {
			return cordis.Continue()
		}
		target, ok := args[0].(*session.Session)
		event, ok2 := args[1].(session.SessionEvent)
		if !ok || !ok2 || target == nil || event.Type != sandboxpolicy.EventMode {
			return cordis.Continue()
		}
		data, _ := sf.AsObject(event.Data)
		mode := ""
		if data != nil {
			mode, _ = sf.AsString(data.At("mode"))
		}
		c.mu.Lock()
		for call := range c.calls[target.ID()] {
			if call.mode != "" && call.mode != mode {
				call.cancel(errors.New("sandbox mode changed"))
			}
		}
		c.mu.Unlock()
		return cordis.Continue()
	})
	if err != nil {
		return nil, err
	}
	// A synchronous cleanup that blocks: fiber disposal (sync or async)
	// waits for every call and reset to settle, as DSH's async effect does.
	_, err = ctx.EffectLabeled("PTC calls", func() cordis.Effect {
		return cordis.Effect{func() {
			c.mu.Lock()
			c.disposed = true
			var waits []<-chan struct{}
			for _, calls := range c.calls {
				for call := range calls {
					call.cancel(errors.New("PTC tool registry disposed"))
					waits = append(waits, call.done)
				}
			}
			for _, reset := range c.resets {
				waits = append(waits, reset.done)
			}
			c.mu.Unlock()
			// Reset callers report release failures; disposal still waits for
			// every call.
			for _, wait := range waits {
				<-wait
			}
		}}
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Run awaits canceled predecessors before resolving authority and admitting
// a call. sessionID is the calling Session, signal the caller cancellation,
// mode the current standing mode ("" when unsupported) read after preceding
// cleanup, and run the complete call, including nested-tool cleanup.
func (c *PtcCalls) Run(sessionID session.SessionID, signal context.Context, mode func() sandbox.SandboxMode, run func(signal context.Context) error) error {
	if signal == nil {
		signal = context.Background()
	}
	for {
		c.mu.Lock()
		if reset := c.resets[sessionID]; reset != nil {
			c.mu.Unlock()
			if err := reset.Wait(); err != nil {
				return NewCodeRunFailedError("Program environment unavailable: "+tools.ToolErrorMessage(err)+". Ask the host to reset it before running more code.", "", nil)
			}
			continue
		}
		var pending []*ptcCall
		for call := range c.calls[sessionID] {
			if call.signal.Err() != nil {
				pending = append(pending, call)
			}
		}
		c.mu.Unlock()
		if len(pending) == 0 {
			break
		}
		for _, call := range pending {
			<-call.done
		}
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	standing := mode()
	current, cancel := context.WithCancelCause(signal)
	call := &ptcCall{mode: standing, cancel: cancel, signal: current, done: make(chan struct{})}
	c.mu.Lock()
	if c.disposed {
		c.mu.Unlock()
		cancel(nil)
		return NewCodeRunFailedError("PTC tool registry disposed", CODE_RUN_UNAVAILABLE, nil)
	}
	calls := c.calls[sessionID]
	if calls == nil {
		calls = map[*ptcCall]struct{}{}
		c.calls[sessionID] = calls
	}
	calls[call] = struct{}{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(calls, call)
		if len(calls) == 0 {
			delete(c.calls, sessionID)
		}
		c.mu.Unlock()
		cancel(nil)
		close(call.done)
	}()
	return run(current)
}

// Reset cancels calls and releases their environment independently of
// program cooperation. A failed release blocks new calls until a later reset
// succeeds. notify (optional) queues the state-loss notice after cleanup and
// before admitting new calls. Concurrent resets share one PtcReset.
func (c *PtcCalls) Reset(sessionID session.SessionID, release func() error, notify func() error) *PtcReset {
	c.mu.Lock()
	if c.disposed {
		c.mu.Unlock()
		reset := &PtcReset{done: make(chan struct{}), err: errors.New("PTC tool registry disposed"), settled: true}
		close(reset.done)
		return reset
	}
	if previous := c.resets[sessionID]; previous != nil && !previous.settled {
		c.mu.Unlock()
		return previous
	}
	reset := &PtcReset{done: make(chan struct{})}
	c.resets[sessionID] = reset
	var calls []*ptcCall
	for call := range c.calls[sessionID] {
		call.cancel(errors.New("PTC environment reset"))
		calls = append(calls, call)
	}
	c.mu.Unlock()
	go func() {
		released := make(chan error, 1)
		go func() {
			var err error
			func() {
				defer func() {
					if r := recover(); r != nil {
						err = errors.New(tools.ToolErrorMessage(r))
					}
				}()
				err = release()
			}()
			released <- err
		}()
		for _, call := range calls {
			<-call.done
		}
		err := <-released
		if err == nil && notify != nil {
			func() {
				defer func() {
					if r := recover(); r != nil {
						err = errors.New(tools.ToolErrorMessage(r))
					}
				}()
				err = notify()
			}()
		}
		c.mu.Lock()
		reset.settled = true
		reset.err = err
		if err == nil && c.resets[sessionID] == reset {
			delete(c.resets, sessionID)
		}
		c.mu.Unlock()
		close(reset.done)
	}()
	return reset
}
