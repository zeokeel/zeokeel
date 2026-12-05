// Port of DSH packages/core/agent-loop/src/agent.ts.
//
// Default Agent driver over queued turns and step-boundary input. Every
// request is derived from the session log.
//
// Go concurrency: the driver runs on its own goroutine (DSH: one async
// chain); Send/Cancel/RunMaintenance may be called from any goroutine. The
// phase is guarded by a mutex that is never held across an event dispatch or
// a Session append, so listeners may re-enter the Agent as in DSH.

package agentloop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// LoopProjections are the projected facts consumed by the driver;
// registration stays with the factory.
type LoopProjections struct {
	// ModelSelection reads the current model selection, including pending
	// changes.
	ModelSelection func() *coreagent.ModelSelectionProjectionState
	// Inbox reads the current queued and claimed input.
	Inbox func() *InboxProjectionState
}

// loopServices are the services the driver reaches through the loop context
// (DSH `this.loopCtx.<service>`).
type loopServices struct {
	agents   *coreagent.AgentRegistry
	tools    *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
	llm      *llm.LlmRuntime
	sessions *session.SessionStore
	// maxParallelToolCalls reads the volatile `maxParallelToolCalls` config.
	maxParallelToolCalls func() int
}

// CancelError is the abort reason of a loop-owned signal: the cause Cancel
// passed (DSH aborts with the AgentCancelCause object itself).
type CancelError struct {
	Cause session.AgentCancelCause
}

func (e *CancelError) Error() string { return fmt.Sprintf("agent cancelled (%s)", e.Cause.Kind) }

// AggregateError is DSH `AggregateError`: several failures under one message.
type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string { return e.Message }

// Unwrap returns the member failures.
func (e *AggregateError) Unwrap() []error { return e.Errors }

// turnAbort is one loop-owned AbortController whose reason is always an
// AgentCancelCause.
type turnAbort struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
}

func newTurnAbort() *turnAbort {
	ctx, cancel := context.WithCancelCause(context.Background())
	return &turnAbort{ctx: ctx, cancel: cancel}
}

// abort aborts with cause; the first cause wins. The cause and the cancellation
// commit together (`context.CancelCauseFunc` records Err and Cause atomically),
// so no observer can see a recorded cause while the signal still reads live —
// exactly DSH, where `AbortController.abort(reason)` sets both at once.
func (t *turnAbort) abort(cause session.AgentCancelCause) {
	t.cancel(&CancelError{Cause: cause})
}

// cancelCause copies the fields `turn/end` records from the cause Cancel
// passed; nil while the signal is still live (DSH abortedCancelCause).
func (t *turnAbort) cancelCause() *session.AgentCancelCause {
	if t.ctx.Err() == nil {
		return nil
	}
	var cancelled *CancelError
	if !errors.As(context.Cause(t.ctx), &cancelled) || cancelled == nil {
		return nil
	}
	copied := session.AgentCancelCause{Kind: cancelled.Cause.Kind}
	if cancelled.Cause.Kind == "hook" {
		copied.Reason = cancelled.Cause.Reason
	}
	return &copied
}

// err is DSH `signal.throwIfAborted()`.
func (t *turnAbort) err() error {
	if t.ctx.Err() != nil {
		return context.Cause(t.ctx)
	}
	return nil
}

// signalContext is a loop signal that also carries the driver chain's
// context values (the initiator boundary; DSH AsyncLocalStorage).
type signalContext struct {
	context.Context
	values context.Context
}

func (s signalContext) Value(key any) any {
	if s.values != nil {
		if value := s.values.Value(key); value != nil {
			return value
		}
	}
	return s.Context.Value(key)
}

type phaseKind int

const (
	phaseIdle phaseKind = iota
	phaseMaintenance
	phaseRunning
)

// phase is the driver state: idle (lastTurn), maintenance (abort, lastTurn,
// wakeRequested) or running (abort, turn, step, wakeRequested).
type phase struct {
	kind          phaseKind
	abort         *turnAbort
	lastTurn      int
	turn          int
	step          int
	wakeRequested bool
}

func (p *phase) status() coreagent.AgentStatus {
	if p.kind == phaseRunning {
		return coreagent.StatusRunning
	}
	return coreagent.StatusIdle
}

// preparedStep is a pre-step decision with its captured inputs.
type preparedStep struct {
	reject              bool
	messages            []llm.Message
	startsRequestSeries bool
	assembly            *systemprompt.PromptAssembly
	selection           coreagent.ModelSelection
	// toolStep is the entries the step declared; its tool batch and program
	// calls execute only these.
	toolStep *tools.ToolStep
}

// requestProposal removes adapter-derived values before plugins propose the
// next request config.
func requestProposal(header session.EpochHeader) llm.LlmCallConfig {
	proposal := header.Config.Clone()
	if header.AdapterDefaults == nil {
		return proposal
	}
	if header.AdapterDefaults.ReasoningEffort {
		proposal.ReasoningEffort = ""
	}
	if header.AdapterDefaults.MaxTokens {
		proposal.MaxTokens = nil
	}
	return proposal
}

