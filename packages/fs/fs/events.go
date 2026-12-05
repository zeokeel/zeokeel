// Go-only (no DSH file): typed registration and dispatch for the `fs/*`
// policy events DSH declares on `Events` in src/index.ts. A waterfall chain
// carries a result struct so a listener's rejection (DSH: a rejected
// promise) travels as an error; `actor` is the opaque tool-execution context.

package fs

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// WriteIntentResult is the value an `fs/write-intent` chain carries: the
// decided intent (nil = unconditional) or the rejection.
type WriteIntentResult struct {
	Intent *FsWriteIntent
	Err    error
}

// VersionIntentResult is the value an `fs/edit-intent` or `fs/delete-intent`
// chain carries: the version guard (nil = unconditional) or the rejection.
type VersionIntentResult struct {
	Version *FsVersion
	Err     error
}

func contained(run func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if failure, ok := recovered.(error); ok {
				err = failure
				return
			}
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return run()
}

func targetArg(args []cordis.Value) (FsTarget, any) {
	var target FsTarget
	var actor any
	if len(args) > 0 {
		target, _ = args[0].(FsTarget)
	}
	if len(args) > 1 {
		actor = args[1]
	}
	return target, actor
}

// OnWriteIntent registers an `fs/write-intent` decider. Calling next yields
// the bare provider's unconditional write; returning without calling next
// occupies the single decision slot.
func OnWriteIntent(ctx cordis.Context, listener func(c context.Context, target FsTarget, actor any, next func() (*FsWriteIntent, error)) (*FsWriteIntent, error)) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsync(EventWriteIntent, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		target, actor := targetArg(args)
		var out WriteIntentResult
		out.Err = contained(func() (err error) {
			out.Intent, err = listener(c, target, actor, func() (*FsWriteIntent, error) {
				result, _ := next.Next().(WriteIntentResult)
				return result.Intent, result.Err
			})
			return err
		})
		return out
	})
}

func onVersionIntent(ctx cordis.Context, event string, listener func(c context.Context, target FsTarget, actor any, next func() (*FsVersion, error)) (*FsVersion, error)) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsync(event, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		target, actor := targetArg(args)
		var out VersionIntentResult
		out.Err = contained(func() (err error) {
			out.Version, err = listener(c, target, actor, func() (*FsVersion, error) {
				result, _ := next.Next().(VersionIntentResult)
				return result.Version, result.Err
			})
			return err
		})
		return out
	})
}

// OnEditIntent registers an `fs/edit-intent` decider (next = unconditional edit).
func OnEditIntent(ctx cordis.Context, listener func(c context.Context, target FsTarget, actor any, next func() (*FsVersion, error)) (*FsVersion, error)) (*cordis.Disposer, error) {
	return onVersionIntent(ctx, EventEditIntent, listener)
}

// OnDeleteIntent registers an `fs/delete-intent` decider (next = unconditional deletion).
func OnDeleteIntent(ctx cordis.Context, listener func(c context.Context, target FsTarget, actor any, next func() (*FsVersion, error)) (*FsVersion, error)) (*cordis.Disposer, error) {
	return onVersionIntent(ctx, EventDeleteIntent, listener)
}

// WriteIntent dispatches `fs/write-intent` with the bare default (nil).
func WriteIntent(c context.Context, ctx cordis.Context, target FsTarget, actor any) (*FsWriteIntent, error) {
	value := ctx.WaterfallAsync(c, EventWriteIntent, []cordis.Value{target, actor}, func(context.Context, []cordis.Value) cordis.Value {
		return WriteIntentResult{}
	})
	result, _ := value.(WriteIntentResult)
	return result.Intent, result.Err
}

func versionIntent(c context.Context, ctx cordis.Context, event string, target FsTarget, actor any) (*FsVersion, error) {
	value := ctx.WaterfallAsync(c, event, []cordis.Value{target, actor}, func(context.Context, []cordis.Value) cordis.Value {
		return VersionIntentResult{}
	})
	result, _ := value.(VersionIntentResult)
	return result.Version, result.Err
}

// EditIntent dispatches `fs/edit-intent` with the bare default (nil).
func EditIntent(c context.Context, ctx cordis.Context, target FsTarget, actor any) (*FsVersion, error) {
	return versionIntent(c, ctx, EventEditIntent, target, actor)
}

// DeleteIntent dispatches `fs/delete-intent` with the bare default (nil).
func DeleteIntent(c context.Context, ctx cordis.Context, target FsTarget, actor any) (*FsVersion, error) {
	return versionIntent(c, ctx, EventDeleteIntent, target, actor)
}

// OnObserved registers a synchronous `fs/observed` recorder; args are
// (FsTarget, FsObservation, actor).
func OnObserved(ctx cordis.Context, listener func(target FsTarget, observation FsObservation, actor any)) (*cordis.Disposer, error) {
	return ctx.On(EventObserved, func(args []cordis.Value) cordis.EventResult {
		target, actor := targetArg(args)
		if len(args) > 2 {
			actor = args[2]
		} else {
			actor = nil
		}
		var observation FsObservation
		if len(args) > 1 {
			observation, _ = args[1].(FsObservation)
		}
		listener(target, observation, actor)
		return cordis.Continue()
	})
}

// EmitObserved emits `fs/observed`.
func EmitObserved(ctx cordis.Context, target FsTarget, observation FsObservation, actor any) {
	ctx.Emit(EventObserved, target, observation, actor)
}
