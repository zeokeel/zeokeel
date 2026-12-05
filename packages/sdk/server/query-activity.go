// Port of DSH packages/sdk/server/src/query-activity.ts.
//
// Observe command-admitted activity through quiescence and preserve a goal's
// first terminal outcome.

package sdkserver

import (
	"context"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	goal "github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// QueryActivity is one command's SDK completion observer; its listeners end at
// completion, rejection, or shutdown.
type QueryActivity struct {
	ctx       cordis.Context
	agent     coreagent.Agent
	transport protocol.Peer
	signal    context.Context
	onClose   func(activity *QueryActivity)

	mu          sync.Mutex
	commandID   commands.CommandId
	result      *commands.CommandResult
	closed      bool
	input       bool
	inputIdle   bool
	goalID      goal.GoalID
	goalOutcme  string
	goalStopped bool
	response    string
	turnReason  string
	disposers   []*cordis.Disposer
	abortStop   func() bool
}

// NewQueryActivity subscribes before the native command starts so fast input
// and completion cannot be lost.
//
// ownsInvocation reports whether activity in flight belongs to this native
// invocation. DSH uses AsyncLocalStorage to answer that; the Go replacement is
// the server-owned invocation slot: it is current from before `commands.Execute`
// until that call returns, and a newer invocation for the same Session clears
// it, so a concurrent sibling command cannot be credited with this one's input
// (see PARITY deviation 1). The callback MUST NOT take the observer's lock: the
// session listener calls it with that lock held.
func NewQueryActivity(
	ctx cordis.Context,
	agent coreagent.Agent,
	transport protocol.Peer,
	signal context.Context,
	ownsInvocation func() bool,
	onClose func(activity *QueryActivity),
) (*QueryActivity, error) {
	activity := &QueryActivity{
		ctx: ctx, agent: agent, transport: transport, signal: signal, onClose: onClose,
		turnReason: "completed",
	}
	if signal == nil {
		activity.signal = context.Background()
	}
	disposers := make([]*cordis.Disposer, 0, 5)
	sessionDisposer, err := session.OnEvent(ctx, func(current *session.Session, event session.SessionEvent) {
		if current != agent.Session() {
			return
		}
		activity.onEvent(ownsInvocation, event)
	})
	if err != nil {
		return nil, err
	}
	disposers = append(disposers, sessionDisposer)

	activationDisposer, err := goal.OnActivationChanged(ctx, func(payload goal.GoalActivationChanged) {
		activity.mu.Lock()
		goalID := activity.goalID
		activity.mu.Unlock()
		if payload.SessionID != agent.Session().ID() || payload.Goal == nil || goalID == "" ||
			payload.Goal.ID != goalID || payload.Goal.Activation != goal.Disarmed {
			return
		}
		// Terminal mutations also change activation before their durable event
		// is forwarded. Only a still-active goal needs a separate failure
		// report here.
		service := activity.goals()
		if service == nil {
			// The goal provider is unloading inside this dispatch (DSH's
			// `ctx.get('goals')?.get(agent)`): the unload hook reports it.
			return
		}
		if view, err := service.Get(agent); err == nil && view != nil && view.Phase == goal.PhaseActive {
			activity.mu.Lock()
			activity.goalStopped = true
			activity.mu.Unlock()
			activity.check()
		}
	})
	if err != nil {
		disposeAll(disposers)
		return nil, err
	}
	disposers = append(disposers, activationDisposer)

	statusDisposer, err := coreagent.OnStatus(ctx, func(payload coreagent.StatusPayload) error {
		if payload.Agent != agent {
			return nil
		}
		activity.check()
		return nil
	})
	if err != nil {
		disposeAll(disposers)
		return nil, err
	}
	disposers = append(disposers, statusDisposer)

	errorDisposer, err := coreagent.OnError(ctx, func(payload coreagent.ErrorPayload) error {
		activity.mu.Lock()
		if payload.Agent == agent && (activity.input || activity.goalID != "") {
			activity.turnReason = "error"
		}
		activity.mu.Unlock()
		return nil
	})
	if err != nil {
		disposeAll(disposers)
		return nil, err
	}
	disposers = append(disposers, errorDisposer)

	disposedDisposer, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		if payload.Agent == agent {
			activity.finish("error", "The Session Agent was disposed before the input finished.")
		}
		return nil
	})
	if err != nil {
		disposeAll(disposers)
		return nil, err
	}
	disposers = append(disposers, disposedDisposer)

	activity.disposers = disposers
	activity.abortStop = context.AfterFunc(activity.signal, func() { activity.Close() })
	return activity, nil
}

// abortStop releases the lifetime-abort subscription.
func (a *QueryActivity) abortStopRelease() {
	if a.abortStop != nil {
		a.abortStop()
		a.abortStop = nil
	}
}