// ReactLoopAgent drives one session through turn and step boundaries.
type ReactLoopAgent struct {
	services loopServices
	loopCtx  cordis.Context
	id       session.SessionID
	options  *coreagent.AgentOptions
	session  *session.Session
	model    *coreagent.AgentModel
	inbox    *ReactLoopInbox
	// scope is the agent-scoped registration boundary; the lifecycle owner
	// unwinds it after the driver exits.
	scope *scope.Scope
	ctx   cordis.Context
	// dispatch is the fused dispatcher, built once.
	dispatch *coreagent.AgentEventDispatch
	lifetime context.Context

	mu           sync.Mutex
	phase        *phase
	activityDone chan struct{}
	// driverValues is the context of the current driver chain (initiator).
	driverValues context.Context

	// requestHeaderLogged is whether this loop instance has appended its
	// initial/resume request anchor (driver goroutine only).
	requestHeaderLogged bool
	// requestSurfaceGeneration is the surface generation at attachment or
	// the preceding built request.
	requestSurfaceGeneration int
	runtimeContext           *RuntimeContextProjection
	assistantStreamRevision  atomic.Int64
	assistantAttemptCounter  int
}

var _ coreagent.Agent = (*ReactLoopAgent)(nil)

func newReactLoopAgent(services loopServices, loopCtx cordis.Context, id session.SessionID, options *coreagent.AgentOptions, s *session.Session, projections LoopProjections, lastTurn int, lifetime context.Context) (*ReactLoopAgent, error) {
	if options == nil {
		options = &coreagent.AgentOptions{}
	}
	done := make(chan struct{})
	close(done)
	a := &ReactLoopAgent{
		services: services, loopCtx: loopCtx, id: id, options: options, session: s, lifetime: lifetime,
		activityDone: done, requestSurfaceGeneration: s.Surface().ContentGeneration(),
	}
	a.dispatch = coreagent.AgentEvents(loopCtx, a, nil)
	sc, err := scope.CreateScope(loopCtx, a, nil)
	if err != nil {
		return nil, err
	}
	a.scope = sc
	a.ctx = sc.Ctx
	a.model = coreagent.NewAgentModel(projections.ModelSelection, s, options)
	a.inbox = NewReactLoopInbox(projections.Inbox, s, a.dispatch)
	// The Session refuses an inbox splice its own log could not fold before the
	// candidate is committed, so a stale or malformed splice can never become a
	// permanently panicking replay.
	if _, err := a.ctx.Effect(func() cordis.Effect {
		return cordis.Effect{a.inbox.GuardInboxSplices()}
	}); err != nil {
		_ = sc.Dispose()
		return nil, err
	}
	a.phase = &phase{kind: phaseIdle, lastTurn: lastTurn}
	runtimeContext, err := NewRuntimeContextProjection(a.ctx, s)
	if err != nil {
		_ = sc.Dispose()
		return nil, err
	}
	a.runtimeContext = runtimeContext
	return a, nil
}

// ID implements coreagent.Agent.
func (a *ReactLoopAgent) ID() session.SessionID { return a.id }

// Options implements coreagent.Agent.
func (a *ReactLoopAgent) Options() *coreagent.AgentOptions { return a.options }

// Session implements coreagent.Agent.
func (a *ReactLoopAgent) Session() *session.Session { return a.session }

// Model implements coreagent.Agent.
func (a *ReactLoopAgent) Model() coreagent.Model { return a.model }

// Inbox implements coreagent.Agent.
func (a *ReactLoopAgent) Inbox() coreagent.Inbox { return a.inbox }

// LoopInbox is the concrete driver-owned inbox.
func (a *ReactLoopAgent) LoopInbox() *ReactLoopInbox { return a.inbox }

// Ctx implements coreagent.Agent.
func (a *ReactLoopAgent) Ctx() cordis.Context { return a.ctx }

// Scope is the agent-scoped registration boundary.
func (a *ReactLoopAgent) Scope() *scope.Scope { return a.scope }

// Status implements coreagent.Agent.
func (a *ReactLoopAgent) Status() coreagent.AgentStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.phase.status()
}

// setPhaseLocked commits a phase under a.mu and returns the status to
// publish (empty when unchanged); call emitStatus after unlocking.
func (a *ReactLoopAgent) setPhaseLocked(next *phase) coreagent.AgentStatus {
	previous := a.phase.status()
	a.phase = next
	if status := next.status(); status != previous {
		return status
	}
	return ""
}

func (a *ReactLoopAgent) emitStatus(status coreagent.AgentStatus) {
	if status != "" {
		a.dispatch.Emit(coreagent.EventStatus, coreagent.StatusPayload{Status: status})
	}
}

// Send implements coreagent.Agent.
func (a *ReactLoopAgent) Send(message llm.Message, target coreagent.InboxTarget, wakeup bool) error {
	// Waking input cannot join an aborted activity, so it starts the next turn.
	// Captured before the insertion so a reentrant cancel from a splice
	// observer cannot reclassify it.
	a.mu.Lock()
	wakingAfterAbort := wakeup && a.phase.kind != phaseIdle && a.phase.abort.ctx.Err() != nil
	a.mu.Unlock()
	resolved := target
	if wakingAfterAbort {
		resolved = coreagent.NextTurn
	}
	if _, err := a.inbox.Splice(resolved, infinity, 0, []llm.Message{message}); err != nil {
		return err
	}
	if wakeup {
		a.wakeDriver()
	}
	return nil
}

// Followup implements coreagent.Agent.
func (a *ReactLoopAgent) Followup(message llm.Message) error {
	return a.Send(message, coreagent.NextTurn, true)
}

// Steer implements coreagent.Agent.
func (a *ReactLoopAgent) Steer(message llm.Message) error {
	return a.Send(message, coreagent.NextStep, true)
}

// Inject implements coreagent.Agent.
func (a *ReactLoopAgent) Inject(message llm.Message) error {
	return a.Send(message, coreagent.NextStep, false)
}

