// Port of DSH packages/goal/goal/tests/goal.spec.ts and
// tests/projection.spec.ts (selected cases), plus an e2e over the real
// Gateway.

package goal

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

type world struct {
	ctx      cordis.Context
	goals    *GoalService
	agent    *agenttest.Stub
	session  *session.Session
	sessions *session.SessionStore
	fiber    *cordis.Fiber
}

func harness(t *testing.T, config map[string]any) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	must(ctx.Plugin(session.Plugin{}, nil))
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	must(ctx.Plugin(&coreagent.Plugin{}, nil))
	var value cordis.Value
	if config != nil {
		value = config
	}
	w := &world{ctx: ctx, fiber: must(ctx.Plugin(&Plugin{}, value))}
	if w.fiber.State() != cordis.Active {
		t.Fatal(w.fiber.Error())
	}
	w.goals, _ = ctx.Get(Key)
	w.sessions, _ = ctx.Get(session.Key)
	w.session = must(w.sessions.Create(ctx, "goal-test", nil))
	w.agent = agenttest.WithSession(ctx, w.session)
	agents, _ := ctx.Get(coreagent.Key)
	must(agents.Register(ctx, w.agent))
	return w
}

func code(err error) string { c, _ := dsherror.CodeOf(err); return c }

func expectCode(t *testing.T, err error, want string) {
	t.Helper()
	if code(err) != want {
		t.Fatalf("want %s, got %v", want, err)
	}
	var goalError *GoalError
	if !errors.As(err, &goalError) || goalError.Name != "GoalError" {
		t.Fatalf("not a GoalError: %#v", err)
	}
}

func goalEvents(s *session.Session) []session.SessionEvent {
	var out []session.SessionEvent
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type == EventGoalChange {
			out = append(out, event)
		}
	}
	return out
}

func appendRound(t *testing.T, s *session.Session, ref GoalRef, round int64, turn int) {
	t.Helper()
	source := must(json.Marshal(GoalMessageSource{Kind: SourceKind, GoalID: ref.ID, Revision: ref.Revision, Round: round}))
	must(s.Append(session.EventTurnStart, session.TurnStartData{Turn: turn}, nil))
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("round")}, llm.MessageSource{Kind: SourceKind, Raw: source})
	must(s.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}))
	must(s.Append(session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil))
}

func TestCreateAppliesConfiguredDefaultAndWritesOneChange(t *testing.T) {
	w := harness(t, map[string]any{"defaultMaxGoalRounds": 17})
	w.goals.Now = func() int64 { return 1_700_000_000_000 }
	var seen []string
	must(OnGoalChanged(w.ctx, func(payload GoalChangedPayload) error {
		seen = append(seen, payload.Change.Operation)
		return nil
	}))
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "  finish the feature  "}))
	if goal.Objective != "finish the feature" || goal.Phase != PhaseActive || goal.Revision != 1 || goal.MaxGoalRounds != 17 ||
		goal.RoundsStarted != 0 || goal.CreatedAt != 1_700_000_000_000 || goal.UpdatedAt != 1_700_000_000_000 || goal.Activation != Armed ||
		!strings.HasPrefix(goal.ID, "goal-") {
		t.Fatalf("%+v", goal)
	}
	if !reflect.DeepEqual(seen, []string{"create"}) {
		t.Fatal(seen)
	}
	events := w.session.SnapshotEvents(0, -1)
	if len(events) != 1 || events[0].Type != EventGoalChange {
		t.Fatal(events)
	}
	raw := string(must(sf.MarshalJS(events[0].Data)))
	want := `{"kind":"goal/change","version":1,"operation":"create","goal":{"id":"` + goal.ID + `","revision":1,"objective":"finish the feature","phase":"active","maxGoalRounds":17},"roundsStarted":0,"createdAt":1700000000000,"updatedAt":1700000000000}`
	if raw != want {
		t.Fatal(raw)
	}
	change := must(DecodeGoalChange(events[0].Data))
	if change.Operation != OpCreate || change.Goal.ID != goal.ID {
		t.Fatal(change)
	}
	folded := must(FoldGoal(events))
	if folded.Goal == nil || folded.Goal.ID != goal.ID || folded.RoundsStarted != 0 {
		t.Fatal(folded)
	}
}

