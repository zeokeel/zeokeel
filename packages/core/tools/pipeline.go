// Port of DSH packages/core/tools/src/pipeline.ts.
//
// Shared tool invocation policy, cancellation, and result settlement. DSH's
// WeakMaps keyed by the execution object are the execution's unexported
// state; DSH AbortSignal is context.Context, and abort reasons are
// context.Cause.

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ToolExecutionSource is the registry-owned lookup and refusals for the calls
// one pipeline runs.
type ToolExecutionSource struct {
	// Get resolves the definition one call may execute (nil fails the call as
	// UNKNOWN_TOOL). An error fails only that call; a ToolCompositionError is
	// logged with its message and the call fails with a message that tells
	// the model the tool is misconfigured.
	Get func(name string, viewing scope.ScopeKey, step *ToolStep) (*ToolDefinition, error)
	// Reject refuses one call before extensible policy runs (nil = continue).
	// Optional.
	Reject func(input ToolExecutionInput) error
}

// Scheduled stage kinds.
const (
	// StageDispatch is a prepared call that still dispatches.
	StageDispatch = "dispatch"
	// StagePostResult is an outcome that receives `tools/post-execute`.
	StagePostResult = "post-result"
	// StageFinalResult is an outcome that bypasses `tools/post-execute`.
	StageFinalResult = "final-result"
	// AbortErrorName is the error name DSH treats as the opaque cancellation
	// (`error.name === 'AbortError'`).
	AbortErrorName = "AbortError"
)

// ScheduledToolPreparation is a prepared invocation; immediate results carry
// their post-execute requirement.
type ScheduledToolPreparation struct {
	Kind   string
	Exec   *ToolExecution
	Result ToolExecutionResult
}

// ScheduledToolDispatch is a dispatch outcome: a post-result receives
// post-execute; a final-result bypasses it.
type ScheduledToolDispatch struct {
	Kind   string
	Result ToolExecutionResult
}

// askResolution is an approval decision plus whether the approval channel
// reported cancellation.
type askResolution struct {
	decision          PreToolDecision
	approvalCancelled bool
}

// ToolExecutionPipeline is the shared invocation stages for batch and
// program schedulers. Schedulers order prepare and complete calls while
// dispatch may overlap. Use ExecuteToolBatch for complete calls.
type ToolExecutionPipeline struct {
	ctx    cordis.Context
	tools  *ToolsService
	source ToolExecutionSource
	// spec optionally replaces this pipeline's stages (DSH's `pipelineStages`
	// spies). Nil = production behavior.
	spec *ExecutionSpec
}

// stageExecutionMode is ExecutionMode, or the spec double that replaces it
// (DSH `vi.spyOn(pipelineStages, 'executionMode')`).
func (p *ToolExecutionPipeline) stageExecutionMode(input ToolExecutionInput) (ToolExecutionMode, error) {
	if p.spec != nil && p.spec.ExecutionMode != nil {
		return p.spec.ExecutionMode(p, input)
	}
	return p.ExecutionMode(input), nil
}

// stagePrepare is Prepare, or its spec double.
func (p *ToolExecutionPipeline) stagePrepare(input ToolExecutionInput) (ScheduledToolPreparation, error) {
	if p.spec != nil && p.spec.Prepare != nil {
		return p.spec.Prepare(p, input)
	}
	return p.Prepare(input), nil
}

// stageDispatch is Dispatch, or its spec double.
func (p *ToolExecutionPipeline) stageDispatch(exec *ToolExecution) (ScheduledToolDispatch, error) {
	if p.spec != nil && p.spec.Dispatch != nil {
		return p.spec.Dispatch(p, exec)
	}
	return p.Dispatch(exec), nil
}

// stageComplete is Complete, or its spec double.
func (p *ToolExecutionPipeline) stageComplete(exec *ToolExecution, outcome ScheduledToolDispatch) (ToolExecutionResult, error) {
	if p.spec != nil && p.spec.Complete != nil {
		return p.spec.Complete(p, exec, outcome)
	}
	return p.Complete(exec, outcome), nil
}

// NewToolExecutionPipeline creates a pipeline on ctx, which owns policy
// events and approval lookup and must see the `tools` service.
func NewToolExecutionPipeline(ctx cordis.Context, source ToolExecutionSource) (*ToolExecutionPipeline, error) {
	service, ok := cordis.Get(ctx, Key)
	if !ok || service == nil {
		return nil, errors.New("tool execution pipeline requires the tools service")
	}
	return newPipeline(ctx, service, source), nil
}

func newPipeline(ctx cordis.Context, service *ToolsService, source ToolExecutionSource) *ToolExecutionPipeline {
	return &ToolExecutionPipeline{ctx: ctx, tools: service, source: source}
}