// onEvent folds one session event of the observed agent.
func (a *QueryActivity) onEvent(ownsInvocation func() bool, event session.SessionEvent) {
	a.mu.Lock()
	own := a.result == nil && !a.closed && ownsInvocation()
	switch event.Type {
	case commands.EventCommandRun:
		if own {
			var run commands.CommandRunData
			if event.DecodeData(&run) == nil && a.commandID == "" {
				a.commandID = run.CommandID
			}
		}
	case coreagent.EventInboxSpliced:
		if own {
			var spliced coreagent.InboxSplicedData
			if event.DecodeData(&spliced) == nil {
				for _, message := range spliced.Inserted {
					if message.Source.Kind == llm.SourceUser {
						a.input = true
						break
					}
				}
			}
		}
	case goal.EventGoalChange:
		var change goal.GoalChangeMeta
		if event.DecodeData(&change) == nil {
			if own && (change.Operation == goal.OpCreate || change.Operation == goal.OpResume) {
				a.goalID = change.Goal.ID
			}
			if change.Operation == goal.OpClear {
				if change.Cleared.ID == a.goalID && a.goalOutcme == "" {
					a.goalOutcme = "aborted"
				}
			} else if change.Goal.ID == a.goalID && change.Goal.Phase != goal.PhaseActive && a.goalOutcme == "" {
				switch change.Goal.Phase {
				case goal.PhaseComplete:
					a.goalOutcme = "completed"
				case goal.PhasePaused:
					a.goalOutcme = "aborted"
				default:
					a.goalOutcme = "error"
				}
			}
		}
	}
	if a.input || a.goalID != "" {
		switch event.Type {
		case session.EventAssistantMessage:
			var data session.AssistantMessageData
			if event.DecodeData(&data) == nil {
				a.response = llm.ExtractTextContent(data.Message.Content)
			}
		case session.EventTurnEnd:
			var data session.TurnEndData
			if event.DecodeData(&data) == nil {
				a.turnReason = data.Reason.Kind
			}
		}
	}
	a.mu.Unlock()
	a.check()
}

// Accept retains native settlement; admitted input waits through replacement
// work before completing.
func (a *QueryActivity) Accept(execution commands.CommandExecution) {
	a.mu.Lock()
	a.commandID = execution.CommandID
	result := execution.Result
	a.result = &result
	input := a.input
	a.mu.Unlock()
	if input {
		// A cancelled driver can publish idle before starting the command's
		// queued input.
		go func() {
			if err := a.agent.WhenIdle(context.Background()); err != nil {
				return
			}
			a.mu.Lock()
			if a.closed {
				a.mu.Unlock()
				return
			}
			a.inputIdle = true
			a.mu.Unlock()
			a.check()
		}()
	}
	a.check()
}

// GoalUnavailable reports withdrawal of the optional provider needed by an
// active goal query.
func (a *QueryActivity) GoalUnavailable() {
	a.mu.Lock()
	window := a.goalID != ""
	a.mu.Unlock()
	if window {
		a.finish("error", "The goal service was unloaded before the goal finished.")
	}
}

// Close releases all listeners when the request fails or the server shuts
// down.
func (a *QueryActivity) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	disposers := a.disposers
	a.disposers = nil
	a.mu.Unlock()
	a.abortStopRelease()
	disposeAll(disposers)
	if a.onClose != nil {
		a.onClose(a)
	}
}

func (a *QueryActivity) check() {
	a.mu.Lock()
	if a.closed || a.result == nil {
		a.mu.Unlock()
		return
	}
	result := *a.result
	input, inputIdle := a.input, a.inputIdle
	goalID, goalOutcome, goalStopped := a.goalID, a.goalOutcme, a.goalStopped
	response, turnReason := a.response, a.turnReason
	status := a.agent.Status()
	a.mu.Unlock()

	if result.Kind == commands.KindError {
		text := ""
		if result.Text != nil {
			text = *result.Text
		}
		a.finish("error", text)
		return
	}
	if input && !inputIdle {
		return
	}
	if goalID != "" {
		outcome := goalOutcome
		if outcome == "" && goalStopped {
			outcome = "error"
		}
		if outcome == "" || status != coreagent.StatusIdle {
			return
		}
		reason := outcome
		if reason == "completed" {
			reason = turnReason
		}
		failure := ""
		if goalOutcome == "" {
			failure = "Goal execution stopped before reaching a terminal state."
		}
		if response == "" {
			response = failure
		}
		a.finish(reason, response)
		return
	}
	if input {
		a.finish(turnReason, response)
		return
	}
	text := ""
	if result.Text != nil {
		text = *result.Text
	}
	a.finish("completed", text)
}

func (a *QueryActivity) finish(finishReason, finalResponse string) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	commandID := a.commandID
	a.mu.Unlock()
	if a.signal.Err() != nil {
		// The server lifetime is aborted, so shutdown owns the teardown: DSH's
		// abort listener has already closed the observation and no completion
		// is reported for a query released by shutdown.
		a.Close()
		return
	}
	if commandID != "" {
		a.transport.Notify(protocol.NotificationSessionQueryCompleted, protocol.SessionQueryCompletedNotification{
			SessionID:     a.agent.Session().ID(),
			CommandID:     commandID,
			FinalResponse: finalResponse,
			FinishReason:  finishReason,
		})
	}
	a.Close()
}

// goals resolves the optional goal service.
func (a *QueryActivity) goals() *goal.GoalService {
	service, ok := cordis.Get(a.ctx, goal.Key)
	if !ok {
		return nil
	}
	return service
}

// disposeAll disposes listeners in reverse order.
func disposeAll(disposers []*cordis.Disposer) {
	for i := len(disposers) - 1; i >= 0; i-- {
		if disposers[i] != nil {
			disposers[i].Dispose()
		}
	}
}