func TestDefaultsAndCreateValidation(t *testing.T) {
	w := harness(t, nil)
	_, err := w.goals.Create(w.agent, CreateGoalRequest{Objective: "   "})
	expectCode(t, err, GOAL_INVALID_OBJECTIVE)
	zero := int64(0)
	_, err = w.goals.Create(w.agent, CreateGoalRequest{Objective: "x", MaxGoalRounds: &zero})
	expectCode(t, err, GOAL_INVALID_MAX_ROUNDS)
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "default"}))
	if goal.MaxGoalRounds != 256 {
		t.Fatal(goal)
	}
}

func TestRejectsInvalidConfiguration(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	must(ctx.Plugin(session.Plugin{}, nil))
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	must(ctx.Plugin(&coreagent.Plugin{}, nil))
	fiber, err := ctx.Plugin(&Plugin{}, map[string]any{"defaultMaxGoalRounds": 1.5})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("accepted")
	}
}

func TestRequiresProjectionRegistry(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	must(ctx.Plugin(&Plugin{}, nil))
	if _, ok := ctx.Get(Key); ok {
		t.Fatal("goals activated without its injections")
	}
}

func TestRequiresTheExactLiveAgent(t *testing.T) {
	w := harness(t, nil)
	impostor := agenttest.WithSession(w.ctx, w.session)
	_, err := w.goals.Get(impostor)
	expectCode(t, err, GOAL_AGENT_NOT_LIVE)
	_, err = w.goals.Create(impostor, CreateGoalRequest{Objective: "x"})
	expectCode(t, err, GOAL_AGENT_NOT_LIVE)
}

func TestEditCompareAndSet(t *testing.T) {
	w := harness(t, nil)
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "edit me"}))
	objective := "  edited  "
	edited := must(w.goals.Edit(w.agent, goal.Ref(), EditGoalRequest{Objective: &objective}))
	if edited.Objective != "edited" || edited.Revision != 2 || edited.Activation != Armed {
		t.Fatal(edited)
	}
	_, err := w.goals.Edit(w.agent, goal.Ref(), EditGoalRequest{Objective: &objective})
	expectCode(t, err, GOAL_STALE_REVISION)
	if !strings.Contains(err.Error(), `stale goal ref "`+goal.ID+`" revision 1; current is "`+goal.ID+`" revision 2`) {
		t.Fatal(err)
	}
	_, err = w.goals.Edit(w.agent, edited.Ref(), EditGoalRequest{})
	expectCode(t, err, GOAL_INVALID_EDIT)
}

func TestLifecycleTransitions(t *testing.T) {
	w := harness(t, nil)
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "lifecycle"}))
	goal = must(w.goals.Pause(w.agent, goal.Ref()))
	if goal.Phase != PhasePaused || goal.Activation != Disarmed || goal.Revision != 2 {
		t.Fatal(goal)
	}
	goal = must(w.goals.Resume(w.agent, goal.Ref()))
	if goal.Phase != PhaseActive || goal.Activation != Armed || goal.Revision != 3 {
		t.Fatal(goal)
	}
	goal = must(w.goals.Block(w.agent, goal.Ref(), GoalBlockReason{Code: "needs-input", Message: "A choice is required."}))
	if goal.Phase != PhaseBlocked || *goal.BlockedReason != (GoalBlockReason{"needs-input", "A choice is required."}) || goal.Activation != Disarmed {
		t.Fatal(goal)
	}
	goal = must(w.goals.Resume(w.agent, goal.Ref()))
	goal = must(w.goals.Pause(w.agent, goal.Ref()))
	goal = must(w.goals.Complete(w.agent, goal.Ref()))
	if goal.Phase != PhaseComplete || goal.Activation != Disarmed {
		t.Fatal(goal)
	}
	_, err := w.goals.Resume(w.agent, goal.Ref())
	expectCode(t, err, GOAL_INVALID_TRANSITION)
	replacement := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "after"}))
	if replacement.ID == goal.ID || replacement.Revision != 1 {
		t.Fatal(replacement)
	}
}

