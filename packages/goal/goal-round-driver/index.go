// Port of DSH packages/goal/goal-round-driver/src/index.ts.
//
// Same-session goal-round driver over public agent, session, and goal
// services: automatic continuation, admission fences for the reserved round,
// and teardown that never leaves hidden authority behind.

package goalrounddriver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "goal-round-driver"

// Inject is DSH `export const inject = ['agents', 'goals', 'sessions']`.
var Inject = []string{agent.ServiceName, goal.ServiceName, session.ServiceName}

// roundIdentity is the identity reserved before a goal continuation enters the
// agent inbox.
type roundIdentity struct {
	goalID   string
	revision int64
	round    int64
}

// Attempt phases.
const (
	phaseQueued   = "queued"
	phaseClaimed  = "claimed"
	phaseAdmitted = "admitted"
)

// roundAttempt is one queued, claimed, or admitted goal message retained until
// whole-agent quiescence.
type roundAttempt struct {
	roundIdentity
	messageID llm.MessageID
	content   []llm.ContentBlock
	phase     string
	cancelled bool
	stale     bool
}

// driverState is the serialized process-local scheduling state for one exact
// Agent lifecycle.
type driverState struct {
	agent           agent.Agent
	attempt         *roundAttempt
	competingQueued bool
	needsCheckpoint bool
	requested       bool
	running         bool
	stopping        bool
}

// Plugin is the Loader row `@deepseek-ai/dsh-goal-round-driver`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements DSH `export const inject`.
func (*Plugin) Inject() []string { return Inject }

// Activate installs automatic same-session continuation and its race fences.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	agents, ok := cordis.Get(ctx, agent.Key)
	if !ok || agents == nil {
		return fmt.Errorf("goal-round-driver: the agents service is unavailable")
	}
	goals, ok := cordis.Get(ctx, goal.Key)
	if !ok || goals == nil {
		return fmt.Errorf("goal-round-driver: the goals service is unavailable")
	}
	sessions, ok := cordis.Get(ctx, session.Key)
	if !ok || sessions == nil {
		return fmt.Errorf("goal-round-driver: the sessions service is unavailable")
	}
	subagents, _ := cordis.Get(ctx, subagent.Key)

	d := &driver{
		ctx: ctx, agents: agents, goals: goals, sessions: sessions, subagents: subagents,
		states: map[agent.Agent]*driverState{}, toolDepth: map[agent.Agent]int{},
		unloading: make(chan struct{}),
	}
	if err := d.listen(); err != nil {
		return err
	}
	// Loading a lifecycle driver over existing agents never inherits hidden
	// automatic authority from an earlier producer instance.
	for _, live := range agents.List() {
		d.disarm(d.stateFor(live))
	}
	_, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { d.close() })}
	})
	return err
}

// driver is one plugin activation's scheduling core.
type driver struct {
	ctx       cordis.Context
	agents    *agent.AgentRegistry
	goals     *goal.GoalService
	sessions  *session.SessionStore
	subagents *subagent.Runtime

	mu        sync.Mutex
	states    map[agent.Agent]*driverState
	toolDepth map[agent.Agent]int
	stopping  bool
	wg        sync.WaitGroup
	unloading chan struct{}
	closeOnce sync.Once
}

// warn logs one contained driver failure in DSH's wording.
func (d *driver) warn(format string, args ...any) {
	d.ctx.Logger().Warn(fmt.Sprintf(format, args...), nil)
}

// stateFor creates state for an exact currently live agent.
func (d *driver) stateFor(a agent.Agent) *driverState {
	d.mu.Lock()
	defer d.mu.Unlock()
	if existing, ok := d.states[a]; ok {
		return existing
	}
	state := &driverState{agent: a}
	d.states[a] = state
	return state
}

// isLive reports whether this exact Agent remains the registry's entry.
func (d *driver) isLive(a agent.Agent) bool {
	live, ok := d.agents.Get(a.ID())
	return ok && live != nil && live == a
}

// currentGoal reads the goal only when the exact Agent remains live.
func (d *driver) currentGoal(state *driverState) *goal.GoalView {
	if !d.isLive(state.agent) {
		return nil
	}
	view, err := d.goals.Get(state.agent)
	if err != nil {
		return nil
	}
	return view
}