// Cancel implements coreagent.Agent. Queue persistence must not prevent
// cancellation of admitted work: the abort happens even when the clear fails.
func (a *ReactLoopAgent) Cancel(cause session.AgentCancelCause, options *coreagent.CancelOptions) error {
	keepInbox := options != nil && options.KeepInbox
	var err error
	if !keepInbox {
		err = a.inbox.Clear()
	}
	a.mu.Lock()
	var abort *turnAbort
	if a.phase.kind != phaseIdle {
		// A wake latched behind a live turn driver is retracted by an explicit
		// keepInbox cancel: DSH never latches a send behind a live driver (the
		// driver claims queued input itself), and Go's wider latching (so a
		// concurrent send is never stranded) would otherwise replay the parked
		// work at convergence instead of leaving it for a later wake.
		if !keepInbox || a.phase.kind == phaseRunning {
			a.phase.wakeRequested = false
		}
		abort = a.phase.abort
	}
	a.mu.Unlock()
	if abort != nil {
		abort.abort(cause)
	}
	return err
}

// RunMaintenance implements coreagent.Agent.
func (a *ReactLoopAgent) RunMaintenance(task func(signal context.Context) (any, error)) (any, error) {
	a.mu.Lock()
	if a.phase.kind != phaseIdle {
		a.mu.Unlock()
		return nil, fmt.Errorf(`agent "%s" already has active work`, a.id)
	}
	done := make(chan struct{})
	maintenance := &phase{kind: phaseMaintenance, abort: newTurnAbort(), lastTurn: a.phase.lastTurn}
	status := a.setPhaseLocked(maintenance)
	a.activityDone = done
	a.mu.Unlock()
	a.emitStatus(status)
	defer func() {
		a.mu.Lock()
		status := a.setPhaseLocked(&phase{kind: phaseIdle, lastTurn: maintenance.lastTurn})
		cause := maintenance.abort.cancelCause()
		// The queue decision shares the lock with the idle commit: a wake
		// latched by a concurrent send cannot be observed as idle without its
		// pending input.
		wake := (cause == nil || cause.Kind != "disposed") && maintenance.wakeRequested && a.inbox.HasPending()
		a.mu.Unlock()
		a.emitStatus(status)
		if wake {
			a.wakeDriver()
		}
		close(done)
	}()
	return task(maintenance.abort.ctx)
}

// wakeDriver starts one driver, or latches its wake until the current activity
// converges. A wake sent while idle always opens its turn boundary, even when
// its message was cleared; a latched wake is suppressed when the queue no
// longer holds it.
//
// Any non-idle phase latches: maintenance has no driver to claim the input, an
// aborted driver is on its way out, and a live driver may already be past its
// last queue check and about to commit idle. DSH can only latch maintenance and
// aborted activities because its send and its idle commit never interleave; a
// Go caller on another goroutine can land in exactly that window, and dropping
// its wake would strand the message in an idle agent. Disposal never latches,
// so teardown waits on no model turn.
func (a *ReactLoopAgent) wakeDriver() {
	if a.lifetime.Err() != nil {
		return
	}
	a.mu.Lock()
	if a.phase.kind != phaseIdle {
		if cause := a.phase.abort.cancelCause(); cause == nil || cause.Kind != "disposed" {
			a.phase.wakeRequested = true
		}
		a.mu.Unlock()
		return
	}
	done := make(chan struct{})
	a.activityDone = done
	running := &phase{kind: phaseRunning, abort: newTurnAbort(), turn: a.phase.lastTurn}
	status := a.setPhaseLocked(running)
	a.mu.Unlock()
	a.emitStatus(status)
	go func() {
		defer close(done)
		err := a.services.agents.WithInitiator(context.Background(), a, func(c context.Context) error {
			a.kick(c)
			return nil
		})
		if err != nil {
			// The initiator scope is closed (service teardown): no driver runs.
			a.mu.Lock()
			status := ""
			if a.phase == running {
				status = string(a.setPhaseLocked(&phase{kind: phaseIdle, lastTurn: running.turn}))
			}
			a.mu.Unlock()
			a.emitStatus(coreagent.AgentStatus(status))
		}
	}()
}

// WhenIdle implements coreagent.Agent.
func (a *ReactLoopAgent) WhenIdle(c context.Context) error {
	if c == nil {
		c = context.Background()
	}
	for {
		a.mu.Lock()
		activity := a.activityDone
		a.mu.Unlock()
		select {
		case <-activity:
		case <-c.Done():
			return c.Err()
		}
		a.mu.Lock()
		same := activity == a.activityDone
		a.mu.Unlock()
		if same {
			return nil
		}
	}
}

// throwError reports one failure at its live boundary, then preserves it for
// driver containment.
func (a *ReactLoopAgent) throwError(err error) error {
	a.mu.Lock()
	turn, step := a.phase.lastTurn, 0
	if a.phase.kind == phaseRunning {
		turn, step = a.phase.turn, a.phase.step
	}
	a.mu.Unlock()
	a.dispatch.Emit(coreagent.EventError, coreagent.ErrorPayload{Turn: turn, Step: step, Error: err})
	return err
}

// signal is the turn signal handed to listeners, adapters and tools.
func (a *ReactLoopAgent) signal(abort *turnAbort) context.Context {
	a.mu.Lock()
	values := a.driverValues
	a.mu.Unlock()
	return signalContext{Context: abort.ctx, values: values}
}