func TestRejectsReplacementAndInvalidTransitions(t *testing.T) {
	w := harness(t, nil)
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "still active"}))
	_, err := w.goals.Create(w.agent, CreateGoalRequest{Objective: "replacement"})
	expectCode(t, err, GOAL_ALREADY_EXISTS)
	_, err = w.goals.Resume(w.agent, goal.Ref())
	expectCode(t, err, GOAL_INVALID_TRANSITION)
	paused := must(w.goals.Pause(w.agent, goal.Ref()))
	_, err = w.goals.Pause(w.agent, paused.Ref())
	expectCode(t, err, GOAL_INVALID_TRANSITION)
	if err.Error() != `cannot pause goal "`+goal.ID+`" from phase "paused"; expected active` {
		t.Fatal(err)
	}
	_, err = w.goals.Block(w.agent, paused.Ref(), GoalBlockReason{Code: "test-blocker", Message: "Blocked."})
	expectCode(t, err, GOAL_INVALID_TRANSITION)
}

func TestBlockerReasonsAndRoundCap(t *testing.T) {
	w := harness(t, nil)
	two := int64(2)
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "bounded", MaxGoalRounds: &two}))
	for _, reason := range []GoalBlockReason{{"Not Canonical", "invalid code"}, {"round-limit", "   "}, {"", "x"}} {
		_, err := w.goals.Block(w.agent, goal.Ref(), reason)
		expectCode(t, err, GOAL_INVALID_BLOCK_REASON)
	}
	appendRound(t, w.session, goal.Ref(), 1, 1)
	if view := must(w.goals.Get(w.agent)); view.RoundsStarted != 1 {
		t.Fatal(view)
	}
	appendRound(t, w.session, goal.Ref(), 2, 2)
	goal = must(w.goals.Block(w.agent, goal.Ref(), GoalBlockReason{"round-limit", "  Goal round limit reached.  "}))
	if goal.BlockedReason.Message != "Goal round limit reached." || goal.RoundsStarted != 2 || goal.Activation != Disarmed {
		t.Fatal(goal)
	}
	_, err := w.goals.Resume(w.agent, goal.Ref())
	expectCode(t, err, GOAL_INVALID_TRANSITION)
	three := int64(3)
	goal = must(w.goals.Edit(w.agent, goal.Ref(), EditGoalRequest{MaxGoalRounds: &three}))
	if goal.BlockedReason == nil || goal.BlockedReason.Code != "round-limit" {
		t.Fatal(goal)
	}
	goal = must(w.goals.Resume(w.agent, goal.Ref()))
	if goal.Phase != PhaseActive || goal.MaxGoalRounds != 3 || goal.Activation != Armed || goal.BlockedReason != nil {
		t.Fatal(goal)
	}
	appendRound(t, w.session, goal.Ref(), 3, 3)
	goal = must(w.goals.Block(w.agent, goal.Ref(), GoalBlockReason{"round-limit", "Goal round limit reached."}))
	if must(w.goals.Complete(w.agent, goal.Ref())).Phase != PhaseComplete {
		t.Fatal("complete")
	}
	if _, err := FoldGoal(w.session.SnapshotEvents(0, -1)); err != nil {
		t.Fatal(err)
	}
}