func (p *ToolExecutionPipeline) resolveExecution(name string, a scope.ScopeKey, step *ToolStep) (*ToolDefinition, error) {
	var definition *ToolDefinition
	err := contain(func() (err error) {
		definition, err = p.source.Get(name, a, step)
		return err
	})
	return definition, err
}

// lookup runs one source lookup or refusal for a call being prepared or
// dispatched, replacing a composition failure with the model-facing message.
func (p *ToolExecutionPipeline) lookup(name string, callID llm.ToolCallID, a scope.ScopeKey, err error) error {
	var composition *ToolCompositionError
	if err == nil || !errors.As(err, &composition) || composition == nil {
		return err
	}
	caller := ""
	if identified, ok := a.(agent.Agent); ok && identified != nil {
		caller = " from Agent " + string(identified.ID())
	}
	p.ctx.Logger().Warn(fmt.Sprintf("tool %q (call %s%s) cannot run: %s", name, callID, caller, composition.Error()), nil)
	return NewToolCompositionError(fmt.Sprintf("tool %q cannot run because it is misconfigured in this environment; do not retry it; use another tool or tell the user", name))
}

// capturedDefinition is the definition prepare captured for one call, while
// the source still offers exactly it; checked as dispatch starts.
func (p *ToolExecutionPipeline) capturedDefinition(exec *ToolExecution) (*ToolDefinition, error) {
	definition, err := p.dispatchedDefinition(exec)
	if err != nil {
		return nil, err
	}
	current, err := p.resolveExecution(exec.Name, agentKey(exec), exec.ToolStep)
	if err := p.lookup(exec.Name, exec.CallID, agentKey(exec), err); err != nil {
		return nil, err
	}
	if current != definition {
		return nil, NewToolNotFoundError(exec.Name, nil)
	}
	return definition, nil
}

// dispatchedDefinition is the definition whose output contract a dispatched
// call's result follows.
func (p *ToolExecutionPipeline) dispatchedDefinition(exec *ToolExecution) (*ToolDefinition, error) {
	if exec.Definition == nil {
		return nil, NewToolNotFoundError(exec.Name, nil)
	}
	return exec.Definition, nil
}

// ExecutionMode classifies a pending call through the caller's visible tool
// definition. Only an exact true is parallel; unknown, hidden, undeclared,
// invalid, or panicking classifiers are exclusive, and so is a call whose
// lookup fails.
func (p *ToolExecutionPipeline) ExecutionMode(input ToolExecutionInput) ToolExecutionMode {
	tool, err := p.resolveExecution(input.Name, inputAgentKey(input), input.ToolStep)
	if err != nil || tool == nil || tool.IsConcurrencySafe == nil {
		return ToolExecutionMode{Kind: ModeExclusive}
	}
	safe := false
	if contain(func() error { safe = tool.IsConcurrencySafe(input.Arguments); return nil }) != nil {
		return ToolExecutionMode{Kind: ModeExclusive}
	}
	if safe {
		return ToolExecutionMode{Kind: ModeParallel}
	}
	return ToolExecutionMode{Kind: ModeExclusive}
}

// agentKey is the scope key of an execution's Agent (nil for none).
func agentKey(exec *ToolExecution) scope.ScopeKey {
	if exec.Agent == nil {
		return nil
	}
	return exec.Agent
}

func inputAgentKey(input ToolExecutionInput) scope.ScopeKey {
	if input.Agent == nil {
		return nil
	}
	return input.Agent
}