func (a *ReactLoopAgent) kick(c context.Context) {
	a.mu.Lock()
	a.driverValues = c
	a.mu.Unlock()
	func() {
		// Reported failures and cancellation are contained at the driver boundary.
		defer func() {
			if r := recover(); r != nil {
				a.loopCtx.Logger().Warn(fmt.Sprintf(`agent "%s": driver panicked: %v`, a.id, r), nil)
			}
		}()
		for {
			more, err := a.turn()
			if err != nil || !more {
				return
			}
		}
	}()
	a.mu.Lock()
	if a.phase.kind != phaseRunning {
		a.mu.Unlock()
		return
	}
	turn, latch := a.phase.turn, a.phase.wakeRequested
	// A wake latched after the driver's last queue check is replayed here; the
	// pending read shares the lock with the idle commit, so a send that lands
	// between them either latches (and is replayed) or sees idle (and starts a
	// driver) — it can never be stranded.
	wake := latch && a.inbox.HasPending()
	status := a.setPhaseLocked(&phase{kind: phaseIdle, lastTurn: turn})
	a.mu.Unlock()
	a.emitStatus(status)
	if wake {
		a.wakeDriver()
	}
}

// running returns the running phase and its current abort controller.
func (a *ReactLoopAgent) running() (*phase, *turnAbort, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.phase.kind != phaseRunning {
		return nil, nil, false
	}
	return a.phase, a.phase.abort, true
}

func (a *ReactLoopAgent) preStep(target coreagent.InboxTarget, turn, step int) (preparedStep, error) {
	_, abort, ok := a.running()
	if !ok {
		return preparedStep{}, fmt.Errorf(`agent "%s": pre-step outside running phase`, a.id)
	}
	signal := a.signal(abort)
	claimed, err := a.inbox.Claim(target, turn)
	if err != nil {
		return preparedStep{}, err
	}
	selection := a.model.Current()
	if selection == nil {
		return preparedStep{}, fmt.Errorf(`agent "%s" has no provider/model: set AgentOptions.provider and AgentOptions.model or record a model selection`, a.id)
	}
	toolStep, err := tools.CaptureToolStep(a.services.tools, a)
	if err != nil {
		return preparedStep{}, err
	}
	actx := coreagent.AssembleContextFor(a, signal)
	actx.Extra[coreagent.ExtraModelSelection] = *selection
	tools.WithAssemblyToolStep(actx, toolStep)
	assembly, err := a.services.prompt.Assemble(signal, actx)
	if err != nil {
		return preparedStep{}, err
	}
	if err := abort.err(); err != nil {
		return preparedStep{}, err
	}
	decision, err := coreagent.Waterfall(a.dispatch, signal, coreagent.EventPreStep,
		coreagent.PreStepPayload{Messages: slices.Clone(claimed), Turn: turn, Step: step, ModelSelection: *selection},
		func(context.Context) (coreagent.PreStepDecision, error) {
			sections, err := systemprompt.RenderContextSections(assembly)
			if err != nil {
				return coreagent.PreStepDecision{}, err
			}
			messages := slices.Clone(claimed)
			if context := a.runtimeContext.Project(sections); context != nil {
				messages = append(messages, *context)
			}
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: messages}, nil
		})
	if err != nil {
		return preparedStep{}, err
	}
	if err := abort.err(); err != nil {
		return preparedStep{}, err
	}
	if decision.Kind == coreagent.DecisionReject {
		return preparedStep{reject: true}, nil
	}
	return preparedStep{
		messages: decision.Messages, startsRequestSeries: decision.StartsRequestSeries,
		assembly: assembly, selection: *selection, toolStep: toolStep,
	}, nil
}

// turn opens one turn before claiming its first proposed step. It reports
// whether the driver continues with another turn.
func (a *ReactLoopAgent) turn() (bool, error) {
	ph, abort, ok := a.running()
	if !ok {
		return false, a.throwError(fmt.Errorf(`agent "%s": turn without driver reservation`, a.id))
	}
	if err := abort.err(); err != nil {
		return false, err
	}
	a.mu.Lock()
	turn := ph.turn + 1
	a.mu.Unlock()
	if _, err := a.session.Append(session.EventTurnStart, session.TurnStartData{Turn: turn}, nil); err != nil {
		return false, a.throwError(err)
	}
	a.mu.Lock()
	ph.turn = turn
	a.mu.Unlock()

	var turnEnds *session.TurnEndReason
	stopped, err := a.turnSteps(ph, abort, turn, &turnEnds)
	var thrown error
	if err != nil {
		// A cause is present exactly while the signal is aborted.
		cause := abort.cancelCause()
		// Every failure is structured: an LlmError keeps its facts, and
		// anything else flattens to ErrorChain text under the UNKNOWN code.
		if cause == nil {
			failure := llm.LlmFailure{Message: llm.ErrorChain(err), Code: "UNKNOWN"}
			if llmErr, isLlm := err.(*llm.LlmError); isLlm {
				failure = llmErr.Failure
			}
			turnEnds = &session.TurnEndReason{Kind: session.TurnEndError, Error: &failure}
		} else {
			turnEnds = &session.TurnEndReason{Kind: session.TurnEndAborted, Reason: cause}
		}
		// Before `turn/end` settles the claim, the inbox returns it unless the
		// queue was cleared.
		switch returnErr := a.inbox.ReturnClaims(); {
		case returnErr != nil:
			// kick() contains only reported failures; the original error is in `turn/end`.
			thrown = a.throwError(returnErr)
		case cause != nil:
			thrown = err
		default:
			thrown = a.throwError(err)
		}
	}
	if _, appendErr := a.session.Append(session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: *turnEnds}, nil); appendErr != nil {
		thrown = a.throwError(appendErr)
	}
	if thrown != nil {
		return false, thrown
	}
	if stopped || !a.inbox.HasPending() {
		return false, nil
	}
	a.mu.Lock()
	ph.abort = newTurnAbort()
	// A fresh controller makes a latch set on the old one stale: the live
	// driver claims the queue itself.
	ph.wakeRequested = false
	ph.step = 0
	a.mu.Unlock()
	return true, nil
}