func TestClearTombstoneAndMonotonicTime(t *testing.T) {
	w := harness(t, nil)
	now := int64(100)
	w.goals.Now = func() int64 { return now }
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "temporary"}))
	now = 90
	goal = must(w.goals.Pause(w.agent, goal.Ref()))
	if goal.UpdatedAt != 100 {
		t.Fatal(goal)
	}
	now = 80
	tombstone := must(w.goals.Clear(w.agent, goal.Ref()))
	if tombstone != (GoalRef{ID: goal.ID, Revision: 3}) {
		t.Fatal(tombstone)
	}
	if view := must(w.goals.Get(w.agent)); view != nil {
		t.Fatal(view)
	}
	events := goalEvents(w.session)
	if raw := string(must(sf.MarshalJS(events[len(events)-1].Data))); raw != `{"kind":"goal/change","version":1,"operation":"clear","cleared":{"id":"`+goal.ID+`","revision":3},"clearedAt":100}` {
		t.Fatal(raw)
	}
	folded := must(FoldGoal(w.session.SnapshotEvents(0, -1)))
	if folded.Goal != nil || *folded.LastRef != tombstone {
		t.Fatal(folded)
	}
	_, err := w.goals.Clear(w.agent, goal.Ref())
	expectCode(t, err, GOAL_NOT_FOUND)
	if next := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "fresh"})); next.ID == goal.ID {
		t.Fatal(next)
	}
}

func TestActivationEdges(t *testing.T) {
	w := harness(t, nil)
	var mu sync.Mutex
	var seen []GoalActivationChanged
	must(OnActivationChanged(w.ctx, func(payload GoalActivationChanged) {
		mu.Lock()
		seen = append(seen, payload)
		mu.Unlock()
	}))
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "armed"}))
	view := must(w.goals.Disarm(w.agent))
	if view.Activation != Disarmed || view.Revision != goal.Revision || len(goalEvents(w.session)) != 1 {
		t.Fatal(view)
	}
	// An external goal change (another writer) disarms local activation.
	goal = must(w.goals.Resume(w.agent, goal.Ref()))
	external := GoalChangeMeta{Operation: OpPause, Goal: withPhase(goal.GoalSnapshot, PhasePaused), CreatedAt: goal.CreatedAt, UpdatedAt: goal.UpdatedAt}
	must(w.session.Append(EventGoalChange, external, nil))
	if view := must(w.goals.Get(w.agent)); view.Activation != Disarmed || view.Phase != PhasePaused {
		t.Fatal(view)
	}
	mu.Lock()
	defer mu.Unlock()
	var activations []string
	for _, change := range seen {
		activations = append(activations, change.Goal.Activation)
	}
	if !reflect.DeepEqual(activations, []string{"armed", "disarmed", "armed", "disarmed"}) {
		t.Fatal(activations)
	}
}

func TestProjectionRetainsReplayFailure(t *testing.T) {
	w := harness(t, nil)
	goal := must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "x"}))
	projections, _ := w.ctx.Get(sessionprojection.Key)
	before := string(must(json.Marshal(must(projections.Snapshot(w.session, sessionprojection.KeySelection(ProjectionKey))).Values[ProjectionKey])))
	// A round attributed to another goal is not an admitted round.
	appendRound(t, w.session, GoalRef{ID: "goal-other", Revision: 1}, 1, 1)
	_, err := w.goals.Get(w.agent)
	expectCode(t, err, GOAL_STATE_CORRUPT)
	if !strings.Contains(err.Error(), "goal replay failed at session event 2: goal round at session event 2 is not the next admitted round of the active goal") {
		t.Fatal(err)
	}
	after := string(must(json.Marshal(must(projections.Snapshot(w.session, sessionprojection.KeySelection(ProjectionKey))).Values[ProjectionKey])))
	if before != after || !strings.Contains(after, goal.ID) {
		t.Fatal(before, after)
	}
}