// drivable reports whether a goal may receive automatic rounds.
func drivable(view *goal.GoalView) bool {
	return view != nil && view.Phase == goal.PhaseActive && view.Activation == goal.Armed
}

// fiberActive reports whether this plugin's fiber is active.
func (d *driver) fiberActive() bool {
	fiber := d.ctx.Fiber()
	return fiber != nil && fiber.State() == cordis.Active
}

// readyToDrive reports whether this exact lifecycle is quiescent with no
// competing prompt.
func (d *driver) readyToDrive(state *driverState) bool {
	d.mu.Lock()
	stopping := state.stopping
	competing := state.competingQueued
	d.mu.Unlock()
	return d.fiberActive() && !stopping && d.isLive(state.agent) &&
		state.agent.Status() == agent.StatusIdle && !competing
}

// readyAfterCheckpoint rechecks every condition an awaited checkpoint may have
// changed.
func (d *driver) readyAfterCheckpoint(state *driverState) bool {
	d.mu.Lock()
	needs := state.needsCheckpoint
	d.mu.Unlock()
	return d.readyToDrive(state) && !needs
}

// disarm removes automatic authority while preserving the durable phase.
func (d *driver) disarm(state *driverState) {
	defer func() {
		if recovered := recover(); recovered != nil {
			d.warn("goal-round-driver: could not disarm agent %q: %v", state.agent.ID(), recovered)
		}
	}()
	view := d.currentGoal(state)
	if view != nil && view.Activation == goal.Armed {
		if _, err := d.goals.Disarm(state.agent); err != nil {
			d.warn("goal-round-driver: could not disarm agent %q: %v", state.agent.ID(), err)
		}
	}
}

// restoreOtherClaimed preserves claimed step context when this driver drops
// only its own round.
func restoreOtherClaimed(a agent.Agent, messages []llm.Message, messageID llm.MessageID) {
	retained := make([]llm.Message, 0, len(messages))
	for _, message := range messages {
		if message.ID == messageID {
			continue
		}
		if source, ok := goalSource(message.Source); ok && source.Round == 0 {
			continue
		}
		retained = append(retained, message)
	}
	inbox := a.Inbox()
	nextStep, nextTurn := inbox.NextStep(), inbox.NextTurn()
	for index := len(retained) - 1; index >= 0; index-- {
		message := retained[index]
		if pendingContains(nextStep, message.ID) || pendingContains(nextTurn, message.ID) {
			continue
		}
		if err := inbox.Prepend(agent.NextStep, message); err != nil {
			return
		}
	}
}

// pendingContains reports whether a pending list holds one message id.
func pendingContains(messages []llm.Message, id llm.MessageID) bool {
	for _, message := range messages {
		if message.ID == id {
			return true
		}
	}
	return false
}

// drive processes admitted work at quiescence, then reserves at most one next
// round.
func (d *driver) drive(state *driverState) {
	a := state.agent
	if !d.readyToDrive(state) {
		return
	}
	d.mu.Lock()
	needsCheckpoint := state.needsCheckpoint
	if needsCheckpoint {
		state.needsCheckpoint = false
	}
	d.mu.Unlock()
	if needsCheckpoint {
		if _, err := d.sessions.Flush(context.Background(), a.Session()); err != nil {
			d.warn("goal-round-driver: durability checkpoint failed for agent %q: %v", a.ID(), err)
			d.disarm(state)
			return
		}
		// A mutation or ordinary prompt may have arrived while the
		// checkpoint was settling. Give it its own checkpoint / turn before
		// reserving.
		if !d.readyAfterCheckpoint(state) {
			return
		}
	}

	d.mu.Lock()
	attempt := state.attempt
	if attempt != nil {
		state.attempt = nil
		state.needsCheckpoint = true
		state.requested = true
	}
	d.mu.Unlock()
	if attempt != nil {
		return
	}

	view := d.currentGoal(state)
	if !drivable(view) {
		return
	}
	// A round started while descendants progress would only wait for them.
	// Every goal mutation requests a checkpoint, so passing the recheck proves
	// this goal view is still current.
	if d.subagents != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = d.subagents.WaitForTreeWork(a)
		}()
		select {
		case <-done:
		case <-d.unloading:
		}
		if !d.readyAfterCheckpoint(state) {
			return
		}
	}
	if view.RoundsStarted >= view.MaxGoalRounds {
		d.block(a, *view, goal.GoalBlockReason{
			Code:    "round-limit",
			Message: fmt.Sprintf("Goal reached its configured limit of %d rounds.", view.MaxGoalRounds),
		})
		return
	}

	round := view.RoundsStarted + 1
	content := RenderGoalRoundPrompt(*view, round)
	message := goalRoundMessage(*view, round, content)
	reservation := &roundAttempt{
		roundIdentity: roundIdentity{goalID: view.ID, revision: view.Revision, round: round},
		messageID:     message.ID,
		content:       content,
		phase:         phaseQueued,
	}
	d.mu.Lock()
	state.attempt = reservation
	d.mu.Unlock()
	if err := a.Followup(message); err != nil {
		d.mu.Lock()
		state.attempt = nil
		d.mu.Unlock()
		d.warn("goal-round-driver: could not queue round %d for agent %q: %v", round, a.ID(), err)
		latest := d.currentGoal(state)
		if latest != nil && latest.ID == view.ID && latest.Revision == view.Revision &&
			latest.Phase == goal.PhaseActive && latest.Activation == goal.Armed {
			d.block(a, *latest, goal.GoalBlockReason{
				Code:    "queue-failed",
				Message: fmt.Sprintf("Could not queue goal round %d: %v", round, err),
			})
		}
	}
}