// turnSteps runs the step loop of one turn. stopped reports a turn that
// returned early (reject, or an empty initial boundary); every exit sets
// turnEnds unless err is returned.
func (a *ReactLoopAgent) turnSteps(ph *phase, abort *turnAbort, turn int, turnEnds **session.TurnEndReason) (stopped bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			if recovered, ok := r.(error); ok {
				err = recovered
			} else {
				err = fmt.Errorf("%v", r)
			}
		}
	}()
	target := coreagent.NextTurn
	for {
		if err := abort.err(); err != nil {
			return false, err
		}
		a.mu.Lock()
		step := ph.step + 1
		a.mu.Unlock()
		decision, err := a.preStep(target, turn, step)
		if err != nil {
			return false, err
		}
		if decision.reject {
			*turnEnds = &session.TurnEndReason{Kind: session.TurnEndBlocked}
			return true, nil
		}
		if *turnEnds != nil && len(decision.messages) == 0 {
			return false, nil
		}
		// A removed waking message or an enter decision rewritten to empty
		// still owns the initial turn boundary, but it spends no model call.
		a.mu.Lock()
		first := ph.step == 0
		a.mu.Unlock()
		if first && len(decision.messages) == 0 {
			*turnEnds = &session.TurnEndReason{Kind: session.TurnEndCompleted}
			return true, nil
		}
		if err := abort.err(); err != nil {
			return false, err
		}
		if _, err := a.session.Append(session.EventStepStart, session.StepData{Turn: turn, Step: step}, nil); err != nil {
			return false, err
		}
		a.mu.Lock()
		ph.step = step
		a.mu.Unlock()
		if err := a.runStep(decision, turn, step, turnEnds); err != nil {
			return false, err
		}
		if err := abort.err(); err != nil {
			return false, err
		}
		if *turnEnds != nil && len(a.inbox.readState().Queues.NextStep) == 0 {
			if err := a.dispatch.Serial(a.signal(abort), coreagent.EventTurnStopping, coreagent.TurnStoppingPayload{Turn: turn}); err != nil {
				return false, err
			}
			if err := abort.err(); err != nil {
				return false, err
			}
		}
		if *turnEnds != nil && len(a.inbox.readState().Queues.NextStep) == 0 {
			return false, nil
		}
		target = coreagent.NextStep
	}
}