func (p *ToolExecutionPipeline) createExecution(input ToolExecutionInput) (ScheduledToolPreparation, bool) {
	signal := input.Signal
	if signal == nil {
		signal = context.Background()
	}
	rootCallID := input.RootCallID
	if rootCallID == "" {
		rootCallID = input.CallID
	}
	viewing := inputAgentKey(input)
	// Refused calls settle before policy; other unknown tools run policy and
	// fail at dispatch. A lookup failure fails only this call, before policy.
	var visible *ToolDefinition
	var refusal error
	found, err := p.resolveExecution(input.Name, viewing, input.ToolStep)
	if err = p.lookup(input.Name, input.CallID, viewing, err); err != nil {
		refusal = err
	} else {
		visible = found
		if p.source.Reject != nil {
			var rejection error
			if err := contain(func() error { rejection = p.source.Reject(input); return nil }); err != nil {
				rejection = err
			}
			if rejection = p.lookup(input.Name, input.CallID, viewing, rejection); rejection != nil {
				refusal = rejection
			}
		}
	}
	// A refused call carries no definition, so none of its callbacks run.
	if refusal != nil {
		visible = nil
	}
	exec := &ToolExecution{
		CallID:     input.CallID,
		RootCallID: rootCallID,
		Name:       input.Name,
		Schema:     input.Schema,
		Agent:      input.Agent,
		ToolStep:   input.ToolStep,
		Parent:     input.Parent,
		Token:      &executionToken{},
		Definition: visible,
		Signal:     signal,
		state:      &executionState{callerSignal: signal},
	}
	if visible != nil {
		exec.state.finalizer = visible.FinalizeContent
	}
	detached, err := snapshotJSON(input.Arguments)
	if err != nil {
		return ScheduledToolPreparation{Kind: StageFinalResult, Exec: exec, Result: toolErrorResult(errors.New("tool execution arguments must be losslessly JSON-serializable"), nil)}, false
	}
	exec.Arguments = detached
	if refusal != nil {
		result := toolErrorResult(refusal, nil)
		if signal.Err() != nil {
			result = toolAbortedBeforeDispatchResult(nil)
		}
		return ScheduledToolPreparation{Kind: StageFinalResult, Exec: exec, Result: result}, false
	}
	if visible != nil {
		exec.state.projector = visible.ProjectContent
		exec.state.hasProjector = true
	}
	return ScheduledToolPreparation{Exec: exec}, true
}

// waterfall dispatches one policy waterfall with the execution's scope
// carrier as receiver.
func (p *ToolExecutionPipeline) waterfall(exec *ToolExecution, name string, args []cordis.Value, terminal cordis.AsyncWaterfallTerminal) cordis.Value {
	carrier := scope.ScopeTarget(p.tools, agentKey(exec))
	signal := exec.Signal
	if signal == nil {
		signal = context.Background()
	}
	return p.ctx.WaterfallAsync(signal, name, append([]cordis.Value{carrier}, args...), terminal)
}

// Prepare snapshots input, assigns its correlation token, settles a call the
// source refuses, and runs ordered pre-execute policy and guards for the
// others. Cancellation skips a body that has not started and takes
// precedence over a refusal.
func (p *ToolExecutionPipeline) Prepare(input ToolExecutionInput) ScheduledToolPreparation {
	created, ready := p.createExecution(input)
	if !ready {
		return created
	}
	exec := created.Exec
	if p.callerCancelled(exec) {
		return ScheduledToolPreparation{Kind: StageFinalResult, Exec: exec, Result: toolAbortedBeforeDispatchResult(nil)}
	}
	var prepared ScheduledToolPreparation
	err := contain(func() error {
		raw := p.waterfall(exec, EventPreExecute, []cordis.Value{exec}, func(context.Context, []cordis.Value) cordis.Value {
			return preResult{decision: AllowDecision()}
		})
		gate, _ := raw.(preResult)
		if gate.err != nil {
			return gate.err
		}
		resolution := askResolution{decision: gate.decision}
		if gate.decision.Kind == DecisionAsk {
			var err error
			resolution, err = p.serviceAsk(exec, gate.decision)
			if err != nil {
				return err
			}
		}
		decision := resolution.decision
		if p.callerCancelled(exec) && resolution.approvalCancelled {
			prepared = ScheduledToolPreparation{Kind: StagePostResult, Exec: exec, Result: toolAbortedBeforeDispatchResult(nil)}
			return nil
		}
		if decision.Kind == DecisionCancel {
			prepared = ScheduledToolPreparation{Kind: StagePostResult, Exec: exec, Result: toolAbortedBeforeDispatchResult(nil)}
			return nil
		}
		var denial *ToolGuardDenial
		if decision.Kind == DecisionAllow {
			denial = p.tools.CheckGuards(exec)
		} else {
			denial = &ToolGuardDenial{Reason: decision.Reason, Info: decision.Info}
		}
		if denial != nil {
			result, err := p.materializeFinalResult(ToolExecutionResult{
				Content: []llm.ContentBlock{llm.TextBlock("Error: " + denial.Reason)},
				IsError: true,
				Error:   &ToolFailure{Message: denial.Reason, Info: cloneInfo(denial.Info)},
			})
			if err != nil {
				return err
			}
			prepared = ScheduledToolPreparation{Kind: StagePostResult, Exec: exec, Result: result}
			return nil
		}
		if p.callerCancelled(exec) {
			prepared = ScheduledToolPreparation{Kind: StagePostResult, Exec: exec, Result: toolAbortedBeforeDispatchResult(nil)}
			return nil
		}
		prepared = ScheduledToolPreparation{Kind: StageDispatch, Exec: exec}
		return nil
	})
	if err != nil {
		return ScheduledToolPreparation{Kind: StageFinalResult, Exec: exec, Result: toolErrorResult(err, nil)}
	}
	return prepared
}

