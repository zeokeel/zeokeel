// Port of DSH packages/core/tools/src/events.ts.
//
// Tool contribution changes and shared execution policy events. Go has no
// dispatch receiver: the scope carrier travels as the first event argument,
// and the On* helpers filter on the listener side (agent-scoped listeners
// receive only that agent's calls; see packages/core/scope dispatch.go).

package tools

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
)

// Event names (verbatim DSH).
const (
	// EventPreExecute is the waterfall that allows, denies, cancels, or asks
	// before dispatch; next() delegates to allow.
	EventPreExecute = "tools/pre-execute"
	// EventExecute is the around-dispatch waterfall for timeout, retry, or
	// metrics; wrappers may change only exec.Signal.
	EventExecute = "tools/execute"
	// EventPostExecute accepts, replaces, enriches, or blocks a normalized
	// dispatch result; next() accepts it unchanged.
	EventPostExecute = "tools/post-execute"
	// EventResult observes the final outcome; listener failures are contained.
	EventResult = "tools/result"
	// EventChange reports a registration, inclusion, restriction, or root
	// selection change (unfiltered).
	EventChange = "tools/change"
)

type preResult struct {
	decision PreToolDecision
	err      error
}

type executeResult struct {
	result ToolExecutionResult
	err    error
}

type postResult struct {
	decision PostToolDecision
	err      error
}

// resultReport is the dispatcher-side containment of one `tools/result`.
type resultReport struct {
	warn func(err error)
}

// admitCarrier filters one dispatch for a listener owned by ctx and strips
// the carrier.
func admitCarrier(ctx cordis.Context, args []cordis.Value) ([]cordis.Value, bool) {
	if len(args) > 0 {
		if carrier, ok := args[0].(*scope.Scoped); ok {
			if carrier != nil && !carrier.Filter(ctx) {
				return nil, false
			}
			return args[1:], true
		}
	}
	return args, true
}

// contain runs fn, turning a panic into an error.
func contain(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicError(r)
		}
	}()
	return fn()
}

func panicError(r any) error {
	if err, ok := r.(error); ok {
		return err
	}
	return &thrownValue{value: r}
}

// thrownValue is a non-error value a callback panicked with (DSH: a
// non-Error throw).
type thrownValue struct{ value any }

func (t *thrownValue) Error() string { return fmt.Sprint(t.value) }

// PreExecuteListener is one `tools/pre-execute` middleware.
type PreExecuteListener func(c context.Context, exec *ToolExecution, next func() (PreToolDecision, error)) (PreToolDecision, error)

// OnPreExecute registers a scope-filtered `tools/pre-execute` listener.
func OnPreExecute(ctx cordis.Context, listener PreExecuteListener) (*cordis.Disposer, error) {
	return OnPreExecuteWithOptions(ctx, cordis.EventOptions{}, listener)
}

// OnPreExecuteWithOptions registers a scope-filtered `tools/pre-execute`
// listener with listener options (DSH `ctx.on(..., { prepend: true })`).
func OnPreExecuteWithOptions(ctx cordis.Context, options cordis.EventOptions, listener PreExecuteListener) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsyncWithOptions(EventPreExecute, scope.BridgeOptions(options), func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		rest, ok := admitCarrier(ctx, args)
		if !ok || len(rest) < 1 {
			return next.Next()
		}
		exec, _ := rest[0].(*ToolExecution)
		var out preResult
		out.err = contain(func() (err error) {
			out.decision, err = listener(c, exec, func() (PreToolDecision, error) {
				result, _ := next.Next().(preResult)
				return result.decision, result.err
			})
			return err
		})
		return out
	})
}

// ExecuteListener is one `tools/execute` around-dispatch middleware.
type ExecuteListener func(c context.Context, exec *ToolExecution, next func() (ToolExecutionResult, error)) (ToolExecutionResult, error)