// runStep executes one opened step with tool-call recovery and its closing
// `step/end`.
func (a *ReactLoopAgent) runStep(decision preparedStep, turn, step int, turnEnds **session.TurnEndReason) (err error) {
	var recoveryMu sync.Mutex
	recovery := session.NewToolCallRecovery("")
	stopRecovery, err := session.OnEvent(a.ctx, func(subject *session.Session, event session.SessionEvent) {
		if subject == a.session {
			recoveryMu.Lock()
			recovery.Observe(event)
			recoveryMu.Unlock()
		}
	})
	if err != nil {
		return err
	}
	defer func() {
		stopRecovery.Dispose()
		if _, endErr := a.session.Append(session.EventStepEnd, session.StepData{Turn: turn, Step: step}, nil); endErr != nil {
			err = endErr
		}
	}()
	stepEnd, stepErr := a.step(decision)
	if stepErr != nil {
		recoveryMu.Lock()
		results := recovery.Results()
		recoveryMu.Unlock()
		for _, event := range results {
			intent := &session.SurfaceIntent{SurfaceOp: session.AppendOp, SourceEventSeqs: event.SourceEventSeqs}
			if _, recoveryErr := a.session.Append(session.EventToolResult, event.Data, intent); recoveryErr != nil {
				return &AggregateError{Message: "Step failed and its pending tool results could not be recorded", Errors: []error{stepErr, recoveryErr}}
			}
		}
		return stepErr
	}
	// max-tokens is sticky: once any step hits the ceiling, later steps that
	// complete normally must not downgrade the turn outcome.
	if *turnEnds == nil || (*turnEnds).Kind != session.TurnEndMaxTokens {
		*turnEnds = stepEnd
	}
	return nil
}

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func (a *ReactLoopAgent) step(decision preparedStep) (*session.TurnEndReason, error) {
	ph, abort, ok := a.running()
	if !ok {
		return nil, fmt.Errorf(`agent "%s": step outside running phase`, a.id)
	}
	a.mu.Lock()
	turn, step := ph.turn, ph.step
	a.mu.Unlock()
	if err := abort.err(); err != nil {
		return nil, err
	}
	signal := a.signal(abort)
	assembly := decision.assembly
	firstAttempt := true
	for {
		config, prepared, err := a.prepareRequest(turn, step, decision.selection, abort)
		if err != nil {
			return nil, err
		}
		actx := coreagent.AssembleContextFor(a, signal)
		actx.Extra[coreagent.ExtraModelSelection] = decision.selection
		current := a.services.prompt.RefreshContext(assembly, actx)
		sections, err := systemprompt.RenderContextSections(current)
		if err != nil {
			return nil, err
		}
		context := a.runtimeContext.Project(sections)
		if err := abort.err(); err != nil {
			return nil, err
		}
		startsRequestSeries := firstAttempt && decision.startsRequestSeries
		contextAdmitted := false
		// A retry writes only the rebuild that an intervening compaction requires.
		if assembly.SystemUpdates != nil {
			updates, err := assembly.SystemUpdates(!firstAttempt)
			if err != nil {
				return nil, err
			}
			for _, update := range updates {
				intent := update.Intent
				if _, err := a.session.Append(session.EventSystemMessage, session.SystemMessageData{Turn: turn, Step: step, Message: update.Message}, &intent); err != nil {
					return nil, err
				}
			}
		}
		if firstAttempt {
			for _, message := range decision.messages {
				if message.Source.Kind == SourceRuntimeContext {
					if context != nil && !contextAdmitted {
						if _, err := a.session.Append(session.EventUserMessage, *context, appendIntent); err != nil {
							return nil, err
						}
						contextAdmitted = true
					}
				} else if _, err := a.session.Append(session.EventUserMessage, message, appendIntent); err != nil {
					return nil, err
				}
			}
		}
		if context != nil && !contextAdmitted {
			if _, err := a.session.Append(session.EventUserMessage, *context, appendIntent); err != nil {
				return nil, err
			}
		}
		firstAttempt = false
		request, err := a.buildRequest(config, prepared, assembly.Tools, turn, step, startsRequestSeries, signal, abort)
		if err != nil {
			return nil, err
		}
		a.assistantAttemptCounter++
		live := NewAssistantStreamAttempt(a.session.ID(), a.assistantAttemptCounter,
			func() int { return int(a.assistantStreamRevision.Add(1)) }, turn, step,
			func(frame coreagent.AssistantStreamFrame) {
				a.dispatch.Emit(coreagent.EventAssistantStream, coreagent.AssistantStreamPayload{Frame: frame})
			})
		started := false
		streamErr := func() error {
			var stream llm.ChunkStream
			if prepared != nil {
				prepared, err := prepared.Stream(request)
				if err != nil {
					return err
				}
				stream = prepared
			} else {
				stream = a.services.llm.Stream(request)
			}
			if err := abort.err(); err != nil {
				return err
			}
			live.Start()
			started = true
			for chunk, err := range stream {
				if err != nil {
					return err
				}
				if err := abort.err(); err != nil {
					return err
				}
				if err := live.Push(chunk); err != nil {
					return err
				}
			}
			return abort.err()
		}()
		if streamErr != nil {
			if !started {
				return nil, streamErr
			}
			if settlementErr := a.settleFailedStream(live, request, abort, turn, step); settlementErr != nil {
				return nil, &AggregateError{
					Message: "Assistant stream failed and its durable settlement was rejected",
					Errors:  []error{streamErr, settlementErr},
				}
			}
			return nil, streamErr
		}
		end, retry, err := a.finishStep(live, request, prepared, decision, abort, signal, turn, step)
		if err != nil {
			if !live.Ended() {
				live.Abandon()
			}
			return nil, err
		}
		if retry {
			continue
		}
		return end, nil
	}
}

// settleFailedStream records the durable settlement of a started attempt
// that failed or was cancelled.
func (a *ReactLoopAgent) settleFailedStream(live *AssistantStreamAttempt, request *llm.GenerateOptions, abort *turnAbort, turn, step int) error {
	appendAttempt := func() (session.SessionSeq, error) {
		event, err := a.session.Append(session.EventAssistantAttempt, session.AssistantAttemptData{Turn: turn, Step: step, Stream: live.Stream()}, nil)
		return event.Seq, err
	}
	if abort.ctx.Err() == nil {
		return live.Settle(session.EventAssistantAttempt, appendAttempt)
	}
	content := live.InterruptedBlocks()
	if len(content) == 0 {
		return live.Settle(session.EventAssistantAttempt, appendAttempt)
	}
	replay, err := live.ReplayState()
	if err != nil {
		// A replay state that cannot be serialized leaves the interrupted
		// message unfaithful, so the settlement is refused (DSH: the getter is
		// read inside the settlement try and its throw is the settlement error).
		return err
	}
	message := llm.CreateAssistantMessage(content, llm.AssistantProviderMetadata{Provider: request.Provider, Model: request.Model, ReplayState: replay})
	return live.Settle(session.EventAssistantMessage, func() (session.SessionSeq, error) {
		event, err := a.session.Append(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: step, Message: message, Interrupted: true, Usage: live.Usage(), Stream: live.Stream(),
		}, appendIntent)
		return event.Seq, err
	})
}