func cloneInfo(info *ToolErrorInfo) *ToolErrorInfo {
	if info == nil {
		return nil
	}
	copied := *info
	return &copied
}

// callerCancelled is whether the original caller signal is aborted.
func (p *ToolExecutionPipeline) callerCancelled(exec *ToolExecution) bool {
	return exec.state.callerSignal.Err() != nil
}

// cancellationResult is the canonical cancellation outcome selected by
// whether the tool body started.
func (p *ToolExecutionPipeline) cancellationResult(exec *ToolExecution, prior *ToolExecutionResult) ToolExecutionResult {
	exec.state.mu.Lock()
	invoked := exec.state.bodyInvoked
	exec.state.mu.Unlock()
	if invoked {
		return toolAbortedResult(prior)
	}
	return toolAbortedBeforeDispatchResult(prior)
}

// dispatchToolBody dispatches the registered body with the original caller
// signal fused back into any around-wrapper replacement. Cancellation never
// abandons the body: a started body returns before its outcome becomes
// ABORTED.
func (p *ToolExecutionPipeline) dispatchToolBody(exec *ToolExecution) ToolExecutionResult {
	wrapperSignal := exec.Signal
	if wrapperSignal == nil {
		wrapperSignal = exec.state.callerSignal
	}
	fused := fuseToolSignals(exec.state.callerSignal, wrapperSignal)
	signal := fused.signal
	if signal.Err() != nil {
		fused.dispose()
		return toolAbortedBeforeDispatchResult(nil)
	}
	exec.Signal = signal
	defer func() {
		fused.dispose()
		exec.Signal = wrapperSignal
	}()
	fail := func(err error) ToolExecutionResult {
		if signal.Err() != nil && isUnclassifiedCancellation(err, signal) {
			return toolErrorResult(err, &ToolErrorInfo{Name: "AbortError", Code: ToolAborted})
		}
		return toolErrorResult(err, nil)
	}
	tool, err := p.capturedDefinition(exec)
	if err != nil {
		return fail(err)
	}
	exec.state.mu.Lock()
	exec.state.bodyInvoked = true
	exec.state.mu.Unlock()
	var returned any
	err = contain(func() (err error) {
		if tool.Execute == nil {
			return fmt.Errorf("tool %q has no execute function", tool.Name)
		}
		returned, err = tool.Execute(exec.Arguments, exec)
		return err
	})
	if err != nil {
		return fail(err)
	}
	result, err := p.createSuccessResult(exec, tool, returned)
	if err != nil {
		return fail(err)
	}
	if signal.Err() != nil {
		return toolAbortedResult(&result)
	}
	return result
}

// Dispatch runs around-dispatch and the tool body. Tool and unknown-tool
// failures still receive post-execute; pipeline failures are already final.
func (p *ToolExecutionPipeline) Dispatch(exec *ToolExecution) ScheduledToolDispatch {
	var outcome ScheduledToolDispatch
	err := contain(func() error {
		raw := p.waterfall(exec, EventExecute, []cordis.Value{exec}, func(context.Context, []cordis.Value) cordis.Value {
			var result ToolExecutionResult
			err := contain(func() error { result = p.dispatchToolBody(exec); return nil })
			return executeResult{result: result, err: err}
		})
		wrapped, _ := raw.(executeResult)
		if wrapped.err != nil {
			return wrapped.err
		}
		normalized, err := p.normalizeDispatchResult(exec, wrapped.result)
		if err != nil {
			return err
		}
		exec.state.mu.Lock()
		deferred := slices.Clone(exec.state.deferredContexts)
		exec.state.mu.Unlock()
		withDeferred := normalized
		if len(deferred) > 0 {
			withDeferred.AdditionalContexts = append(deferred, normalized.AdditionalContexts...)
			withDeferred = p.markCanonical(exec, withDeferred)
		}
		if p.callerCancelled(exec) && !withDeferred.IsError {
			withDeferred = p.cancellationResult(exec, &withDeferred)
		}
		outcome = ScheduledToolDispatch{Kind: StagePostResult, Result: withDeferred}
		return nil
	})
	if err != nil {
		return ScheduledToolDispatch{Kind: StageFinalResult, Result: p.wrapperFailureResult(exec, err)}
	}
	return outcome
}

