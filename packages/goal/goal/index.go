// Port of DSH packages/goal/goal/src/index.ts.
//
// Same-session goal domain: event-sourced state, compare-and-set mutations,
// and process-local continuation activation.

package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.goals`), also the Remote
// namespace.
const ServiceName = "goals"

// Key is the typed handle of the `goals` service.
var Key = cordis.NewServiceKey[*GoalService](ServiceName)

// StateVersion is the `goal` projection's persisted-cache version.
const StateVersion = 6

const maxSafeInteger = 1<<53 - 1

// validateView is the wire payload schema of the `goal` projection (current
// goal or pre-create/cleared null).
func validateView(view any) error {
	projection, ok := view.(*GoalProjection)
	if view == nil || (ok && projection == nil) {
		return nil
	}
	if !ok {
		return fmt.Errorf("goal projection view has an unexpected type %T", view)
	}
	goal := projection.Goal
	if goal.ID == "" || goal.Revision < 1 || goal.Objective == "" || !phases[goal.Phase] || goal.MaxGoalRounds < 1 || projection.RoundsStarted < 0 {
		return errors.New("goal projection view is invalid")
	}
	return nil
}

// decodeState is the strict checkpoint state schema.
func decodeState(raw json.RawMessage) (*GoalProjectionState, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key := range fields {
		if key != "current" && key != "seenGoalIds" && key != "failure" {
			return nil, fmt.Errorf("goal projection state has an unrecognized key %q", key)
		}
	}
	for _, key := range []string{"current", "seenGoalIds", "failure"} {
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("goal projection state lacks %q", key)
		}
	}
	var state GoalProjectionState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	if state.SeenGoalIDs == nil {
		return nil, errors.New("goal projection state seenGoalIds must be an array")
	}
	seen := map[GoalID]bool{}
	for _, id := range state.SeenGoalIDs {
		if id == "" {
			return nil, errors.New("goal projection state seen goal ids must be non-empty")
		}
		if seen[id] {
			return nil, errors.New("seen goal ids must be unique")
		}
		seen[id] = true
	}
	if state.Failure != nil && *state.Failure == "" {
		return nil, errors.New("goal projection state failure must be non-empty")
	}
	if current := state.Current; current != nil {
		if err := validateView(current); err != nil {
			return nil, err
		}
		if !seen[current.Goal.ID] {
			return nil, errors.New("current goal id must be retained among seen goal ids")
		}
		if current.UpdatedAt < current.CreatedAt {
			return nil, errors.New("current goal update cannot precede its creation")
		}
		if current.RoundsStarted > current.Goal.MaxGoalRounds {
			return nil, errors.New("current goal rounds cannot exceed its configured limit")
		}
	}
	return &state, nil
}

// goalFoldState builds strict fold state from one checkpoint-safe state.
func goalFoldState(state *GoalProjectionState) *GoalFoldState {
	folded := EmptyGoalFoldState()
	for _, id := range state.SeenGoalIDs {
		folded.addSeen(id)
	}
	if current := state.Current; current != nil {
		goal := current.Goal
		folded.Goal = &goal
		folded.RoundsStarted = current.RoundsStarted
		folded.CreatedAt = int64Ptr(current.CreatedAt)
		folded.UpdatedAt = int64Ptr(current.UpdatedAt)
	}
	return folded
}

// goalProjectionState converts strict fold state into checkpoint-safe state.
func goalProjectionState(state *GoalFoldState) *GoalProjectionState {
	next := &GoalProjectionState{SeenGoalIDs: slices.Clone(state.seenOrder)}
	if next.SeenGoalIDs == nil {
		next.SeenGoalIDs = []GoalID{}
	}
	if state.Goal != nil {
		if state.CreatedAt == nil || state.UpdatedAt == nil {
			panic(errors.New("current goal fold lacks timestamps"))
		}
		next.Current = &GoalProjection{Goal: *state.Goal, RoundsStarted: state.RoundsStarted, CreatedAt: *state.CreatedAt, UpdatedAt: *state.UpdatedAt}
	}
	return next
}

// ApplyGoalProjection folds durable goal events through the strict replay
// rules without failing the projection registry's event drive: the first
// invalid owned event is retained in Failure.
func ApplyGoalProjection(state *GoalProjectionState, event session.SessionEvent) *GoalProjectionState {
	if state.Failure != nil {
		return state
	}
	if event.Type != EventGoalChange && (event.Type != session.EventUserMessage || !isGoalSourceMessage(event)) {
		return state
	}
	folded := goalFoldState(state)
	if err := ApplyGoalEvent(folded, event); err != nil {
		failure := fmt.Sprintf("goal replay failed at session event %d: %s", event.Seq, err.Error())
		next := *state
		next.Failure = &failure
		return &next
	}
	return goalProjectionState(folded)
}

// GoalProjectionDefinition is the strict host goal state with the cropped
// client value.
func GoalProjectionDefinition() sessionprojection.ProjectionDefinition[*GoalProjectionState] {
	return sessionprojection.ProjectionDefinition[*GoalProjectionState]{
		Key:         ProjectionKey,
		StateSchema: decodeState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *GoalProjectionState {
			return &GoalProjectionState{SeenGoalIDs: []GoalID{}}
		},
		Apply: ApplyGoalProjection,
		Wire: &sessionprojection.Wire[*GoalProjectionState]{
			ViewSchema: validateView,
			View: func(state *GoalProjectionState) any {
				if state.Current == nil {
					return nil
				}
				return state.Current
			},
		},
		StateVersion: StateVersion,
	}
}

// Config is the DSH `GoalService.Config` schema.
var Config = schemastery.Object(
	schemastery.Field("defaultMaxGoalRounds", schemastery.Number().Default(256)),
)

// Options is the decoded Config.
type Options struct {
	// DefaultMaxGoalRounds is the total rounds used when a create request
	// omits its own cap.
	DefaultMaxGoalRounds *float64 `json:"defaultMaxGoalRounds"`
}

// pendingActivation crosses the synchronous append boundary.
type pendingActivation struct {
	offset     session.SessionLogOffset
	activation GoalActivation
}

// runtimeState is the process-local activation state of one Session.
type runtimeState struct {
	activation GoalActivation
	pending    *pendingActivation
}

func resolveMaxGoalRounds(value float64) (int64, error) {
	if value != math.Trunc(value) || math.Abs(value) > maxSafeInteger || value < 1 {
		return 0, NewGoalError("maxGoalRounds must be a positive safe integer", GOAL_INVALID_MAX_ROUNDS)
	}
	return int64(value), nil
}

func resolveObjective(value string) (string, error) {
	if jsTrim(value) == "" {
		return "", NewGoalError("goal objective must be a non-empty string", GOAL_INVALID_OBJECTIVE)
	}
	return jsTrim(value), nil
}

func resolveBlockReason(reason GoalBlockReason) (GoalBlockReason, error) {
	if !kebabCode.MatchString(reason.Code) || jsTrim(reason.Message) == "" {
		return GoalBlockReason{}, NewGoalError("goal block reason requires a lower-kebab-case code and a non-empty message", GOAL_INVALID_BLOCK_REASON)
	}
	return GoalBlockReason{Code: reason.Code, Message: jsTrim(reason.Message)}, nil
}

// GoalService is the goal service (`ctx.goals`) backed exclusively by the
// owning session log.
type GoalService struct {
	ctx                  cordis.Context
	defaultMaxGoalRounds int64
	projection           *sessionprojection.ProjectionHandle[*GoalProjectionState]
	// Now is the wall clock (epoch ms); tests replace it.
	Now func() int64

	// op serializes mutations (DSH runs each synchronously on one thread).
	op       sync.Mutex
	mu       sync.Mutex
	runtimes map[*session.Session]*runtimeState
}

// Plugin is the Loader row `@deepseek-ai/dsh-goal`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject is DSH `static inject = ['agents', 'sessionProjections']`.
func (*Plugin) Inject() []string {
	return []string{coreagent.ServiceName, sessionprojection.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	rounds := 256.0
	if options.DefaultMaxGoalRounds != nil {
		rounds = *options.DefaultMaxGoalRounds
	}
	resolved, err := resolveMaxGoalRounds(rounds)
	if err != nil {
		return err
	}
	service := &GoalService{ctx: ctx, defaultMaxGoalRounds: resolved, runtimes: map[*session.Session]*runtimeState{},
		Now: func() int64 { return time.Now().UnixMilli() }}
	if service.projection, err = sessionprojection.Register(ctx, GoalProjectionDefinition()); err != nil {
		return err
	}
	if _, err := coreagent.OnCreated(ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
		service.setActivation(payload.Agent.Session(), Disarmed)
		return nil
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type != EventGoalChange {
			return
		}
		service.mu.Lock()
		runtime := service.runtimeLocked(s)
		activation := Disarmed
		if runtime.pending != nil && session.SessionSeq(runtime.pending.offset) == event.Seq {
			activation = runtime.pending.activation
		}
		service.mu.Unlock()
		service.setActivation(s, activation)
	}); err != nil {
		return err
	}
	if _, err := session.OnDisposed(ctx, func(s *session.Session) {
		service.mu.Lock()
		delete(service.runtimes, s)
		service.mu.Unlock()
	}); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, goalMethods...)
	return err
}

type agentArgs struct {
	Agent coreagent.Agent `remote:"agent,lookup"`
}

type refArgs struct {
	Agent coreagent.Agent `remote:"agent,lookup"`
	Ref   GoalRef         `remote:"ref"`
}

type editArgs struct {
	Agent   coreagent.Agent `remote:"agent,lookup"`
	Ref     GoalRef         `remote:"ref"`
	Request EditGoalRequest `remote:"request"`
}

type createArgs struct {
	Agent   coreagent.Agent   `remote:"agent,lookup"`
	Request CreateGoalRequest `remote:"request"`
}

// Get reads the current goal for one exact live agent; nil when no goal is
// current.
func (s *GoalService) Get(agent coreagent.Agent) (*GoalView, error) {
	if err := s.assertLive(agent); err != nil {
		return nil, err
	}
	state, err := s.state(agent.Session())
	if err != nil {
		return nil, err
	}
	return s.view(state, s.activation(agent.Session())), nil
}

// Disarm removes process-local continuation authority without changing
// durable goal phase or revision; nil when no goal is current.
func (s *GoalService) Disarm(agent coreagent.Agent) (*GoalView, error) {
	if err := s.assertLive(agent); err != nil {
		return nil, err
	}
	s.setActivation(agent.Session(), Disarmed)
	state, err := s.state(agent.Session())
	if err != nil {
		return nil, err
	}
	return s.view(state, s.activation(agent.Session())), nil
}

// Create creates and arms a goal. A completed goal may be replaced; every
// other current phase must be cleared or resumed instead.
func (s *GoalService) Create(agent coreagent.Agent, request CreateGoalRequest) (GoalView, error) {
	objective, err := resolveObjective(request.Objective)
	if err != nil {
		return GoalView{}, err
	}
	rounds := float64(s.defaultMaxGoalRounds)
	if request.MaxGoalRounds != nil {
		rounds = float64(*request.MaxGoalRounds)
	}
	maxRounds, err := resolveMaxGoalRounds(rounds)
	if err != nil {
		return GoalView{}, err
	}
	s.op.Lock()
	defer s.op.Unlock()
	state, err := s.prepareMutation(agent)
	if err != nil {
		return GoalView{}, err
	}
	if state != nil && state.Goal.Phase != PhaseComplete {
		return GoalView{}, NewGoalError(fmt.Sprintf(`goal "%s" already exists with phase "%s"`, state.Goal.ID, state.Goal.Phase), GOAL_ALREADY_EXISTS)
	}
	now := s.Now()
	goal := GoalSnapshot{ID: "goal-" + string(crypto.RandomUUID()), Revision: 1, Objective: objective, Phase: PhaseActive, MaxGoalRounds: maxRounds}
	return s.commitSnapshot(agent, OpCreate, goal, 0, now, now, Armed)
}

// Edit edits objective and/or round cap without changing phase.
func (s *GoalService) Edit(agent coreagent.Agent, ref GoalRef, request EditGoalRequest) (GoalView, error) {
	s.op.Lock()
	defer s.op.Unlock()
	state, err := s.prepareMutation(agent)
	if err != nil {
		return GoalView{}, err
	}
	current, err := s.expectCurrent(state, ref)
	if err != nil {
		return GoalView{}, err
	}
	if request.Objective == nil && request.MaxGoalRounds == nil {
		return GoalView{}, NewGoalError("goal edit requires objective and/or maxGoalRounds", GOAL_INVALID_EDIT)
	}
	goal := current.Goal
	goal.Revision++
	if request.Objective != nil {
		if goal.Objective, err = resolveObjective(*request.Objective); err != nil {
			return GoalView{}, err
		}
	}
	if request.MaxGoalRounds != nil {
		if goal.MaxGoalRounds, err = resolveMaxGoalRounds(float64(*request.MaxGoalRounds)); err != nil {
			return GoalView{}, err
		}
	}
	return s.commitCurrent(agent, current, OpEdit, goal, s.activation(agent.Session()))
}

// Pause pauses an active goal and disarms automatic continuation.
func (s *GoalService) Pause(agent coreagent.Agent, ref GoalRef) (GoalView, error) {
	return s.transition(agent, ref, OpPause, []GoalPhase{PhaseActive}, PhasePaused, Disarmed)
}

// Resume resumes and arms a stopped goal, or rearms an active goal after a
// session-start edge, while its round budget still has capacity.
func (s *GoalService) Resume(agent coreagent.Agent, ref GoalRef) (GoalView, error) {
	s.op.Lock()
	defer s.op.Unlock()
	state, err := s.prepareMutation(agent)
	if err != nil {
		return GoalView{}, err
	}
	current, err := s.expectCurrent(state, ref)
	if err != nil {
		return GoalView{}, err
	}
	goal := current.Goal
	resumable := []GoalPhase{PhaseActive, PhasePaused, PhaseBlocked}
	if !slices.Contains(resumable, goal.Phase) {
		return GoalView{}, transitionError(goal, OpResume, resumable)
	}
	if goal.Phase == PhaseActive && s.activation(agent.Session()) == Armed {
		return GoalView{}, NewGoalError(fmt.Sprintf(`goal "%s" is already active and armed`, goal.ID), GOAL_INVALID_TRANSITION)
	}
	if current.RoundsStarted >= goal.MaxGoalRounds {
		return GoalView{}, NewGoalError(fmt.Sprintf(`goal "%s" exhausted %d goal rounds; increase maxGoalRounds before resuming`, goal.ID, goal.MaxGoalRounds), GOAL_INVALID_TRANSITION)
	}
	return s.commitCurrent(agent, current, OpResume, withPhase(goal, PhaseActive), Armed)
}

// Complete marks a current non-complete goal complete and disarms it.
func (s *GoalService) Complete(agent coreagent.Agent, ref GoalRef) (GoalView, error) {
	return s.transition(agent, ref, OpComplete, []GoalPhase{PhaseActive, PhasePaused, PhaseBlocked}, PhaseComplete, Disarmed)
}

// Block marks an active goal blocked and disarms it.
func (s *GoalService) Block(agent coreagent.Agent, ref GoalRef, reason GoalBlockReason) (GoalView, error) {
	s.op.Lock()
	defer s.op.Unlock()
	state, err := s.prepareMutation(agent)
	if err != nil {
		return GoalView{}, err
	}
	current, err := s.expectCurrent(state, ref)
	if err != nil {
		return GoalView{}, err
	}
	if current.Goal.Phase != PhaseActive {
		return GoalView{}, transitionError(current.Goal, OpBlock, []GoalPhase{PhaseActive})
	}
	resolved, err := resolveBlockReason(reason)
	if err != nil {
		return GoalView{}, err
	}
	goal := withPhase(current.Goal, PhaseBlocked)
	goal.BlockedReason = &resolved
	return s.commitCurrent(agent, current, OpBlock, goal, Disarmed)
}

// Clear clears the current goal while retaining a durable tombstone and
// history; returns the tombstone ref one past the cleared snapshot.
func (s *GoalService) Clear(agent coreagent.Agent, ref GoalRef) (GoalRef, error) {
	s.op.Lock()
	defer s.op.Unlock()
	state, err := s.prepareMutation(agent)
	if err != nil {
		return GoalRef{}, err
	}
	current, err := s.expectCurrent(state, ref)
	if err != nil {
		return GoalRef{}, err
	}
	tombstone := GoalRef{ID: current.Goal.ID, Revision: current.Goal.Revision + 1}
	change := &GoalChangeMeta{Operation: OpClear, Cleared: tombstone, ClearedAt: s.nextMutationTime(current)}
	if err := s.commit(agent, change, Disarmed); err != nil {
		return GoalRef{}, err
	}
	return tombstone, nil
}

func (s *GoalService) prepareMutation(agent coreagent.Agent) (*GoalProjection, error) {
	if err := s.assertLive(agent); err != nil {
		return nil, err
	}
	return s.state(agent.Session())
}

func (s *GoalService) expectCurrent(state *GoalProjection, ref GoalRef) (*GoalProjection, error) {
	if state == nil {
		return nil, NewGoalError("no current goal", GOAL_NOT_FOUND)
	}
	if ref.ID != state.Goal.ID || ref.Revision != state.Goal.Revision {
		return nil, NewGoalError(fmt.Sprintf(`stale goal ref "%s" revision %d; current is "%s" revision %d`, ref.ID, ref.Revision, state.Goal.ID, state.Goal.Revision), GOAL_STALE_REVISION)
	}
	return state, nil
}

// assertLive enforces exact live-agent identity rather than trusting a
// matching id.
func (s *GoalService) assertLive(agent coreagent.Agent) error {
	agents, ok := s.ctx.Get(coreagent.Key)
	if ok {
		if live, found := agents.Get(agent.ID()); found && live == agent {
			return nil
		}
	}
	return NewGoalError(fmt.Sprintf(`agent "%s" is not live in this registry`, agent.ID()), GOAL_AGENT_NOT_LIVE)
}

func (s *GoalService) state(sess *session.Session) (*GoalProjection, error) {
	state := s.projection.StateOf(sess)
	if state == nil {
		return nil, nil
	}
	if state.Failure != nil {
		return nil, NewGoalError(*state.Failure, GOAL_STATE_CORRUPT)
	}
	return state.Current, nil
}

// runtimeLocked returns the process-local state, initially disarmed; s.mu
// must be held.
func (s *GoalService) runtimeLocked(sess *session.Session) *runtimeState {
	runtime := s.runtimes[sess]
	if runtime == nil {
		runtime = &runtimeState{activation: Disarmed}
		s.runtimes[sess] = runtime
	}
	return runtime
}

func (s *GoalService) activation(sess *session.Session) GoalActivation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runtimeLocked(sess).activation
}

// setActivation publishes one process-local activation edge when it
// actually changes.
func (s *GoalService) setActivation(sess *session.Session, activation GoalActivation) {
	s.mu.Lock()
	runtime := s.runtimeLocked(sess)
	if runtime.activation == activation {
		s.mu.Unlock()
		return
	}
	runtime.activation = activation
	s.mu.Unlock()
	state := s.projection.StateOf(sess)
	if state == nil || state.Failure != nil {
		return
	}
	payload := GoalActivationChanged{SessionID: sess.ID()}
	if view := s.view(state.Current, activation); view != nil {
		payload.Goal = &GoalActivationRef{ID: view.ID, Revision: view.Revision, Activation: view.Activation}
	}
	s.ctx.Emit(EventActivationChanged, payload)
}

func withPhase(current GoalSnapshot, phase GoalPhase) GoalSnapshot {
	return GoalSnapshot{ID: current.ID, Revision: current.Revision + 1, Objective: current.Objective, Phase: phase, MaxGoalRounds: current.MaxGoalRounds}
}

func (s *GoalService) transition(agent coreagent.Agent, ref GoalRef, operation GoalOperation, allowed []GoalPhase, phase GoalPhase, activation GoalActivation) (GoalView, error) {
	s.op.Lock()
	defer s.op.Unlock()
	state, err := s.prepareMutation(agent)
	if err != nil {
		return GoalView{}, err
	}
	current, err := s.expectCurrent(state, ref)
	if err != nil {
		return GoalView{}, err
	}
	if !slices.Contains(allowed, current.Goal.Phase) {
		return GoalView{}, transitionError(current.Goal, operation, allowed)
	}
	return s.commitCurrent(agent, current, operation, withPhase(current.Goal, phase), activation)
}

func transitionError(current GoalSnapshot, operation GoalOperation, allowed []GoalPhase) *GoalError {
	return NewGoalError(fmt.Sprintf(`cannot %s goal "%s" from phase "%s"; expected %s`, operation, current.ID, current.Phase, strings.Join(allowed, " or ")), GOAL_INVALID_TRANSITION)
}

func (s *GoalService) commitCurrent(agent coreagent.Agent, state *GoalProjection, operation GoalOperation, goal GoalSnapshot, activation GoalActivation) (GoalView, error) {
	return s.commitSnapshot(agent, operation, goal, state.RoundsStarted, state.CreatedAt, s.nextMutationTime(state), activation)
}

// nextMutationTime clamps a current goal's next timestamp across backward
// wall-clock movement.
func (s *GoalService) nextMutationTime(state *GoalProjection) int64 {
	return max(s.Now(), state.UpdatedAt)
}

func (s *GoalService) commitSnapshot(agent coreagent.Agent, operation GoalOperation, goal GoalSnapshot, roundsStarted, createdAt, updatedAt int64, activation GoalActivation) (GoalView, error) {
	change := &GoalChangeMeta{Operation: operation, Goal: goal, RoundsStarted: roundsStarted, CreatedAt: createdAt, UpdatedAt: updatedAt}
	if err := s.commit(agent, change, activation); err != nil {
		return GoalView{}, err
	}
	return GoalView{GoalSnapshot: goal, RoundsStarted: roundsStarted, CreatedAt: createdAt, UpdatedAt: updatedAt, Activation: s.activation(agent.Session())}, nil
}

// commit commits one mutation into the goal log and live event stream.
func (s *GoalService) commit(agent coreagent.Agent, change *GoalChangeMeta, activation GoalActivation) error {
	ref := GoalChangeRef(change)
	sess := agent.Session()
	s.mu.Lock()
	runtime := s.runtimeLocked(sess)
	runtime.pending = &pendingActivation{offset: sess.Seq(), activation: activation}
	s.mu.Unlock()
	event, err := sess.Append(EventGoalChange, change, nil)
	s.mu.Lock()
	if err == nil && session.SessionSeq(runtime.pending.offset) == event.Seq {
		runtime.activation = activation
	}
	runtime.pending = nil
	s.mu.Unlock()
	if err != nil {
		return err
	}
	state, err := s.state(sess)
	if err != nil {
		return err
	}
	notification := GoalChanged{Operation: change.Operation, Ref: ref, Goal: s.view(state, s.activation(sess))}
	coreagent.AgentEvents(s.ctx, agent, nil).Emit(EventGoalChanged, GoalChangedPayload{Change: notification})
	return nil
}

// view builds a detached current view; nil without a current goal.
func (s *GoalService) view(state *GoalProjection, activation GoalActivation) *GoalView {
	if state == nil {
		return nil
	}
	return &GoalView{GoalSnapshot: state.Goal, RoundsStarted: state.RoundsStarted, CreatedAt: state.CreatedAt, UpdatedAt: state.UpdatedAt, Activation: activation}
}

// goalOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func goalOf(inv *gateway.Invocation) *GoalService {
	return gateway.MustReceiver[*GoalService](inv)
}

// goalService is the option every method here carries: the Cordis key checked
// (and resolved) at call time.
var goalService = gateway.WithService(ServiceName)

// goalMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var goalMethods = []gateway.Method{
	gateway.Unary(ServiceName, "get", func(inv *gateway.Invocation, a agentArgs) (any, error) {
		view, err := goalOf(inv).Get(a.Agent)
		if err != nil || view == nil {
			return nil, err
		}
		return view, nil
	}, goalService),
	gateway.Unary(ServiceName, "edit", func(inv *gateway.Invocation, a editArgs) (GoalView, error) {
		return goalOf(inv).Edit(a.Agent, a.Ref, a.Request)
	}, goalService),
	gateway.Unary(ServiceName, "pause", func(inv *gateway.Invocation, a refArgs) (GoalView, error) {
		return goalOf(inv).Pause(a.Agent, a.Ref)
	}, goalService),
	gateway.Unary(ServiceName, "resume", func(inv *gateway.Invocation, a refArgs) (GoalView, error) {
		return goalOf(inv).Resume(a.Agent, a.Ref)
	}, goalService),
	gateway.Unary(ServiceName, "complete", func(inv *gateway.Invocation, a refArgs) (GoalView, error) {
		return goalOf(inv).Complete(a.Agent, a.Ref)
	}, goalService),
	gateway.Unary(ServiceName, "clear", func(inv *gateway.Invocation, a refArgs) (GoalRef, error) {
		return goalOf(inv).Clear(a.Agent, a.Ref)
	}, goalService),
	gateway.Unary(ServiceName, "create", func(inv *gateway.Invocation, a createArgs) (CreateGoalResult, error) {
		view, err := goalOf(inv).Create(a.Agent, a.Request)
		if err != nil {
			return CreateGoalResult{}, err
		}
		return CreateGoalResult{Ref: view.Ref()}, nil
	}, goalService),
}

func init() { gateway.Declare(PackageName, goalMethods...) }