// finishStep settles a completed stream: a failed attempt consults
// `agent/request-error` (retry reports another attempt), a completed one
// records the message and executes its tool calls.
func (a *ReactLoopAgent) finishStep(live *AssistantStreamAttempt, request *llm.GenerateOptions, prepared *llm.PreparedLlmCall, decision preparedStep, abort *turnAbort, signal context.Context, turn, step int) (*session.TurnEndReason, bool, error) {
	finish := live.Finish()
	if finish.Kind == llm.FinishError || finish.Kind == llm.FinishAborted {
		if err := live.Settle(session.EventAssistantAttempt, func() (session.SessionSeq, error) {
			event, err := a.session.Append(session.EventAssistantAttempt, session.AssistantAttemptData{Turn: turn, Step: step, Stream: live.Stream()}, nil)
			return event.Seq, err
		}); err != nil {
			// The provider failure is the primary error: a refused settlement
			// must not replace it (DSH aggregates both).
			if finish.Failure != nil {
				return nil, false, &AggregateError{
					Message: "Assistant attempt failed and its durable settlement was rejected",
					Errors:  []error{llm.LlmErrorFromFailure(*finish.Failure, nil), err},
				}
			}
			return nil, false, err
		}
		var failure llm.LlmFailure
		if finish.Failure != nil {
			failure = *finish.Failure
		}
		payload := coreagent.RequestErrorPayload{Turn: turn, Step: step, Provider: request.Provider, Failure: failure}
		if prepared != nil {
			policy := prepared.RetryPolicy.Clone()
			payload.RetryPolicy = &policy
		}
		action, err := coreagent.Waterfall(a.dispatch, signal, coreagent.EventRequestError, payload,
			func(context.Context) (*coreagent.RequestErrorAction, error) { return nil, nil })
		if err != nil {
			return nil, false, err
		}
		if err := abort.err(); err != nil {
			return nil, false, err
		}
		if action == nil || action.Kind != coreagent.RequestErrorRetry {
			return nil, false, llm.LlmErrorFromFailure(failure, nil)
		}
		return nil, true, nil
	}

	blocks, err := live.Blocks()
	if err != nil {
		return nil, false, err
	}
	replay, err := live.ReplayState()
	if err != nil {
		return nil, false, err
	}
	message := llm.CreateAssistantMessage(blocks, llm.AssistantProviderMetadata{Provider: request.Provider, Model: request.Model, ReplayState: replay})
	if err := live.Settle(session.EventAssistantMessage, func() (session.SessionSeq, error) {
		event, err := a.session.Append(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: step, Message: message, Usage: live.Usage(), Stream: live.Stream(),
		}, appendIntent)
		return event.Seq, err
	}); err != nil {
		return nil, false, err
	}
	if finish.Kind == llm.FinishMaxTokens {
		return &session.TurnEndReason{Kind: session.TurnEndMaxTokens}, false, nil
	}

	var toolCalls []llm.ContentBlock
	for _, block := range message.Content {
		if block.Type == llm.BlockToolCall {
			toolCalls = append(toolCalls, block)
		}
	}
	if len(toolCalls) == 0 {
		return &session.TurnEndReason{Kind: session.TurnEndCompleted}, false, nil
	}
	result, err := a.services.tools.Execute(tools.ToolBatchInput{
		Calls: toolCalls, Signal: signal, Agent: a, Log: &tools.ToolBatchLog{Turn: turn, Step: step},
		MaxParallelToolCalls: a.services.maxParallelToolCalls(), ToolStep: decision.toolStep,
	})
	if err != nil {
		var batchErr *tools.ToolBatchExecutionError
		if !errors.As(err, &batchErr) || err != error(batchErr) {
			return nil, false, err
		}
		for _, context := range batchErr.Partial.AdditionalContexts {
			if _, spliceErr := a.inbox.Splice(coreagent.NextStep, infinity, 0, []llm.Message{context}); spliceErr != nil {
				return nil, false, spliceErr
			}
		}
		return nil, false, batchErr.Cause
	}
	for _, context := range result.AdditionalContexts {
		if _, err := a.inbox.Splice(coreagent.NextStep, infinity, 0, []llm.Message{context}); err != nil {
			return nil, false, err
		}
	}
	if result.Concluded {
		return &session.TurnEndReason{Kind: session.TurnEndCompleted}, false, nil
	}
	return nil, false, nil
}

func effortLabel(effort llm.ReasoningEffortID) string {
	if effort == "" {
		return "adapter default"
	}
	return string(effort)
}

// prepareRequest resolves request config for the step's selection and binds
// its adapter before admitting model-visible input.
func (a *ReactLoopAgent) prepareRequest(turn, step int, selection coreagent.ModelSelection, abort *turnAbort) (llm.LlmCallConfig, *llm.PreparedLlmCall, error) {
	signal := a.signal(abort)
	// A loop instance seeds output controls from its options until it logs
	// its own header; later steps re-resolve marked defaults.
	var controls llm.LlmCallControls
	if a.requestHeaderLogged {
		if header := a.session.RequestHeader(); header != nil {
			controls = requestProposal(*header).LlmCallControls.Clone()
		}
	} else if a.options.MaxTokens != nil {
		maxTokens := *a.options.MaxTokens
		controls.MaxTokens = &maxTokens
	}
	controls.ReasoningEffort = selection.ReasoningEffort
	seed := llm.LlmCallConfig{Provider: selection.Provider, Model: selection.Model, LlmCallControls: controls}
	proposed, err := coreagent.Waterfall(a.dispatch, signal, coreagent.EventRequest,
		coreagent.RequestPayload{Turn: turn, Step: step},
		func(context.Context) (llm.LlmCallConfig, error) { return seed.Clone(), nil })
	if err != nil {
		return llm.LlmCallConfig{}, nil, err
	}
	if err := abort.err(); err != nil {
		return llm.LlmCallConfig{}, nil, err
	}
	if proposed.Provider != selection.Provider || proposed.Model != selection.Model {
		return llm.LlmCallConfig{}, nil, fmt.Errorf(`agent "%s": agent/request proposed "%s/%s" after step preparation fixed "%s/%s"; use agent.model.select() before step preparation`,
			a.id, proposed.Provider, proposed.Model, selection.Provider, selection.Model)
	}
	if proposed.ReasoningEffort != selection.ReasoningEffort {
		return llm.LlmCallConfig{}, nil, fmt.Errorf(`agent "%s": agent/request proposed reasoning effort "%s" after step preparation fixed "%s"; use agent.model.select() before step preparation`,
			a.id, effortLabel(proposed.ReasoningEffort), effortLabel(selection.ReasoningEffort))
	}
	config := proposed
	prepared, err := a.services.llm.PrepareCall(signal, proposed, nil)
	if err != nil {
		// Middleware may serve an unregistered route; terminal dispatch still
		// requires an adapter.
		llmErr, ok := err.(*llm.LlmError)
		if !ok || llmErr.Failure.Code != "NO_ADAPTER" {
			return llm.LlmCallConfig{}, nil, err
		}
		prepared = nil
	} else {
		config = prepared.Config
	}
	if err := abort.err(); err != nil {
		return llm.LlmCallConfig{}, nil, err
	}
	return config, prepared, nil
}