// wrapperFailureResult classifies a failure thrown around dispatch.
func (p *ToolExecutionPipeline) wrapperFailureResult(exec *ToolExecution, err error) ToolExecutionResult {
	caller := exec.state.callerSignal
	if caller.Err() == nil || !isUnclassifiedCancellation(err, caller) {
		return toolErrorResult(err, nil)
	}
	exec.state.mu.Lock()
	invoked := exec.state.bodyInvoked
	exec.state.mu.Unlock()
	code := ToolAbortedBeforeDispatch
	if invoked {
		code = ToolAborted
	}
	return toolErrorResult(err, &ToolErrorInfo{Name: "AbortError", Code: code})
}

// Complete runs post-execute when required, applies definition-owned content
// finalization, and publishes the final result to `tools/result` observers.
func (p *ToolExecutionPipeline) Complete(exec *ToolExecution, outcome ScheduledToolDispatch) ToolExecutionResult {
	switch outcome.Kind {
	case StageFinalResult:
		return p.finish(exec, outcome.Result)
	case StagePostResult:
	default:
		return p.finish(exec, toolErrorResult(fmt.Errorf("unreachable variant in scheduled tool outcome: %q", outcome.Kind), nil))
	}
	result := outcome.Result
	var completed ToolExecutionResult
	err := contain(func() error {
		exec.state.mu.Lock()
		project := exec.state.projector
		exec.state.projector = nil
		exec.state.hasProjector = false
		exec.state.mu.Unlock()
		projected := result
		if project != nil {
			content := project(exec, &result)
			if content != nil {
				replaced := result
				replaced.Content = content
				materialized, err := p.materializeFinalResult(replaced)
				if err != nil {
					return err
				}
				projected = p.markCanonical(exec, materialized)
			}
		}
		post, err := p.postExecute(exec, projected)
		if err != nil {
			return err
		}
		if p.callerCancelled(exec) && !post.IsError {
			post = p.cancellationResult(exec, &post)
		}
		completed = post
		return nil
	})
	if err != nil {
		return p.finish(exec, toolErrorResult(err, nil))
	}
	return p.finish(exec, completed)
}

// finish materializes the candidate, applies definition-owned content
// finalization, then materializes and notifies the authoritative result.
func (p *ToolExecutionPipeline) finish(exec *ToolExecution, result ToolExecutionResult) ToolExecutionResult {
	materialized, err := p.materializeFinalResult(result)
	if err != nil {
		materialized, _ = p.materializeFinalResult(toolErrorResult(err, nil))
	}
	var final ToolExecutionResult
	err = contain(func() (err error) {
		final, err = p.materializeFinalResult(p.applyFinalContent(exec, materialized))
		return err
	})
	if err != nil {
		final, _ = p.materializeFinalResult(toolErrorResult(err, nil))
	}
	p.notifyResult(exec, final)
	return final
}

// applyFinalContent applies the snapshotted tool-owned content transform.
func (p *ToolExecutionPipeline) applyFinalContent(exec *ToolExecution, result ToolExecutionResult) ToolExecutionResult {
	finalize := exec.state.finalizer
	if finalize == nil {
		return result
	}
	input := result
	content := finalize(exec, &input)
	if content == nil {
		return result
	}
	result.Content = content
	return result
}

// notifyResult notifies observers without exposing a mutation or error
// channel into the outcome.
func (p *ToolExecutionPipeline) notifyResult(exec *ToolExecution, result ToolExecutionResult) {
	toolName, callID := exec.Name, exec.CallID
	report := &resultReport{warn: func(err error) {
		p.ctx.Logger().Warn(fmt.Sprintf("tool %q (%s): tools/result observer failed: %s", toolName, callID, ToolErrorMessage(err)), nil)
	}}
	p.ctx.Emit(EventResult, scope.ScopeTarget(p.tools, agentKey(exec)), exec, result, report)
}