// block records one driver-side blocked reason.
func (d *driver) block(a agent.Agent, view goal.GoalView, reason goal.GoalBlockReason) {
	if _, err := d.goals.Block(a, goal.GoalRef{ID: view.ID, Revision: view.Revision}, reason); err != nil {
		d.warn("goal-round-driver: could not block goal %q: %v", view.ID, err)
	}
}

// requestDrive coalesces triggers onto one agent-local serialized driver.
func (d *driver) requestDrive(state *driverState) {
	d.mu.Lock()
	if d.stopping || state.stopping {
		d.mu.Unlock()
		return
	}
	state.requested = true
	if state.running {
		d.mu.Unlock()
		return
	}
	state.running = true
	d.wg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.wg.Done()
		for {
			d.mu.Lock()
			if !state.requested || d.stopping || state.stopping {
				state.running = false
				d.mu.Unlock()
				return
			}
			state.requested = false
			d.mu.Unlock()
			if err := d.driveSafely(state); err != nil {
				d.warn("goal-round-driver: driver failed for agent %q: %v", state.agent.ID(), err)
				d.disarm(state)
			}
		}
	}()
}

// driveSafely runs one drive pass with panic containment.
func (d *driver) driveSafely(state *driverState) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	d.drive(state)
	return nil
}

// validReservation fails closed unless the queued prompt still owns the exact
// live revision.
func (d *driver) validReservation(state *driverState, content []llm.ContentBlock, source goal.GoalMessageSource) bool {
	// `phase` and `stale` are mutable reservation fields: the unload path
	// (`close`) and `dropAttempt` write them under `d.mu`, so they must be read
	// under the same lock. Reading them after the unlock races with a
	// concurrent disposal of the driver's fiber.
	d.mu.Lock()
	attempt := state.attempt
	stopping := state.stopping
	phase, stale := "", false
	if attempt != nil {
		phase = attempt.phase
		stale = attempt.stale
	}
	d.mu.Unlock()
	if !d.fiberActive() || stopping || attempt == nil || phase != phaseClaimed || stale {
		return false
	}
	if !sameQueued(content, source, attempt) {
		return false
	}
	view := d.currentGoal(state)
	if view == nil || view.ID != source.GoalID || view.Revision != source.Revision {
		return false
	}
	if view.Phase != goal.PhaseActive || view.Activation != goal.Armed {
		return false
	}
	return source.Round == view.RoundsStarted+1
}

// sameRound compares a source to one reserved identity.
func sameRound(source goal.GoalMessageSource, round roundIdentity) bool {
	return source.GoalID == round.goalID && source.Revision == round.revision && source.Round == round.round
}

// sameQueued compares the complete queued record to the driver's reservation.
func sameQueued(content []llm.ContentBlock, source goal.GoalMessageSource, attempt *roundAttempt) bool {
	if source.Round <= 0 {
		return false
	}
	return sameRound(source, attempt.roundIdentity) && contentEqual(content, attempt.content)
}