// buildRequest logs the resolved envelope and derives a request from the
// admitted surface.
func (a *ReactLoopAgent) buildRequest(config llm.LlmCallConfig, prepared *llm.PreparedLlmCall, toolSchemas []llm.ToolSchema, turn, step int, startsRequestSeries bool, signal context.Context, abort *turnAbort) (*llm.GenerateOptions, error) {
	s := a.session
	surfaceGeneration := s.Surface().ContentGeneration()
	proposedHeader := session.EpochHeader{Config: config}
	if prepared != nil {
		defaults := prepared.AdapterDefaults
		proposedHeader.AdapterDefaults = &defaults
	}
	if len(toolSchemas) > 0 {
		proposedHeader.Tools = toolSchemas
	}
	header := session.CanonicalHeader(proposedHeader)
	baseline := s.RequestHeader()
	startsSeries := startsRequestSeries || a.requestSurfaceGeneration != surfaceGeneration
	var headerSeq *session.SessionSeq
	switch {
	case !a.requestHeaderLogged:
		// Compaction during the first resumed pre-step must still mark a new series.
		reason := session.HeaderResume
		if baseline == nil {
			reason = session.HeaderInitial
		}
		event, err := s.Append(session.EventRequestHeader, session.RequestHeaderData{Header: header, Reason: reason, StartsSeries: startsSeries}, nil)
		if err != nil {
			return nil, err
		}
		headerSeq = &event.Seq
		a.requestHeaderLogged = true
	case baseline == nil || !session.HeaderEquals(*baseline, header):
		event, err := s.Append(session.EventRequestHeader, session.RequestHeaderData{Header: header, Reason: session.HeaderChange, StartsSeries: startsSeries}, nil)
		if err != nil {
			return nil, err
		}
		headerSeq = &event.Seq
	case startsSeries:
		if _, err := s.Append(session.EventRequestHeader, session.RequestHeaderData{Header: header, Reason: session.HeaderSeries}, nil); err != nil {
			return nil, err
		}
	}
	if baseline != nil && headerSeq != nil {
		previousNames := map[string]bool{}
		for _, tool := range baseline.Tools {
			previousNames[tool.Name] = true
		}
		currentNames := map[string]bool{}
		for _, tool := range toolSchemas {
			currentNames[tool.Name] = true
		}
		var content []llm.ContentBlock
		additions := 0
		for _, tool := range toolSchemas {
			if !previousNames[tool.Name] {
				content = append(content, llm.ToolAdditionBlock(tool.Name))
				additions++
			}
		}
		for _, tool := range baseline.Tools {
			if !currentNames[tool.Name] {
				content = append(content, llm.ToolRemovalBlock(tool.Name))
			}
		}
		if len(content) > 0 {
			data := session.DeveloperMessageData{
				Turn: turn, Step: step,
				Message: llm.CreateDeveloperMessage(content, llm.MessageSource{Kind: "tool-registry"}),
			}
			if additions > 0 {
				data.HeaderSeq = headerSeq
			}
			if _, err := s.Append(session.EventDeveloperMessage, data, appendIntent); err != nil {
				return nil, err
			}
		}
	}
	a.requestSurfaceGeneration = surfaceGeneration

	requestContext := session.RequestContext{Provider: config.Provider, Model: config.Model}
	if prepared != nil {
		if prepared.Context != nil {
			window := prepared.Context.ContextWindow
			requestContext.ContextWindow = &window
		}
		requestContext.SystemPromptUpdate = prepared.SystemPromptUpdate
	}
	previous := s.RequestContext()
	if previous == nil || previous.Provider != requestContext.Provider || previous.Model != requestContext.Model ||
		!sameIntPtr(previous.ContextWindow, requestContext.ContextWindow) || previous.SystemPromptUpdate != requestContext.SystemPromptUpdate {
		if _, err := s.Append(session.EventRequestContext, requestContext, nil); err != nil {
			return nil, err
		}
	}
	if err := abort.err(); err != nil {
		return nil, err
	}

	messages, err := s.DeriveMessages()
	if err != nil {
		return nil, err
	}
	toolHistory, err := s.ToolHistory()
	if err != nil {
		return nil, err
	}
	request := &llm.GenerateOptions{
		Provider: header.Config.Provider, Model: header.Config.Model, ReasoningEffort: header.Config.ReasoningEffort,
		Temperature: header.Config.Temperature, MaxTokens: header.Config.MaxTokens, Stop: header.Config.Stop,
		Messages: messages, ToolHistory: &toolHistory, Tools: header.Tools,
		SessionID: string(s.ID()), Signal: signal,
	}
	return llm.MarkAgentLoopRequest(request), nil
}

func sameIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