// serviceAsk resolves an `ask` decision to allow/deny through the approval
// seam. Every denial carries ApprovalError with APPROVAL_REJECTED,
// APPROVAL_CANCELLED, or APPROVAL_UNAVAILABLE.
func (p *ToolExecutionPipeline) serviceAsk(exec *ToolExecution, ask PreToolDecision) (askResolution, error) {
	approval, ok := cordis.Get(p.ctx, userapproval.Key)
	if !ok || approval == nil {
		reason := ask.Reason
		if reason == "" {
			reason = fmt.Sprintf("tool %q requires approval (not yet supported)", exec.Name)
		}
		return askResolution{decision: approvalDenial(reason, ApprovalUnavailable)}, nil
	}
	if exec.Agent == nil {
		return askResolution{decision: approvalDenial(fmt.Sprintf("tool %q requires approval, but the call has no agent to route it through", exec.Name), ApprovalUnavailable)}, nil
	}
	request := userapproval.ApprovalRequest{
		Agent:         exec.Agent,
		ToolName:      exec.Name,
		CallID:        exec.CallID,
		DisplayReason: ask.DisplayReason,
		Signal:        exec.Signal,
	}
	if ask.Reason != "" {
		reason := ask.Reason
		request.Reason = &reason
	}
	outcome, err := approval.Request(request)
	if err != nil {
		return askResolution{}, err
	}
	switch outcome {
	case userapproval.OutcomeAllowedOnce:
		return askResolution{decision: AllowDecision()}, nil
	case userapproval.OutcomeRejected:
		return askResolution{decision: approvalDenial(fmt.Sprintf("the user rejected tool %q", exec.Name), ApprovalRejected)}, nil
	case userapproval.OutcomeCancelled:
		return askResolution{decision: approvalDenial(fmt.Sprintf("approval for tool %q was cancelled", exec.Name), ApprovalCancelled), approvalCancelled: true}, nil
	case userapproval.OutcomeUnavailable:
		return askResolution{decision: approvalDenial(fmt.Sprintf("tool %q requires approval, but no approval channel is available", exec.Name), ApprovalUnavailable)}, nil
	}
	encoded, _ := json.Marshal(string(outcome))
	return askResolution{}, fmt.Errorf("unreachable variant in ApprovalOutcome: %s", encoded)
}

// postExecute runs the `tools/post-execute` waterfall over a dispatched
// result and applies its decision.
func (p *ToolExecutionPipeline) postExecute(exec *ToolExecution, result ToolExecutionResult) (ToolExecutionResult, error) {
	raw := p.waterfall(exec, EventPostExecute, []cordis.Value{exec, result}, func(context.Context, []cordis.Value) cordis.Value {
		return postResult{decision: AcceptDecision()}
	})
	gate, _ := raw.(postResult)
	if gate.err != nil {
		return ToolExecutionResult{}, gate.err
	}
	decision := gate.decision
	decisionContexts := decision.AdditionalContexts
	if decision.Kind == DecisionBlock {
		blocked := ToolExecutionResult{
			Content: decision.Feedback,
			IsError: true,
			Error:   &ToolFailure{Message: failureMessageFromContent(decision.Feedback), Info: cloneInfo(decision.Info)},
		}
		if len(decisionContexts) > 0 {
			blocked.AdditionalContexts = decisionContexts
		}
		return p.markCanonical(exec, blocked), nil
	}
	if decision.Content != nil && decision.HasValue {
		return ToolExecutionResult{}, errors.New("tools/post-execute accept decision cannot replace both value and content")
	}
	additional := append(slices.Clone(result.AdditionalContexts), decisionContexts...)
	if decision.HasValue {
		if result.IsError {
			return ToolExecutionResult{}, errors.New("tools/post-execute cannot replace the value of a failed result")
		}
		definition, err := p.dispatchedDefinition(exec)
		if err != nil {
			return ToolExecutionResult{}, err
		}
		replaced, err := p.createSuccessResult(exec, definition, decision.Value)
		if err != nil {
			return ToolExecutionResult{}, err
		}
		if len(additional) > 0 {
			replaced.AdditionalContexts = additional
		}
		return p.markCanonical(exec, replaced), nil
	}
	accepted := result
	if decision.Content != nil {
		accepted.Content = decision.Content
	}
	if len(additional) > 0 {
		accepted.AdditionalContexts = additional
	}
	return p.markCanonical(exec, accepted), nil
}

// markCanonical marks one registry-normalized result as canonical only for
// its owning dispatch.
func (p *ToolExecutionPipeline) markCanonical(exec *ToolExecution, result ToolExecutionResult) ToolExecutionResult {
	result.canonical = exec.Token
	return result
}

// createSuccessResult snapshots, validates, renders, and optionally projects
// one successful body value.
func (p *ToolExecutionPipeline) createSuccessResult(exec *ToolExecution, tool *ToolDefinition, candidate any) (ToolExecutionResult, error) {
	value, err := snapshotToolValue(tool.Name, candidate)
	if err != nil {
		return ToolExecutionResult{}, err
	}
	if violations := ValidateJsonSchemaValue(tool.Output.Schema, value, "value"); len(violations) > 0 {
		return ToolExecutionResult{}, NewToolOutputError(tool.Name, violations)
	}
	var rendered []llm.ContentBlock
	if err := contain(func() (err error) {
		rendered, err = tool.Output.Render(exec.Arguments, value)
		return err
	}); err != nil {
		return ToolExecutionResult{}, projectionError(tool.Name, "render", err)
	}
	if rendered == nil {
		rendered = []llm.ContentBlock{}
	}
	var meta json.RawMessage
	if tool.Output.PresentationMeta != nil {
		var projected any
		if err := contain(func() (err error) {
			projected, err = tool.Output.PresentationMeta(exec.Arguments, value)
			return err
		}); err != nil {
			return ToolExecutionResult{}, projectionError(tool.Name, "presentationMeta", err)
		}
		meta, err = snapshotJSON(projected)
		if err != nil {
			if errors.Is(err, errNotLossless) {
				return ToolExecutionResult{}, NewToolOutputError(tool.Name, []string{"output.presentationMeta returned non-lossless JSON"})
			}
			return ToolExecutionResult{}, projectionError(tool.Name, "presentationMeta", err)
		}
	}
	exec.state.mu.Lock()
	concludes := exec.state.concludes
	exec.state.mu.Unlock()
	materialized, err := p.materializeFinalResult(ToolExecutionResult{
		IsError:       false,
		Value:         value,
		Content:       slices.Clone(rendered),
		Meta:          meta,
		ConcludesTurn: concludes,
	})
	if err != nil {
		return ToolExecutionResult{}, err
	}
	return p.markCanonical(exec, materialized), nil
}