// contentEqual is DSH `isDeepStrictEqual` over content blocks.
func contentEqual(left, right []llm.ContentBlock) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return bytes.Equal(leftJSON, rightJSON)
}

// goalSource reads a goal-round message source.
func goalSource(source llm.MessageSource) (goal.GoalMessageSource, bool) {
	if source.Kind != goal.SourceKind || len(source.Raw) == 0 {
		return goal.GoalMessageSource{}, false
	}
	var parsed goal.GoalMessageSource
	if err := json.Unmarshal(source.Raw, &parsed); err != nil {
		return goal.GoalMessageSource{}, false
	}
	if parsed.Round <= 0 {
		return goal.GoalMessageSource{}, false
	}
	return parsed, true
}

// goalRoundMessage builds one admitted continuation message.
func goalRoundMessage(view goal.GoalView, round int64, content []llm.ContentBlock) llm.Message {
	source := goal.GoalMessageSource{Kind: goal.SourceKind, GoalID: view.ID, Revision: view.Revision, Round: round}
	raw, err := json.Marshal(source)
	if err != nil {
		raw = []byte(`{"kind":"goal"}`)
	}
	return llm.CreateUserMessage(content, llm.MessageSource{Kind: goal.SourceKind, Raw: raw})
}

// modelInitiated reports whether a goal mutation arrived inside a tool
// execution for this Agent, i.e. the model itself called `update_goal`. Go has
// no AsyncLocalStorage, so this is the observable proxy for DSH
// `agents.currentInitiator() === agent`.
func (d *driver) modelInitiated(a agent.Agent) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.toolDepth[a] > 0
}