func TestStateSchemaRoundTrip(t *testing.T) {
	w := harness(t, nil)
	must(w.goals.Create(w.agent, CreateGoalRequest{Objective: "x"}))
	state := w.goals.projection.StateOf(w.session)
	raw := must(json.Marshal(state))
	decoded := must(decodeState(raw))
	if !reflect.DeepEqual(decoded, state) {
		t.Fatalf("%s", raw)
	}
	for _, bad := range []string{`{"current":null,"seenGoalIds":[],"failure":null,"x":1}`, `{"current":null,"seenGoalIds":["a","a"],"failure":null}`, `{"current":null,"seenGoalIds":[],"failure":""}`} {
		if _, err := decodeState(json.RawMessage(bad)); err == nil {
			t.Fatal(bad)
		}
	}
}

func change(t *testing.T, raw string) sf.Value {
	t.Helper()
	return must(sf.ParseJSON([]byte(raw)))
}

func TestDecodeGoalChangeRejectsMalformedChanges(t *testing.T) {
	if got := must(DecodeGoalChange(change(t, `{"kind":"other"}`))); got != nil {
		t.Fatal(got)
	}
	for raw, message := range map[string]string{
		`{"kind":"goal/change","version":2}`:                                                                           "unsupported goal change version 2",
		`{"kind":"goal/change","version":1,"operation":"rename"}`:                                                      "goal change operation is invalid",
		`{"kind":"goal/change","version":1,"operation":"clear","cleared":{"id":"g","revision":2},"clearedAt":1,"x":1}`: "goal clear change must have exactly cleared,clearedAt,kind,operation,version fields",
		`{"kind":"goal/change","version":1,"operation":"create","goal":{"id":"g","revision":1,"objective":" x","phase":"active","maxGoalRounds":1},"roundsStarted":0,"createdAt":0,"updatedAt":0}`: "goal change goal.objective must be non-empty and normalized",
		`{"kind":"goal/change","version":1,"operation":"create","goal":{"id":"g","revision":0,"objective":"x","phase":"active","maxGoalRounds":1},"roundsStarted":0,"createdAt":0,"updatedAt":0}`:  "goal change goal.revision must be a positive safe integer",
		`{"kind":"goal/change","version":1,"operation":"create","goal":{"id":"g","revision":1,"objective":"x","phase":"active","maxGoalRounds":1},"roundsStarted":0,"createdAt":5,"updatedAt":1}`:  "goal change updatedAt cannot precede createdAt",
		`{"kind":"goal/change","version":1,"operation":"block","goal":{"id":"g","revision":2,"objective":"x","phase":"blocked","maxGoalRounds":1},"roundsStarted":0,"createdAt":0,"updatedAt":0}`:  "goal change goal for phase blocked must have exactly blockedReason,id,maxGoalRounds,objective,phase,revision fields",
	} {
		if _, err := DecodeGoalChange(change(t, raw)); err == nil || err.Error() != message {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}

func TestFoldRejectsInvalidSequences(t *testing.T) {
	create := `{"kind":"goal/change","version":1,"operation":"create","goal":{"id":"g","revision":1,"objective":"x","phase":"active","maxGoalRounds":2},"roundsStarted":0,"createdAt":1,"updatedAt":1}`
	event := func(seq int, raw string) session.SessionEvent {
		return session.SessionEvent{Type: EventGoalChange, Seq: session.SessionSeq(seq), Data: change(t, raw)}
	}
	for _, tc := range []struct {
		events  []string
		message string
	}{
		{[]string{`{"kind":"goal/change","version":1,"operation":"pause","goal":{"id":"g","revision":2,"objective":"x","phase":"paused","maxGoalRounds":2},"roundsStarted":0,"createdAt":1,"updatedAt":1}`}, "goal pause requires a current goal"},
		{[]string{create, create}, "goal create requires a fresh active revision-one goal with zero rounds"},
		{[]string{create, `{"kind":"goal/change","version":1,"operation":"pause","goal":{"id":"g","revision":3,"objective":"x","phase":"paused","maxGoalRounds":2},"roundsStarted":0,"createdAt":1,"updatedAt":1}`}, "goal pause must advance the current goal by one revision"},
		{[]string{create, `{"kind":"goal/change","version":1,"operation":"pause","goal":{"id":"g","revision":2,"objective":"y","phase":"paused","maxGoalRounds":2},"roundsStarted":0,"createdAt":1,"updatedAt":1}`}, "goal pause cannot change objective or maxGoalRounds"},
		{[]string{create, `{"kind":"goal/change","version":1,"operation":"pause","goal":{"id":"g","revision":2,"objective":"x","phase":"paused","maxGoalRounds":2},"roundsStarted":1,"createdAt":1,"updatedAt":1}`}, "goal pause does not preserve the current counters and timestamps"},
		{[]string{create, `{"kind":"goal/change","version":1,"operation":"clear","cleared":{"id":"g","revision":2},"clearedAt":0}`}, "goal clear timestamp cannot precede the current goal update"},
	} {
		var events []session.SessionEvent
		for i, raw := range tc.events {
			events = append(events, event(i, raw))
		}
		if _, err := FoldGoal(events); err == nil || err.Error() != tc.message {
			t.Fatalf("%v: %v", tc.message, err)
		}
	}
}

type registerAgent struct{}

func (registerAgent) Name() string     { return "register-agent" }
func (registerAgent) Inject() []string { return []string{coreagent.ServiceName, session.ServiceName} }
func (registerAgent) Activate(ctx cordis.Context, _ cordis.Value) error {
	sessions, _ := ctx.Get(session.Key)
	s, err := sessions.Create(ctx, "session-1", nil)
	if err != nil {
		return err
	}
	agents, _ := ctx.Get(coreagent.Key)
	_, err = agents.Register(ctx, agenttest.WithSession(ctx, s))
	return err
}

func TestE2EGoalsNamespace(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &coreagent.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}},
		gatewaytest.Step{Plugin: registerAgent{}},
	)
	if _, body := h.Call(t, "goals/get", `{"agentId":"session-1"}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true}}` {
		t.Fatal(body)
	}
	_, body := h.Call(t, "goals/create", `{"agentId":"session-1","request":{"objective":"ship it","maxGoalRounds":3}}`)
	var created struct {
		Result struct {
			Value CreateGoalResult `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.Result.Value.Ref.Revision != 1 || !strings.HasPrefix(created.Result.Value.Ref.ID, "goal-") {
		t.Fatal(body)
	}
	ref := created.Result.Value.Ref
	refJSON := string(must(json.Marshal(ref)))
	if _, body := h.Call(t, "goals/get", `{"agentId":"session-1"}`); !strings.Contains(body, `"objective":"ship it","phase":"active","maxGoalRounds":3,"roundsStarted":0`) || !strings.Contains(body, `"activation":"armed"`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "goals/pause", `{"agentId":"session-1","ref":`+refJSON+`}`); !strings.Contains(body, `"phase":"paused"`) || !strings.Contains(body, `"revision":2`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "goals/resume", `{"agentId":"session-1","ref":`+refJSON+`}`); !strings.Contains(body, `"code":"gateway/internal","message":"stale goal ref`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "goals/edit", `{"agentId":"session-1","ref":{"id":"`+ref.ID+`","revision":2},"request":{"objective":"ship it now"}}`); !strings.Contains(body, `"objective":"ship it now"`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "goals/complete", `{"agentId":"session-1","ref":{"id":"`+ref.ID+`","revision":3}}`); !strings.Contains(body, `"phase":"complete"`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "goals/clear", `{"agentId":"session-1","ref":{"id":"`+ref.ID+`","revision":4}}`); body != gatewaytest.Value(`{"id":"`+ref.ID+`","revision":5}`) {
		t.Fatal(body)
	}
}
