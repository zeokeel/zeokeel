// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/policy-processes.ts.
//
// Node PTC process invalidation after a committed Session file-policy change.

package ptcruntimenode

import (
	"context"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

type policyProcess struct {
	sessionID   string
	mode        sandbox.SandboxMode
	release     func(context.Context) error
	invalidated bool
	cleanup     *cleanupFuture
}

type cleanupFuture struct {
	done chan struct{}
	err  error
}

// PolicyProcesses owns asynchronous process cleanup without delaying
// permission setters.
type PolicyProcesses struct {
	ctx       cordis.Context
	mu        sync.Mutex
	processes map[*policyProcess]bool
}

// NewPolicyProcesses begins cleanup on policy changes, even when no
// subsequent program runs.
func NewPolicyProcesses(ctx cordis.Context) (*PolicyProcesses, error) {
	p := &PolicyProcesses{ctx: ctx, processes: map[*policyProcess]bool{}}
	if _, err := scope.OnWithOptions(ctx, session.EventSessionEvent, cordis.EventOptions{Global: true}, func(args []cordis.Value) cordis.EventResult {
		if len(args) < 2 {
			return cordis.Continue()
		}
		sess, ok := args[0].(*session.Session)
		event, isEvent := args[1].(session.SessionEvent)
		if !ok || sess == nil || !isEvent || event.Type != "sandbox/mode" {
			return cordis.Continue()
		}
		var data struct {
			Mode sandbox.SandboxMode `json:"mode"`
		}
		_ = event.DecodeData(&data)
		p.mu.Lock()
		var invalidated []*policyProcess
		for process := range p.processes {
			if process.sessionID != string(sess.ID()) || process.mode == data.Mode {
				continue
			}
			process.invalidated = true
			invalidated = append(invalidated, process)
		}
		p.mu.Unlock()
		for _, process := range invalidated {
			future := p.release(process)
			go func() {
				<-future.done
				if future.err != nil {
					ctx.Logger().Warn(future.err.Error(), nil)
				}
			}()
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectAsyncLabeled("Node PTC policy cleanup", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(c context.Context) error {
			return p.settle(p.snapshot(nil))
		}}
	}); err != nil {
		return nil, err
	}
	return p, nil
}

// Register tracks an admitted call or retained process until its owner
// confirms cleanup. release is the idempotent cancellation and awaited
// cleanup; the returned remover runs after successful process cleanup.
func (p *PolicyProcesses) Register(policy sandbox.SandboxExecutionPolicy, release func(context.Context) error) func() {
	remove, _ := p.RegisterAdmitted(policy, release)
	return remove
}

// RegisterAdmitted is Register plus the tracked entry. A call that is
// admitting itself must exclude that entry from Wait: its release callback
// awaits the very admission that is waiting, which would deadlock (DSH cannot
// reach this interleaving because its `register` and `wait` run in the same
// event-loop turn, before any policy event can invalidate the new entry).
func (p *PolicyProcesses) RegisterAdmitted(policy sandbox.SandboxExecutionPolicy, release func(context.Context) error) (func(), *policyProcess) {
	if policy.SessionID == "" {
		return func() {}, nil
	}
	mode := policy.Mode
	if store, ok := cordis.Get(p.ctx, session.Key); ok && store != nil {
		if sess, found := store.Get(session.SessionID(policy.SessionID)); found {
			if service, ok := cordis.Get(p.ctx, sandboxpolicy.Key); ok && service != nil {
				if resolved, err := service.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess}); err == nil {
					mode = resolved.Mode
				}
			}
		}
	}
	process := &policyProcess{sessionID: policy.SessionID, mode: mode, release: release}
	p.mu.Lock()
	p.processes[process] = true
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.processes, process)
		p.mu.Unlock()
	}, process
}

// Wait waits for invalidated processes before admitting another program; a
// failure is returned and remains retryable. exclude names the caller's own
// admitted entry, which must never be waited on (see RegisterAdmitted).
func (p *PolicyProcesses) Wait(sessionID string, exclude ...*policyProcess) error {
	var own *policyProcess
	if len(exclude) > 0 {
		own = exclude[0]
	}
	return p.settle(p.snapshot(func(process *policyProcess) bool {
		return process != own && process.sessionID == sessionID && process.invalidated
	}))
}

func (p *PolicyProcesses) snapshot(filter func(*policyProcess) bool) []*policyProcess {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []*policyProcess
	for process := range p.processes {
		if filter == nil || filter(process) {
			out = append(out, process)
		}
	}
	return out
}

func (p *PolicyProcesses) release(process *policyProcess) *cleanupFuture {
	p.mu.Lock()
	if process.cleanup != nil {
		future := process.cleanup
		p.mu.Unlock()
		return future
	}
	future := &cleanupFuture{done: make(chan struct{})}
	process.cleanup = future
	p.mu.Unlock()
	go func() {
		err := process.release(context.Background())
		p.mu.Lock()
		if err == nil {
			delete(p.processes, process)
		} else {
			process.cleanup = nil
		}
		p.mu.Unlock()
		future.err = err
		close(future.done)
	}()
	return future
}

func (p *PolicyProcesses) settle(processes []*policyProcess) error {
	futures := make([]*cleanupFuture, len(processes))
	for index, process := range processes {
		futures[index] = p.release(process)
	}
	var first error
	for _, future := range futures {
		<-future.done
		if future.err != nil && first == nil {
			first = future.err
		}
	}
	return first
}
