// Port of DSH packages/core/tool-registry-ptc/src/runtime-types.ts.
//
// Host PTC dispatch policy declarations with live Agent and tool execution
// types.

package toolregistryptc

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// EventPtcDispatchLog is the `tools/ptc-dispatch-log` waterfall: a listener
// may replace content in the DURABLE LOG COPY of one `run_code`
// sub-dispatch outcome before the bridge appends its `tool/ptc-dispatch`
// event. Only the logged copy is affected. A failing listener is contained:
// the bridge falls back to logging the original settled content.
// Scope-filtered: agent-scoped listeners receive only that agent's
// dispatches.
const EventPtcDispatchLog = "tools/ptc-dispatch-log"

// PtcDispatchLog is one settled `run_code` sub-dispatch about to be logged.
// Content is the RENDERED result projection (what a native `tool/result`
// would carry); the program itself received the structured value.
type PtcDispatchLog struct {
	// Exec is the outer `run_code` execution.
	Exec *tools.ToolExecution
	// Agent is the calling agent (the scope routing key and the spill owner).
	Agent agent.Agent
	// SubCallID is the opaque sub-call id; new calls use `<parent>:ptc:<n>`.
	SubCallID llm.ToolCallID
	// Name is the dispatched sub-tool name.
	Name string
	// IsError reports whether the sub-call settled as an error.
	IsError bool
	// Content is the sub-call's complete model-facing content.
	Content []llm.ContentBlock
}

// PtcDispatchLogListener is one `tools/ptc-dispatch-log` middleware: return
// next() to keep the content, or replacement blocks.
type PtcDispatchLogListener func(c context.Context, dispatch *PtcDispatchLog, next func() ([]llm.ContentBlock, error)) ([]llm.ContentBlock, error)

type dispatchLogResult struct {
	content []llm.ContentBlock
	err     error
}

// OnPtcDispatchLog registers a scope-filtered `tools/ptc-dispatch-log`
// listener owned by ctx.
func OnPtcDispatchLog(ctx cordis.Context, listener PtcDispatchLogListener) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsync(EventPtcDispatchLog, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		if len(args) > 0 {
			if carrier, ok := args[0].(*scope.Scoped); ok {
				if carrier != nil && !carrier.Filter(ctx) {
					return next.Next()
				}
				args = args[1:]
			}
		}
		if len(args) < 1 {
			return next.Next()
		}
		dispatch, _ := args[0].(*PtcDispatchLog)
		var out dispatchLogResult
		func() {
			defer func() {
				if r := recover(); r != nil {
					out = dispatchLogResult{err: fmt.Errorf("%v", r)}
				}
			}()
			out.content, out.err = listener(c, dispatch, func() ([]llm.ContentBlock, error) {
				result, _ := next.Next().(dispatchLogResult)
				return result.content, result.err
			})
		}()
		return out
	})
}