// normalizeDispatchResult normalizes an around-dispatch wrapper's authored
// result through the owning output contract.
func (p *ToolExecutionPipeline) normalizeDispatchResult(exec *ToolExecution, result ToolExecutionResult) (ToolExecutionResult, error) {
	if result.canonical != nil && result.canonical == exec.Token {
		return result, nil
	}
	if result.IsError {
		failure := result.Error
		if failure == nil {
			failure = &ToolFailure{Message: failureMessageFromContent(result.Content)}
		}
		return p.markCanonical(exec, ToolExecutionResult{
			IsError:            true,
			Error:              failure,
			Content:            result.Content,
			Meta:               result.Meta,
			AdditionalContexts: result.AdditionalContexts,
		}), nil
	}
	definition, err := p.dispatchedDefinition(exec)
	if err != nil {
		return ToolExecutionResult{}, err
	}
	normalized, err := p.createSuccessResult(exec, definition, result.Value)
	if err != nil {
		return ToolExecutionResult{}, err
	}
	if result.AdditionalContexts != nil {
		normalized.AdditionalContexts = result.AdditionalContexts
	}
	return p.markCanonical(exec, normalized), nil
}

// materializeFinalResult detaches the presentation of one result: content,
// meta, and contexts are copied; meta must be lossless JSON. A failure drops
// value and conclusion; a success drops the failure.
func (p *ToolExecutionPipeline) materializeFinalResult(result ToolExecutionResult) (ToolExecutionResult, error) {
	out := ToolExecutionResult{IsError: result.IsError}
	if result.Content != nil {
		out.Content = slices.Clone(result.Content)
	} else {
		out.Content = []llm.ContentBlock{}
	}
	if result.Meta != nil {
		meta, err := snapshotJSON(result.Meta)
		if err != nil {
			return ToolExecutionResult{}, errors.New("tool result must be losslessly JSON-serializable")
		}
		out.Meta = meta
	}
	if result.AdditionalContexts != nil {
		out.AdditionalContexts = slices.Clone(result.AdditionalContexts)
	}
	if result.IsError {
		if result.Error != nil {
			failure := *result.Error
			failure.Info = cloneInfo(result.Error.Info)
			out.Error = &failure
		} else {
			out.Error = &ToolFailure{}
		}
		return out, nil
	}
	out.Value = result.Value
	out.ConcludesTurn = result.ConcludesTurn
	return out, nil
}

// projectionError converts one projector failure into the canonical
// invalid-output failure.
func projectionError(toolName, projector string, err error) *ToolOutputError {
	return NewToolOutputError(toolName, []string{fmt.Sprintf("output.%s failed: %s", projector, ToolErrorMessage(err))})
}

// snapshotToolValue snapshots one body or policy value into the canonical
// invalid-output failure class.
func snapshotToolValue(toolName string, candidate any) (json.RawMessage, error) {
	value, err := snapshotJSON(candidate)
	if err == nil {
		return value, nil
	}
	if errors.Is(err, errNotLossless) {
		return nil, NewToolOutputError(toolName, []string{"value is not lossless JSON"})
	}
	return nil, NewToolOutputError(toolName, []string{"value snapshot failed: " + ToolErrorMessage(err)})
}

// ToolErrorMessage is the best-effort human-readable message of a failure:
// an error's message, a panic value's text.
func ToolErrorMessage(err any) string {
	defer func() { _ = recover() }()
	switch typed := err.(type) {
	case nil:
		return "undefined"
	case error:
		return typed.Error()
	case string:
		return typed
	case interface{ Message() string }:
		return typed.Message()
	}
	return fmt.Sprint(err)
}