// listen registers every event listener this driver needs.
func (d *driver) listen() error {
	if _, err := tools.OnExecute(d.ctx, func(c context.Context, exec *tools.ToolExecution,
		next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec != nil && exec.Agent != nil {
			d.mu.Lock()
			d.toolDepth[exec.Agent]++
			d.mu.Unlock()
			defer func() {
				d.mu.Lock()
				d.toolDepth[exec.Agent]--
				if d.toolDepth[exec.Agent] <= 0 {
					delete(d.toolDepth, exec.Agent)
				}
				d.mu.Unlock()
			}()
		}
		return next()
	}); err != nil {
		return err
	}
	if _, err := agent.OnError(d.ctx, func(payload agent.ErrorPayload) error {
		if payload.Agent != nil {
			d.disarm(d.stateFor(payload.Agent))
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnDisposed(d.ctx, func(payload agent.DisposedPayload) error {
		if payload.Agent != nil {
			d.mu.Lock()
			delete(d.states, payload.Agent)
			delete(d.toolDepth, payload.Agent)
			d.mu.Unlock()
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnCreated(d.ctx, func(_ context.Context, payload agent.CreatedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		state := d.stateFor(payload.Agent)
		d.mu.Lock()
		state.attempt = nil
		state.competingQueued = false
		state.needsCheckpoint = false
		d.mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnStatus(d.ctx, func(payload agent.StatusPayload) error {
		if payload.Agent == nil || payload.Status != agent.StatusIdle {
			return nil
		}
		d.onIdle(d.stateFor(payload.Agent))
		return nil
	}); err != nil {
		return err
	}
	if _, err := goal.OnGoalChanged(d.ctx, func(payload goal.GoalChangedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		state := d.stateFor(payload.Agent)
		d.mu.Lock()
		state.needsCheckpoint = true
		d.mu.Unlock()
		// A host-initiated pause stops goal execution: abort the live turn so
		// the model cannot keep acting or resume in the same turn. A
		// model-initiated pause (update_goal inside its own turn) finishes
		// normally.
		if payload.Change.Operation == goal.OpPause && payload.Agent.Status() == agent.StatusRunning &&
			!d.modelInitiated(payload.Agent) {
			_ = payload.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, &agent.CancelOptions{KeepInbox: true})
		}
		d.requestDrive(state)
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnInboxInserted(d.ctx, func(payload agent.InboxInsertedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		if !pendingContains(payload.Agent.Inbox().NextTurn(), payload.Message.ID) {
			return nil
		}
		state := d.stateFor(payload.Agent)
		d.mu.Lock()
		attempt := state.attempt
		if attempt != nil && sameQueued(payload.Message.Content, mustGoalSource(payload.Message.Source), attempt) {
			d.mu.Unlock()
			return nil
		}
		state.competingQueued = true
		if attempt != nil && attempt.phase == phaseQueued {
			attempt.stale = true
		}
		d.mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnInboxClaimed(d.ctx, func(payload agent.InboxClaimedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		state := d.stateFor(payload.Agent)
		d.mu.Lock()
		if attempt := state.attempt; attempt != nil &&
			sameQueued(payload.Message.Content, mustGoalSource(payload.Message.Source), attempt) {
			attempt.phase = phaseClaimed
		}
		d.mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnInboxDiscarded(d.ctx, func(payload agent.InboxDiscardedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		state := d.stateFor(payload.Agent)
		d.mu.Lock()
		if attempt := state.attempt; attempt != nil &&
			sameQueued(payload.Message.Content, mustGoalSource(payload.Message.Source), attempt) {
			attempt.cancelled = true
		}
		d.mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(d.ctx, func(s *session.Session, event session.SessionEvent) {
		live, ok := d.agents.Get(s.ID())
		if !ok || live == nil || live.Session() != s {
			return
		}
		state := d.stateFor(live)
		switch event.Type {
		case session.EventUserMessage:
			data, err := session.DecodeData[llm.Message](event)
			if err != nil {
				return
			}
			d.mu.Lock()
			if attempt := state.attempt; attempt != nil && data.ID == attempt.messageID {
				attempt.phase = phaseAdmitted
			}
			d.mu.Unlock()
			return
		case session.EventTurnEnd:
			data, err := session.DecodeData[session.TurnEndData](event)
			if err != nil {
				return
			}
			if data.Reason.Kind == session.TurnEndMaxTokens {
				d.disarm(state)
				return
			}
			if data.Reason.Kind != session.TurnEndAborted {
				return
			}
			// Agent disposal aborts the round without a pause decision, so
			// continuation is only disarmed and the durable phase stays
			// active, as on driver unload.
			if data.Reason.Reason != nil && data.Reason.Reason.Kind == "disposed" {
				d.disarm(state)
				return
			}
			d.mu.Lock()
			attempt := state.attempt
			if attempt != nil && (attempt.phase == phaseClaimed || attempt.phase == phaseAdmitted) {
				attempt.cancelled = true
				d.mu.Unlock()
				return
			}
			d.mu.Unlock()
			d.disarm(state)
			return
		}
	}); err != nil {
		return err
	}
	_, err := agent.OnPreStep(d.ctx, d.preStep)
	return err
}

// mustGoalSource reads a source without allocating; a non-goal source yields a
// zero value whose Round is 0, which never matches a reservation.
func mustGoalSource(source llm.MessageSource) goal.GoalMessageSource {
	parsed, _ := goalSource(source)
	return parsed
}

// onIdle settles a reservation that reached idle and requests the next drive.
func (d *driver) onIdle(state *driverState) {
	d.mu.Lock()
	state.competingQueued = false
	attempt := state.attempt
	phase, cancelled := "", false
	if attempt != nil {
		// Snapshot the mutable reservation fields while the lock is held: the
		// inbox hooks, `dropAttempt`, and unload all mutate them under `d.mu`.
		phase, cancelled = attempt.phase, attempt.cancelled
	}
	d.mu.Unlock()
	view := d.currentGoal(state)
	// Fence the pause to the exact dropped attempt's ref. A resume bumps the
	// revision, so a host pause followed by an immediate resume (before the
	// aborted turn converges to idle) must not re-pause the resumed goal.
	pause := attempt != nil && (phase == phaseQueued || phase == phaseClaimed || cancelled) &&
		drivable(view) && attempt.goalID == view.ID && attempt.revision == view.Revision
	// A reservation still queued when the agent reaches idle cannot run:
	// withdraw it so human input queued behind it is not stranded.
	if pause || (attempt != nil && phase == phaseQueued) {
		d.mu.Lock()
		state.attempt = nil
		d.mu.Unlock()
		removeErr := error(nil)
		if phase == phaseQueued {
			if _, err := state.agent.Inbox().Remove(attempt.messageID); err != nil {
				removeErr = err
			}
		}
		if pause {
			if _, err := d.goals.Pause(state.agent, goal.GoalRef{ID: view.ID, Revision: view.Revision}); err != nil && removeErr == nil {
				removeErr = err
			}
		}
		if removeErr != nil {
			d.warn("goal-round-driver: could not settle cancelled goal round for agent %q: %v", state.agent.ID(), removeErr)
			d.disarm(state)
		}
	}
	d.requestDrive(state)
}

// preStep fences one proposed step against the reserved round.
func (d *driver) preStep(c context.Context, payload agent.PreStepPayload,
	next func() (agent.PreStepDecision, error)) (agent.PreStepDecision, error) {
	if payload.Agent == nil {
		return next()
	}
	var submitted *llm.Message
	var source goal.GoalMessageSource
	for index := range payload.Messages {
		if parsed, ok := goalSource(payload.Messages[index].Source); ok {
			submitted = &payload.Messages[index]
			source = parsed
			break
		}
	}
	if submitted == nil {
		return next()
	}
	state := d.stateFor(payload.Agent)
	valid := false
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				d.warn("goal-round-driver: pre-step check failed for agent %q: %v", payload.Agent.ID(), recovered)
				d.disarm(state)
			}
		}()
		valid = d.validReservation(state, submitted.Content, source)
	}()
	if !valid {
		d.dropAttempt(state, source, payload.Messages, submitted.ID)
		return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
	}
	decision, err := next()
	if err != nil {
		if c != nil && c.Err() != nil {
			return decision, err
		}
		// A throwing downstream hook drops the whole step proposal. Clear the
		// reservation before the balanced no-step turn returns to idle so the
		// next drive pass can reschedule the round.
		d.mu.Lock()
		state.attempt = nil
		d.mu.Unlock()
		d.requestDrive(state)
		return decision, err
	}
	if c != nil && c.Err() != nil {
		if decision.Kind == agent.DecisionEnter {
			restoreOtherClaimed(payload.Agent, decision.Messages, submitted.ID)
		}
		return decision, nil
	}
	if decision.Kind == agent.DecisionReject {
		d.mu.Lock()
		state.attempt = nil
		d.mu.Unlock()
		view := d.currentGoal(state)
		if view != nil && view.ID == source.GoalID && view.Revision == source.Revision &&
			view.Phase == goal.PhaseActive && view.Activation == goal.Armed {
			d.block(payload.Agent, *view, goal.GoalBlockReason{
				Code:    "prompt-rejected",
				Message: "Goal round was rejected before entering its step.",
			})
		}
		return decision, nil
	}
	valid = false
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				d.warn("goal-round-driver: post-decision check failed for agent %q: %v", payload.Agent.ID(), recovered)
				d.disarm(state)
			}
		}()
		valid = d.validReservation(state, submitted.Content, source)
	}()
	if !valid {
		d.mu.Lock()
		state.attempt = nil
		d.mu.Unlock()
		restoreOtherClaimed(payload.Agent, decision.Messages, submitted.ID)
		d.requestDrive(state)
		return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
	}
	decision.StartsRequestSeries = true
	return decision, nil
}

// dropAttempt withdraws the reservation and restores other claimed context.
func (d *driver) dropAttempt(state *driverState, source goal.GoalMessageSource, messages []llm.Message, messageID llm.MessageID) {
	d.mu.Lock()
	if attempt := state.attempt; attempt != nil && sameRound(source, attempt.roundIdentity) {
		attempt.stale = true
		state.attempt = nil
	}
	d.mu.Unlock()
	restoreOtherClaimed(state.agent, messages, messageID)
	d.requestDrive(state)
}

// close disarms every driver, cancels live attempts, and waits for scheduling
// tasks to settle.
func (d *driver) close() {
	d.closeOnce.Do(func() {
		close(d.unloading)
		d.mu.Lock()
		d.stopping = true
		states := make([]*driverState, 0, len(d.states))
		for _, state := range d.states {
			state.stopping = true
			states = append(states, state)
		}
		d.mu.Unlock()
		for _, state := range states {
			d.disarm(state)
			d.mu.Lock()
			attempt := state.attempt
			if attempt != nil {
				attempt.stale = true
			}
			d.mu.Unlock()
			if attempt != nil && state.agent.Status() == agent.StatusRunning {
				_ = state.agent.Cancel(session.AgentCancelCause{Kind: "parent"}, nil)
				_ = state.agent.WhenIdle(context.Background())
			}
		}
		d.wg.Wait()
		d.mu.Lock()
		d.states = map[agent.Agent]*driverState{}
		d.mu.Unlock()
	})
}