// OnExecute registers a scope-filtered `tools/execute` wrapper.
func OnExecute(ctx cordis.Context, listener ExecuteListener) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsyncWithOptions(EventExecute, scope.BridgeOptions(cordis.EventOptions{}), func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		rest, ok := admitCarrier(ctx, args)
		if !ok || len(rest) < 1 {
			return next.Next()
		}
		exec, _ := rest[0].(*ToolExecution)
		var out executeResult
		out.err = contain(func() (err error) {
			out.result, err = listener(c, exec, func() (ToolExecutionResult, error) {
				result, _ := next.Next().(executeResult)
				return result.result, result.err
			})
			return err
		})
		return out
	})
}

// PostExecuteListener is one `tools/post-execute` middleware.
type PostExecuteListener func(c context.Context, exec *ToolExecution, result ToolExecutionResult, next func() (PostToolDecision, error)) (PostToolDecision, error)

// OnPostExecute registers a scope-filtered `tools/post-execute` listener.
func OnPostExecute(ctx cordis.Context, listener PostExecuteListener) (*cordis.Disposer, error) {
	return OnPostExecuteWithOptions(ctx, cordis.EventOptions{}, listener)
}

// OnPostExecuteWithOptions registers a scope-filtered `tools/post-execute`
// listener with listener options (DSH `ctx.on(..., { prepend: true })`).
func OnPostExecuteWithOptions(ctx cordis.Context, options cordis.EventOptions, listener PostExecuteListener) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsyncWithOptions(EventPostExecute, scope.BridgeOptions(options), func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		rest, ok := admitCarrier(ctx, args)
		if !ok || len(rest) < 2 {
			return next.Next()
		}
		exec, _ := rest[0].(*ToolExecution)
		result, _ := rest[1].(ToolExecutionResult)
		var out postResult
		out.err = contain(func() (err error) {
			out.decision, err = listener(c, exec, result, func() (PostToolDecision, error) {
				result, _ := next.Next().(postResult)
				return result.decision, result.err
			})
			return err
		})
		return out
	})
}

// ResultListener observes one final outcome; a returned error or panic is
// logged and contained.
type ResultListener func(exec *ToolExecution, result ToolExecutionResult) error

// OnResult registers a scope-filtered `tools/result` observer.
func OnResult(ctx cordis.Context, listener ResultListener) (*cordis.Disposer, error) {
	return OnResultWithOptions(ctx, cordis.EventOptions{}, listener)
}

// OnResultWithOptions registers a `tools/result` observer with listener
// options (DSH `ctx.on('tools/result', listener, { global: true })`). The
// carrier is unwrapped either way; options only decide scope admission.
func OnResultWithOptions(ctx cordis.Context, options cordis.EventOptions, listener ResultListener) (*cordis.Disposer, error) {
	return ctx.OnWithOptions(EventResult, scope.BridgeOptions(options), func(args []cordis.Value) cordis.EventResult {
		rest, ok := admitCarrier(ctx, args)
		if !ok || len(rest) < 2 {
			return cordis.Continue()
		}
		exec, _ := rest[0].(*ToolExecution)
		result, _ := rest[1].(ToolExecutionResult)
		var report *resultReport
		if len(rest) > 2 {
			report, _ = rest[2].(*resultReport)
		}
		if err := contain(func() error { return listener(exec, result) }); err != nil {
			if report != nil {
				report.warn(err)
			} else {
				ctx.Logger().Warn(fmt.Sprintf("tools/result observer failed: %s", ToolErrorMessage(err)), nil)
			}
		}
		return cordis.Continue()
	})
}

// OnChange registers a `tools/change` observer (unfiltered).
func OnChange(ctx cordis.Context, listener func()) (*cordis.Disposer, error) {
	return ctx.OnWithOptions(EventChange, scope.BridgeOptions(cordis.EventOptions{}), func([]cordis.Value) cordis.EventResult {
		listener()
		return cordis.Continue()
	})
}