// failureMessageFromContent derives one failure message from policy feedback.
func failureMessageFromContent(content []llm.ContentBlock) string {
	parts := make([]string, len(content))
	for index, block := range content {
		if block.Type == llm.BlockText {
			parts[index] = block.Text
		} else {
			parts[index] = "[" + block.Type + " content]"
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" {
		return "tool result blocked by post-execute policy"
	}
	return text
}

// errorInfo is the structured {name, code} of a thrown HarnessError.
func errorInfo(err error) *ToolErrorInfo {
	identified, ok := err.(interface {
		ErrorName() string
		ErrorCode() string
	})
	if !ok {
		return nil
	}
	return &ToolErrorInfo{Name: identified.ErrorName(), Code: identified.ErrorCode()}
}

// approvalDenial materializes a non-granting approval outcome as a denial
// with routable ApprovalError identity.
func approvalDenial(reason, code string) PreToolDecision {
	return DenyDecision(reason, &ToolErrorInfo{Name: ApprovalErrorName, Code: code})
}

// isUnclassifiedCancellation is whether a failure returned after
// cancellation is that cancellation and carries no identity of its own: the
// signal's cause, a context cancellation error, or an `AbortError`.
//
// DSH decides this from the error's identity — `errorInfo(error) !== undefined`
// refuses a routed failure — and then from `error === signal.reason` or
// `error.name === 'AbortError'`. Go errors carry no `name`, so an error that
// names itself AbortError and has no routable code is the same shape, and a
// subprocess abort that is neither the cause nor a bare context error must be
// classified here rather than recorded as a tool failure.
func isUnclassifiedCancellation(err error, signal context.Context) bool {
	if err == nil {
		return false
	}
	if errorInfo(err) != nil {
		return false
	}
	if cause := context.Cause(signal); cause != nil && errors.Is(err, cause) {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() == AbortErrorName {
		return true
	}
	return false
}

// toolErrorResult is the error result of one failure; info nil uses the
// failure's HarnessError identity.
func toolErrorResult(err error, info *ToolErrorInfo) ToolExecutionResult {
	if info == nil {
		info = errorInfo(err)
	}
	message := ToolErrorMessage(err)
	return ToolExecutionResult{
		Content: []llm.ContentBlock{llm.TextBlock("Error: " + message)},
		IsError: true,
		Error:   &ToolFailure{Message: message, Info: info},
	}
}

// fusedSignal is one dispatch-scoped fused signal plus its release.
type fusedSignal struct {
	signal  context.Context
	dispose func()
}

// errFusedReleased is the cause of a fused signal released after its body
// settled (Go-only: releases the derived context).
var errFusedReleased = errors.New("tool dispatch settled")

// fuseToolSignals fuses caller and wrapper cancellation. The fused signal
// derives from the wrapper (keeping its values) and follows the caller.
func fuseToolSignals(caller, wrapper context.Context) fusedSignal {
	if caller == wrapper {
		return fusedSignal{signal: caller, dispose: func() {}}
	}
	fused, cancel := context.WithCancelCause(wrapper)
	if wrapper.Err() == nil && caller.Err() != nil {
		cancel(context.Cause(caller))
	}
	stop := context.AfterFunc(caller, func() { cancel(context.Cause(caller)) })
	return fusedSignal{signal: fused, dispose: func() {
		stop()
		cancel(errFusedReleased)
	}}
}

func abortedContexts(prior *ToolExecutionResult) []llm.Message {
	if prior == nil || len(prior.AdditionalContexts) == 0 {
		return nil
	}
	return prior.AdditionalContexts
}

// toolAbortedResult is the canonical result when cancellation supersedes
// success after body invocation.
func toolAbortedResult(prior *ToolExecutionResult) ToolExecutionResult {
	return ToolExecutionResult{
		Content:            []llm.ContentBlock{llm.TextBlock("Error: tool call aborted")},
		IsError:            true,
		Error:              &ToolFailure{Message: "tool call aborted", Info: &ToolErrorInfo{Name: "AbortError", Code: ToolAborted}},
		AdditionalContexts: abortedContexts(prior),
	}
}

// toolAbortedBeforeDispatchResult is the canonical result when cancellation
// prevents tool body invocation.
func toolAbortedBeforeDispatchResult(prior *ToolExecutionResult) ToolExecutionResult {
	return ToolExecutionResult{
		Content:            []llm.ContentBlock{llm.TextBlock("Error: tool call aborted before dispatch")},
		IsError:            true,
		Error:              &ToolFailure{Message: "tool call aborted before dispatch", Info: &ToolErrorInfo{Name: "AbortError", Code: ToolAbortedBeforeDispatch}},
		AdditionalContexts: abortedContexts(prior),
	}
}
