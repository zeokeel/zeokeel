// Port of DSH packages/session/session-checkpoint-policy/src/index.ts.
//
// Semantic durability checkpoints for model requests, top-level tool
// dispatch, and completed agent steps.

package sessioncheckpointpolicy

import (
	"context"
	"errors"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// Name is the Cordis plugin name used by Loader diagnostics.
const Name = "session-checkpoint-policy"

// errNoSessions is returned when the injected `sessions` service vanished.
var errNoSessions = errors.New("session-checkpoint-policy: sessions service is unavailable")

// flush runs one `sessions.flush(session)` checkpoint. DSH passes no signal,
// so the checkpoint itself is not cancellable.
func flush(ctx cordis.Context, s *session.Session) error {
	sessions, ok := cordis.Get(ctx, session.Key)
	if !ok || sessions == nil {
		return errNoSessions
	}
	_, err := sessions.Flush(context.Background(), s)
	return err
}

// asStream reads one `llm/stream` chain value as a ChunkStream.
func asStream(value cordis.Value) llm.ChunkStream {
	switch stream := value.(type) {
	case llm.ChunkStream:
		return stream
	case func(func(llm.StreamChunk, error) bool):
		return stream
	case nil:
		return llm.FailedStream(errors.New("llm/stream listener returned no stream"))
	}
	return llm.FailedStream(fmt.Errorf("llm/stream listener returned %T, not a ChunkStream", value))
}

// afterCheckpoint delays construction of the downstream model stream until
// the complete logged request prefix is durable. A checkpoint failure
// prevents adapter dispatch and surfaces as the stream's error.
func afterCheckpoint(ctx cordis.Context, s *session.Session, next func() cordis.Value) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		if err := flush(ctx, s); err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		for chunk, err := range asStream(next()) {
			if !yield(chunk, err) {
				return
			}
		}
	}
}

// abortedBeforeDispatchResult materializes the canonical result for a call
// cancelled before tool dispatch.
func abortedBeforeDispatchResult() tools.ToolExecutionResult {
	return tools.ToolExecutionResult{
		Content: []llm.ContentBlock{llm.TextBlock("Error: tool call aborted before dispatch")},
		IsError: true,
		Error: &tools.ToolFailure{
			Message: "tool call aborted before dispatch",
			Info:    &tools.ToolErrorInfo{Name: "AbortError", Code: tools.ToolAbortedBeforeDispatch},
		},
	}
}

// Apply installs the semantic checkpoint listeners. Loop-built model calls
// checkpoint the logged request before adapter dispatch; top-level tool
// calls checkpoint their recorded call before the tool body; the next
// request boundary checkpoints the preceding response/result batch. Nested
// tool dispatches reuse the durable outer call. Checkpoint failures are
// fail-closed at the model and tool side-effect boundaries.
func Apply(ctx cordis.Context) error {
	if _, err := ctx.OnWaterfall(llm.EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		var options *llm.GenerateOptions
		if len(args) > 0 {
			options, _ = args[0].(*llm.GenerateOptions)
		}
		if options == nil || options.SessionID == "" {
			return next.Next()
		}
		sessions, ok := cordis.Get(ctx, session.Key)
		if !ok || sessions == nil {
			return next.Next()
		}
		live, ok := sessions.Get(session.SessionID(options.SessionID))
		if !ok || live == nil {
			return next.Next()
		}
		return afterCheckpoint(ctx, live, next.Next)
	}); err != nil {
		return err
	}

	if _, err := tools.OnExecute(ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec.Agent == nil || exec.Parent != nil {
			return next()
		}
		if err := flush(ctx, exec.Agent.Session()); err != nil {
			return tools.ToolExecutionResult{}, err
		}
		if exec.Signal != nil && exec.Signal.Err() != nil {
			return abortedBeforeDispatchResult(), nil
		}
		return next()
	}); err != nil {
		return err
	}

	// Before each request, persist everything committed by the preceding
	// step; the first step's call is an intentional no-op beyond any prompt
	// intake.
	_, err := coreagent.OnPreStep(ctx, func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if err := flush(ctx, payload.Agent.Session()); err != nil {
			return coreagent.PreStepDecision{}, err
		}
		return next()
	})
	return err
}

// Plugin is the `session-checkpoint-policy` Cordis plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `export const inject = ['llm', 'sessionPersistence',
// 'sessions', 'tools']`.
func (*Plugin) Inject() []string {
	return []string{llm.ServiceName, sessionpersistence.ServiceName, session.ServiceName, tools.ServiceName}
}

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error { return Apply(ctx) }
