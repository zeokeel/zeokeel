// Go-only glue for the SDK server: the lifetime signal composition, the
// optional goal-service unload hook, and the subagent end listener. DSH obtains
// these from AbortSignal.any, ctx.inject(['goals'], …) and its scoped event
// dispatch; the Go equivalents live here so server.go stays a one-to-one port.

package sdkserver

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	goal "github.com/zeokeel/zeokeel/packages/goal/goal"
	subagent "github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// combinedSignal composes the server lifetime with an asker-supplied signal.
// The returned stop function detaches the composition; callers defer it.
func (s *Server) combinedSignal(asker context.Context) (context.Context, func()) {
	s.mu.Lock()
	lifetime := s.lifetime
	s.mu.Unlock()
	if asker == nil {
		signal, cancel := context.WithCancelCause(lifetime)
		return signal, func() { cancel(nil) }
	}
	signal, cancel := context.WithCancelCause(asker)
	stop := context.AfterFunc(lifetime, func() { cancel(context.Cause(lifetime)) })
	return signal, func() {
		stop()
		cancel(nil)
	}
}

// lifetimeErr reports the lifetime's cancellation cause, or nil while the server
// still runs.
func (s *Server) lifetimeErr() error {
	s.mu.Lock()
	lifetime := s.lifetime
	s.mu.Unlock()
	if lifetime == nil {
		return nil
	}
	return context.Cause(lifetime)
}

// initializationDone releases callers waiting for the SDK handshake.
func (s *Server) initializationDone() {
	s.initOnce.Do(func() {
		s.mu.Lock()
		done := s.initDone
		s.mu.Unlock()
		if done != nil {
			close(done)
		}
	})
}

// subscribeOptionalGoalUnload runs onGoalGone when the optional goal service is
// unloaded while this server runs (DSH `ctx.inject(['goals'], …)` effect
// disposal).
func subscribeOptionalGoalUnload(ctx cordis.Context, onGoalGone func()) *cordis.Fiber {
	// `ctx.inject(['goals'], …)` in DSH: the injected fiber unloads with the
	// goals service and runs this cleanup then, so a query whose optional
	// provider went away ends visibly instead of waiting forever. Watching the
	// server's own context instead would only ever fire at server teardown.
	fiber, err := ctx.Inject([]string{goal.ServiceName}, func(goalCtx cordis.Context) error {
		_, err := goalCtx.EffectLabeled("sdk-jsonrpc-server: goal service unload", func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() { onGoalGone() })}
		})
		return err
	})
	if err != nil {
		return nil
	}
	return fiber
}

// subscribeSubagentEnd observes in-process subagent run ends.
func subscribeSubagentEnd(ctx cordis.Context, listener func(info subagent.RunEndInfo)) (*cordis.Disposer, error) {
	return scope.OnWithOptions(ctx, subagent.EventEnd, cordis.EventOptions{Global: true},
		func(args []cordis.Value) cordis.EventResult {
			for _, arg := range args {
				if info, ok := arg.(subagent.RunEndInfo); ok {
					listener(info)
					break
				}
				if info, ok := arg.(*subagent.RunEndInfo); ok && info != nil {
					listener(*info)
					break
				}
			}
			return cordis.Continue()
		})
}

// cordisDisposer adapts the kernel's raw disposer to the package's disposer
// slice.
func cordisDisposer(disposer *cordis.Disposer) *cordis.Disposer { return disposer }
