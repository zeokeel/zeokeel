// Port of DSH packages/goal/tool-goal/tests/tool-goal.spec.ts.

package toolgoal

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

type world struct {
	ctx      cordis.Context
	agents   *coreagent.AgentRegistry
	goals    *goal.GoalService
	tools    *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
	sessions *session.SessionStore
	fiber    *cordis.Fiber
	root     *agenttest.Stub
}

// base mounts every service the tool row injects.
func base(t *testing.T) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &coreagent.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	mount(t, ctx, &goal.Plugin{}, nil)
	w := &world{ctx: ctx}
	w.agents, _ = cordis.Get(ctx, coreagent.Key)
	w.goals, _ = cordis.Get(ctx, goal.Key)
	w.tools, _ = cordis.Get(ctx, tools.Key)
	w.prompt, _ = cordis.Get(ctx, systemprompt.Key)
	w.sessions, _ = cordis.Get(ctx, session.Key)
	return w
}

var rootCounter int

func harness(t *testing.T, config map[string]any) *world {
	t.Helper()
	w := base(t)
	var value cordis.Value
	if config != nil {
		value = config
	}
	w.fiber = mount(t, w.ctx, &Plugin{}, value)
	rootCounter++
	w.root = w.stub(t, fmt.Sprintf("goal-tool-root-%d", rootCounter), "")
	must(w.agents.Register(w.ctx, w.root))
	return w
}

// stub is a running registry-compatible agent over a fresh store session.
func (w *world) stub(t *testing.T, id string, origin session.SessionOrigin) *agenttest.Stub {
	t.Helper()
	var options *session.CreateSessionOptions
	if origin != "" {
		options = &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Origin: origin}}
	}
	agent := agenttest.WithSession(w.ctx, must(w.sessions.Create(w.ctx, session.SessionID(id), options)))
	agent.SetStatus(coreagent.StatusRunning)
	return agent
}

func source(kind string) llm.MessageSource {
	if kind == llm.SourceUser {
		return llm.MessageSource{Kind: llm.SourceUser}
	}
	return llm.MessageSource{Kind: kind, Raw: json.RawMessage(`{"kind":"` + kind + `"}`)}
}

func goalSource(ref goal.GoalRef, round int64) llm.MessageSource {
	raw := must(json.Marshal(goal.GoalMessageSource{Kind: goal.SourceKind, GoalID: ref.ID, Revision: ref.Revision, Round: round}))
	return llm.MessageSource{Kind: goal.SourceKind, Raw: raw}
}

// openTurn opens one message-triggered turn with its accepted input.
func openTurn(t *testing.T, s *session.Session, src llm.MessageSource) int {
	t.Helper()
	turn := 1
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type == session.EventTurnStart {
			turn++
		}
	}
	must(s.Append(session.EventTurnStart, session.TurnStartData{Turn: turn}, nil))
	appendUser(s, src)
	return turn
}

func appendUser(s *session.Session, src llm.MessageSource) {
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("prompt")}, src)
	must(s.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}))
}

func closeTurn(s *session.Session, turn int) {
	must(s.Append(session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil))
}

var callCounter int

// run executes one call through the real pipeline under signal.
func (w *world) run(t *testing.T, signal context.Context, name, args string, agent coreagent.Agent) tools.ToolExecutionResult {
	t.Helper()
	pipeline := must(tools.NewToolExecutionPipeline(w.ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return w.tools.Get(name, viewing)
		},
	}))
	callCounter++
	prepared := pipeline.Prepare(tools.ToolExecutionInput{
		CallID: llm.ToolCallID(fmt.Sprintf("call-%d", callCounter)), Name: name, Arguments: json.RawMessage(args), Agent: agent, Signal: signal,
	})
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

// execute runs one call under the driver initiator (default: agent).
func (w *world) execute(t *testing.T, name, args string, agent coreagent.Agent, initiator ...coreagent.Agent) tools.ToolExecutionResult {
	t.Helper()
	driver := agent
	if len(initiator) > 0 {
		driver = initiator[0]
	}
	if driver == nil {
		return w.run(t, context.Background(), name, args, agent)
	}
	var result tools.ToolExecutionResult
	if err := w.agents.WithInitiator(context.Background(), driver, func(c context.Context) error {
		result = w.run(t, c, name, args, agent)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return result
}

func code(result tools.ToolExecutionResult) string {
	if result.Error == nil || result.Error.Info == nil {
		return ""
	}
	return result.Error.Info.Code
}

func expectCode(t *testing.T, result tools.ToolExecutionResult, want string) {
	t.Helper()
	if !result.IsError || code(result) != want {
		t.Fatalf("want %s, got %+v (%+v)", want, result, result.Error)
	}
}

// resultJSON parses the compact JSON of a successful goal tool.
func resultJSON(t *testing.T, result tools.ToolExecutionResult) map[string]any {
	t.Helper()
	if result.IsError || len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("expected success: %+v %+v", result, result.Error)
	}
	if string(result.Value) != result.Content[0].Text {
		t.Fatalf("value %s != text %s", result.Value, result.Content[0].Text)
	}
	var parsed map[string]any
	must(0, json.Unmarshal([]byte(result.Content[0].Text), &parsed))
	return parsed
}

func resultGoal(t *testing.T, result tools.ToolExecutionResult) map[string]any {
	t.Helper()
	g, ok := resultJSON(t, result)["goal"].(map[string]any)
	if !ok {
		t.Fatal("expected returned goal")
	}
	return g
}

func expectFields(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	for key, value := range want {
		if fmt.Sprint(got[key]) != fmt.Sprint(value) {
			t.Fatalf("%s = %v, want %v (in %v)", key, got[key], value, got)
		}
	}
}

func update(ref goal.GoalRef, action string, extra string) string {
	return fmt.Sprintf(`{"goal_id":%q,"revision":%d,"action":%q%s}`, ref.ID, ref.Revision, action, extra)
}

func (w *world) section(t *testing.T) *systemprompt.AssembledSection {
	t.Helper()
	assembly := must(w.prompt.Assemble(context.Background(), nil))
	for i := range assembly.Sections {
		if assembly.Sections[i].Name == "tool:goal" {
			return &assembly.Sections[i]
		}
	}
	return nil
}

// --- registration and presentation ---

func TestRegistersThreeExclusiveToolsPlusGuidanceAndDisposesAll(t *testing.T) {
	w := harness(t, map[string]any{"blockedAfterConsecutiveRounds": 5})
	pipeline := must(tools.NewToolExecutionPipeline(w.ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return w.tools.Get(name, viewing)
		},
	}))
	for _, name := range []string{"create_goal", "get_goal", "update_goal"} {
		if definition, _ := w.tools.Get(name, nil); definition == nil || definition.Name != name {
			t.Fatal(name)
		}
		mode := pipeline.ExecutionMode(tools.ToolExecutionInput{Signal: context.Background(), CallID: llm.ToolCallID(name), Name: name, Arguments: json.RawMessage(`{}`)})
		if mode.Kind != tools.ModeExclusive {
			t.Fatal(name, mode)
		}
	}
	section := w.section(t)
	if section == nil || !strings.Contains(section.Text, "infer goal intent") || !strings.Contains(section.Text, "at least 5 consecutive goal rounds") {
		t.Fatalf("%+v", section)
	}
	must(0, w.fiber.Dispose())
	if definition, _ := w.tools.Get("get_goal", nil); definition != nil {
		t.Fatal("get_goal survived disposal")
	}
	if w.section(t) != nil {
		t.Fatal("section survived disposal")
	}
}

func presentJSON(t *testing.T, w *world, name, args string) string {
	t.Helper()
	definition := must(w.tools.Get(name, nil))
	view := definition.PresentCall(json.RawMessage(args))
	if view == nil {
		return "undefined"
	}
	return string(must(json.Marshal(view)))
}

func TestUsesArgsOnlyGenericRenderIntent(t *testing.T) {
	w := harness(t, nil)
	cases := []struct{ name, args, want string }{
		{"get_goal", `{}`, `{"card":"generic","title":"Read current goal","kind":"read"}`},
		{"create_goal", `{"objective":"ship"}`, `{"card":"generic","title":"Create goal","kind":"other","rawInput":"ship"}`},
		{"update_goal", `{"goal_id":"goal-1","revision":2,"action":"blocked","blocked_reason":"Waiting for a human choice."}`, `{"card":"generic","title":"Mark goal","kind":"other","rawInput":"Waiting for a human choice."}`},
		{"update_goal", `{"goal_id":"goal-1","revision":2,"action":"edit","objective":"ship","max_goal_rounds":0,"blocked_reason":""}`, `{"card":"generic","title":"Edit goal","kind":"other","rawInput":"ship"}`},
		{"update_goal", `{"goal_id":"goal-1","revision":2,"action":"edit","objective":"","max_goal_rounds":8,"blocked_reason":""}`, `{"card":"generic","title":"Edit goal","kind":"other","rawInput":8}`},
		{"update_goal", `{"goal_id":"goal-1","revision":2,"action":"resume","objective":"","max_goal_rounds":0,"blocked_reason":""}`, `{"card":"generic","title":"Resume goal","kind":"other","rawInput":"goal-1"}`},
		{"update_goal", `{"goal_id":"goal-1","revision":2,"action":"edit","objective":"","max_goal_rounds":0,"blocked_reason":"ignored reason"}`, `{"card":"generic","title":"Edit goal","kind":"other","rawInput":"goal-1"}`},
		{"update_goal", `{"goal_id":"goal-1","revision":2,"action":"blocked","blocked_reason":""}`, `{"card":"generic","title":"Mark goal","kind":"other","rawInput":"goal-1"}`},
		{"update_goal", `{"wrong":true}`, "undefined"},
	}
	for _, action := range []string{"pause", "resume", "complete"} {
		cases = append(cases, struct{ name, args, want string }{"update_goal",
			`{"goal_id":"goal-1","revision":2,"action":"` + action + `","objective":"ignored objective","max_goal_rounds":12,"blocked_reason":"ignored reason"}`,
			`{"card":"generic","title":"` + strings.ToUpper(action[:1]) + action[1:] + ` goal","kind":"other","rawInput":"goal-1"}`})
	}
	for _, c := range cases {
		if got := presentJSON(t, w, c.name, c.args); got != c.want {
			t.Fatalf("%s %s: %s", c.name, c.args, got)
		}
	}
}

func TestFailsInvalidDirectConfigBeforeRegisteringAnything(t *testing.T) {
	w := base(t)
	invalid := 1.5
	err := Apply(w.ctx, Config{BlockedAfterConsecutiveRounds: &invalid})
	if err == nil || err.Error() != "blockedAfterConsecutiveRounds must be a positive safe integer" {
		t.Fatal(err)
	}
	if definition, _ := w.tools.Get("get_goal", nil); definition != nil {
		t.Fatal("registered")
	}
}

func TestResolvesTheDirectApplyDefault(t *testing.T) {
	w := base(t)
	must(0, Apply(w.ctx, Config{}))
	if section := w.section(t); section == nil || !strings.Contains(section.Text, "at least 3 consecutive goal rounds") {
		t.Fatalf("%+v", section)
	}
}

// --- execution authority ---

func TestRootInfersCreateIntentFromItsHumanTurn(t *testing.T) {
	w := harness(t, nil)
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	result := w.execute(t, "create_goal", `{"objective":"Finish the feature","max_goal_rounds":9}`, w.root)
	expectFields(t, resultGoal(t, result), map[string]any{"objective": "Finish the feature", "revision": 1, "phase": "active", "maxGoalRounds": 9})
	if resultJSON(t, result)["activation"] != "armed" {
		t.Fatal(result)
	}
	if current := must(w.goals.Get(w.root)); current == nil || current.Objective != "Finish the feature" {
		t.Fatal(current)
	}
}

func TestRejectsAgentlessDriverlessNonHumanAndChildCreation(t *testing.T) {
	w := harness(t, nil)
	expectCode(t, w.execute(t, "get_goal", `{}`, nil), "GOAL_TOOL_AGENT_REQUIRED")

	openTurn(t, w.root.Session(), source(llm.SourceUser))
	expectCode(t, w.run(t, context.Background(), "get_goal", `{}`, w.root), "GOAL_TOOL_DRIVER_REQUIRED")
	closeTurn(w.root.Session(), 1)

	openTurn(t, w.root.Session(), source("test"))
	expectCode(t, w.execute(t, "create_goal", `{"objective":"forged"}`, w.root), "GOAL_TOOL_AUTHORITY_REQUIRED")
	closeTurn(w.root.Session(), 2)

	child := w.stub(t, "goal-tool-child", session.OriginSubagent)
	must(w.agents.Register(w.ctx, child))
	openTurn(t, child.Session(), source(llm.SourceUser))
	expectCode(t, w.execute(t, "create_goal", `{"objective":"child goal"}`, child), "GOAL_TOOL_AUTHORITY_REQUIRED")
}

func TestRejectsStaleAgentsAndAgentsOutsideRunning(t *testing.T) {
	w := harness(t, nil)
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	// A distinct agent object over root's exact session: same id, not the
	// live registered instance.
	stale := agenttest.WithSession(w.ctx, w.root.Session())
	stale.SetStatus(coreagent.StatusRunning)
	expectCode(t, w.execute(t, "get_goal", `{}`, stale, stale), "GOAL_TOOL_DRIVER_REQUIRED")

	w.root.SetStatus(coreagent.StatusIdle)
	expectCode(t, w.execute(t, "get_goal", `{}`, w.root), "GOAL_TOOL_DRIVER_REQUIRED")
}

func TestTreatsAForkResumedAsRuntimeRootAsDirectHuman(t *testing.T) {
	w := harness(t, nil)
	turn := openTurn(t, w.root.Session(), source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "resume the fork"}))
	closeTurn(w.root.Session(), turn)
	events := w.root.Session().SnapshotEvents(0, -1)
	inherited := session.SessionLogOffset(len(events))
	forkID := session.SessionID("goal-tool-resumed-fork")
	forkSession := must(session.NewSession(forkID, events, &session.SessionHeader{
		Version: session.SessionFormatVersion, ID: forkID, CreatedAt: 1, ParentSession: w.root.Session().ID(), IsSeeded: true,
	}, &inherited, nil))
	fork := agenttest.WithSession(w.ctx, forkSession)
	fork.SetStatus(coreagent.StatusRunning)
	must(w.agents.Register(w.ctx, fork))
	if current := must(w.goals.Get(fork)); current == nil || current.ID != created.ID || current.Activation != goal.Disarmed {
		t.Fatalf("%+v", current)
	}
	openTurn(t, forkSession, source(llm.SourceUser))
	resumed := w.execute(t, "update_goal", update(created.Ref(), "resume", ""), fork)
	expectFields(t, resultGoal(t, resumed), map[string]any{"id": created.ID, "revision": 2, "phase": "active"})
}

func TestRejectsCallsBeforeATurnAndAfterItsEnd(t *testing.T) {
	w := harness(t, nil)
	expectCode(t, w.execute(t, "get_goal", `{}`, w.root), "GOAL_TOOL_DRIVER_REQUIRED")
	turn := openTurn(t, w.root.Session(), source(llm.SourceUser))
	closeTurn(w.root.Session(), turn)
	expectCode(t, w.execute(t, "get_goal", `{}`, w.root), "GOAL_TOOL_DRIVER_REQUIRED")
}

func TestRejectsTerminalReportingWithoutAuthority(t *testing.T) {
	w := harness(t, nil)
	openTurn(t, w.root.Session(), source("test"))
	missing := goal.GoalRef{ID: "goal-missing", Revision: 1}
	expectCode(t, w.execute(t, "update_goal", update(missing, "complete", ""), w.root), "GOAL_TOOL_AUTHORITY_REQUIRED")
	expectCode(t, w.execute(t, "update_goal", update(missing, "pause", `,"objective":"probe"`), w.root), "GOAL_TOOL_AUTHORITY_REQUIRED")
}

func TestDoesNotCarryHumanAuthorityIntoALaterTurn(t *testing.T) {
	w := harness(t, nil)
	turn := openTurn(t, w.root.Session(), source(llm.SourceUser))
	w.execute(t, "get_goal", `{}`, w.root)
	closeTurn(w.root.Session(), turn)
	openTurn(t, w.root.Session(), source("test"))
	expectCode(t, w.execute(t, "create_goal", `{"objective":"unauthorized"}`, w.root), "GOAL_TOOL_AUTHORITY_REQUIRED")
	if current := must(w.goals.Get(w.root)); current != nil {
		t.Fatal(current)
	}
}

func TestReconstructsAuthorityWhenToolsMountAfterInput(t *testing.T) {
	w := harness(t, nil)
	must(0, w.fiber.Dispose())
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	mount(t, w.ctx, &Plugin{}, map[string]any{})
	result := w.execute(t, "create_goal", `{"objective":"accepted before tool load"}`, w.root)
	expectFields(t, resultGoal(t, result), map[string]any{"objective": "accepted before tool load"})
}

func TestAcceptsDirectHumanSteeringInAGoalRound(t *testing.T) {
	w := harness(t, nil)
	s := w.root.Session()
	turn := openTurn(t, s, source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "steer me"}))
	closeTurn(s, turn)
	openTurn(t, s, goalSource(created.Ref(), 1))
	appendUser(s, source(llm.SourceUser))
	paused := w.execute(t, "update_goal", update(created.Ref(), "pause", ""), w.root)
	expectFields(t, resultGoal(t, paused), map[string]any{"phase": "paused", "revision": 2})
}

func TestRejectsAnInitiatorDifferentFromExecAgent(t *testing.T) {
	w := harness(t, nil)
	other := w.stub(t, "goal-tool-other", "")
	must(w.agents.Register(w.ctx, other))
	openTurn(t, other.Session(), source(llm.SourceUser))
	expectCode(t, w.execute(t, "get_goal", `{}`, other, w.root), "GOAL_TOOL_DRIVER_REQUIRED")
}

// --- state transitions ---

func refOf(t *testing.T, g map[string]any) goal.GoalRef {
	t.Helper()
	return goal.GoalRef{ID: goal.GoalID(g["id"].(string)), Revision: int64(g["revision"].(float64))}
}

func TestReadsNullThenEditsAndPausesByExactRevision(t *testing.T) {
	w := harness(t, nil)
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	if got := string(w.execute(t, "get_goal", `{}`, w.root).Value); got != `{"goal":null}` {
		t.Fatal(got)
	}
	g := resultGoal(t, w.execute(t, "create_goal", `{"objective":"old"}`, w.root))
	g = resultGoal(t, w.execute(t, "update_goal", update(refOf(t, g), "edit", `,"objective":"new","max_goal_rounds":8`), w.root))
	expectFields(t, g, map[string]any{"objective": "new", "revision": 2, "maxGoalRounds": 8})
	g = resultGoal(t, w.execute(t, "update_goal", update(refOf(t, g), "pause", ""), w.root))
	expectFields(t, g, map[string]any{"phase": "paused", "revision": 3})
	expectCode(t, w.execute(t, "update_goal", update(refOf(t, g), "resume", ""), w.root), "GOAL_TOOL_RESUME_PAUSED")
	resumed := must(w.goals.Resume(w.root, refOf(t, g)))
	if resumed.Phase != goal.PhaseActive || resumed.Revision != 4 {
		t.Fatalf("%+v", resumed)
	}
}

func TestRejectsResumeOfADurablePausedGoalInALaterTurn(t *testing.T) {
	w := harness(t, nil)
	s := w.root.Session()
	first := openTurn(t, s, source(llm.SourceUser))
	g := resultGoal(t, w.execute(t, "create_goal", `{"objective":"pause me"}`, w.root))
	g = resultGoal(t, w.execute(t, "update_goal", update(refOf(t, g), "pause", ""), w.root))
	closeTurn(s, first)
	openTurn(t, s, source(llm.SourceUser))
	expectCode(t, w.execute(t, "update_goal", update(refOf(t, g), "resume", ""), w.root), "GOAL_TOOL_RESUME_PAUSED")
	if current := must(w.goals.Get(w.root)); current.Phase != goal.PhasePaused || current.Activation != goal.Disarmed {
		t.Fatalf("%+v", current)
	}
}

func TestInjectsOneWrapUpForAnAutonomousCompletion(t *testing.T) {
	w := harness(t, nil)
	s := w.root.Session()
	human := openTurn(t, s, source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "pause cleanly"}))
	paused := w.execute(t, "update_goal", update(created.Ref(), "pause", ""), w.root)
	expectFields(t, resultGoal(t, paused), map[string]any{"phase": "paused"})
	if paused.ConcludesTurn || paused.AdditionalContexts != nil {
		t.Fatalf("%+v", paused)
	}
	resumed := must(w.goals.Resume(w.root, goal.GoalRef{ID: created.ID, Revision: 2}))
	closeTurn(s, human)

	openTurn(t, s, goalSource(resumed.Ref(), 1))
	complete := w.execute(t, "update_goal", update(resumed.Ref(), "complete", ""), w.root)
	expectFields(t, resultGoal(t, complete), map[string]any{"phase": "complete"})
	if complete.ConcludesTurn || len(complete.AdditionalContexts) != 1 {
		t.Fatalf("%+v", complete)
	}
	context := complete.AdditionalContexts[0]
	if got := string(must(json.Marshal(context.Source))); got != `{"kind":"tool-goal","form":"notice","summary":"complete: pause cleanly"}` {
		t.Fatal(got)
	}
	text := context.Content[0].Text
	if !strings.Contains(text, "<goal_complete>") || !strings.Contains(text, `"pause cleanly"`) ||
		!strings.Contains(text, "Do not call any more tools in this run; further work waits for the user's next instruction.") {
		t.Fatal(text)
	}
}

func TestCompletesWithoutWrapUpUnderDirectHumanAuthority(t *testing.T) {
	w := harness(t, nil)
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "finish now"}))
	complete := w.execute(t, "update_goal", update(created.Ref(), "complete", ""), w.root)
	expectFields(t, resultGoal(t, complete), map[string]any{"phase": "complete"})
	if complete.ConcludesTurn || complete.AdditionalContexts != nil {
		t.Fatalf("%+v", complete)
	}
}

func TestRearmsARestoredActiveGoalAfterANewHumanPrompt(t *testing.T) {
	w := harness(t, nil)
	s := w.root.Session()
	turn := openTurn(t, s, source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "continue later"}))
	closeTurn(s, turn)
	dispatch := coreagent.AgentEvents(w.ctx, w.root, coreagent.AgentCarrier(w.root))
	must(0, dispatch.Serial(context.Background(), coreagent.EventCreated, coreagent.CreatedPayload{Agent: w.root, Source: coreagent.SourceResume}))
	if current := must(w.goals.Get(w.root)); current.Activation != goal.Disarmed {
		t.Fatalf("%+v", current)
	}
	turn = openTurn(t, s, source(llm.SourceUser))
	resumed := w.execute(t, "update_goal", update(created.Ref(), "resume", ""), w.root)
	expectFields(t, resultGoal(t, resumed), map[string]any{"phase": "active", "revision": 2})
	if resultJSON(t, resumed)["activation"] != "armed" {
		t.Fatal(resumed)
	}
	closeTurn(s, turn)
}

func TestReturnsStructuredDomainAndConditionalArgumentFailures(t *testing.T) {
	w := harness(t, nil)
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	expectCode(t, w.execute(t, "create_goal", `{"objective":" "}`, w.root), goal.GOAL_INVALID_OBJECTIVE)
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "valid"}))
	ref := created.Ref()
	expectCode(t, w.execute(t, "update_goal", update(ref, "edit", `,"objective":" ","blocked_reason":"ignored"`), w.root), goal.GOAL_INVALID_OBJECTIVE)
	expectCode(t, w.execute(t, "update_goal", update(ref, "edit", `,"max_goal_rounds":-1,"blocked_reason":"ignored"`), w.root), goal.GOAL_INVALID_MAX_ROUNDS)
	expectCode(t, w.execute(t, "update_goal", update(ref, "edit", `,"max_goal_rounds":1.5`), w.root), goal.GOAL_INVALID_MAX_ROUNDS)
	stale := goal.GoalRef{ID: ref.ID, Revision: ref.Revision + 1}
	expectCode(t, w.execute(t, "update_goal", update(stale, "complete", `,"objective":"ignored","max_goal_rounds":12,"blocked_reason":"ignored"`), w.root), goal.GOAL_STALE_REVISION)
	if wrongType := w.execute(t, "update_goal", update(ref, "complete", `,"max_goal_rounds":"12"`), w.root); !wrongType.IsError {
		t.Fatal("wrong type accepted")
	}
	if current := must(w.goals.Get(w.root)); current.Objective != "valid" || current.Revision != ref.Revision || current.Phase != goal.PhaseActive {
		t.Fatalf("%+v", current)
	}
	expectCode(t, w.execute(t, "update_goal", update(ref, "blocked", ""), w.root), "GOAL_TOOL_INVALID_UPDATE")
	expectCode(t, w.execute(t, "update_goal", update(ref, "blocked", `,"blocked_reason":" "`), w.root), "GOAL_TOOL_INVALID_UPDATE")
	expectCode(t, w.execute(t, "update_goal", `{"goal_id":"","revision":0,"action":"edit","objective":"x"}`, w.root), "GOAL_TOOL_INVALID_UPDATE")
}

func goalChanges(s *session.Session) int {
	count := 0
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type == goal.EventGoalChange {
			count++
		}
	}
	return count
}

func TestIgnoresPopulatedFieldsUnusedByTheAction(t *testing.T) {
	for _, action := range []string{"edit", "pause", "resume", "complete", "blocked"} {
		t.Run(action, func(t *testing.T) {
			w := harness(t, nil)
			openTurn(t, w.root.Session(), source(llm.SourceUser))
			four := int64(4)
			created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "keep this objective", MaxGoalRounds: &four}))
			if action == "resume" {
				must(w.goals.Disarm(w.root))
			}
			before := goalChanges(w.root.Session())
			result := w.execute(t, "update_goal", update(created.Ref(), action, `,"objective":"replacement objective","max_goal_rounds":12,"blocked_reason":"a concrete blocker"`), w.root)
			expected := map[string]any{"objective": "keep this objective", "maxGoalRounds": 4, "revision": created.Revision + 1, "phase": "active"}
			if action == "edit" {
				expected["objective"], expected["maxGoalRounds"] = "replacement objective", 12
			}
			switch action {
			case "pause":
				expected["phase"] = "paused"
			case "complete", "blocked":
				expected["phase"] = action
			}
			expectFields(t, resultGoal(t, result), expected)
			current := must(w.goals.Get(w.root))
			expectFields(t, map[string]any{"objective": current.Objective, "maxGoalRounds": current.MaxGoalRounds, "revision": current.Revision, "phase": current.Phase}, expected)
			if (action == "blocked") != (current.BlockedReason != nil) ||
				(current.BlockedReason != nil && *current.BlockedReason != goal.GoalBlockReason{Code: "model-reported", Message: "a concrete blocker"}) {
				t.Fatalf("%+v", current.BlockedReason)
			}
			if goalChanges(w.root.Session()) != before+1 {
				t.Fatal("change count")
			}
		})
	}
}

func TestAcceptsEmptyFillersInUnusedFields(t *testing.T) {
	w := harness(t, nil)
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	g := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "valid"}))
	fill := func(objective, rounds, reason string) string {
		return fmt.Sprintf(`,"objective":%q,"max_goal_rounds":%s,"blocked_reason":%q`, objective, rounds, reason)
	}
	edited := w.execute(t, "update_goal", update(g.Ref(), "edit", fill("edited", "0", "")), w.root)
	expectFields(t, resultGoal(t, edited), map[string]any{"objective": "edited"})
	g = *must(w.goals.Get(w.root))
	capped := w.execute(t, "update_goal", update(g.Ref(), "edit", fill("", "8", "")), w.root)
	expectFields(t, resultGoal(t, capped), map[string]any{"objective": "edited", "maxGoalRounds": 8})
	g = *must(w.goals.Get(w.root))
	paused := w.execute(t, "update_goal", update(g.Ref(), "pause", fill("", "0", "")), w.root)
	expectFields(t, resultGoal(t, paused), map[string]any{"phase": "paused", "objective": "edited"})
	g = *must(w.goals.Get(w.root))
	g = must(w.goals.Resume(w.root, g.Ref()))
	g = *must(w.goals.Disarm(w.root))
	resumed := w.execute(t, "update_goal", update(g.Ref(), "resume", fill("", "0", "")), w.root)
	expectFields(t, resultGoal(t, resumed), map[string]any{"phase": "active", "objective": "edited"})
	g = *must(w.goals.Get(w.root))
	blocked := w.execute(t, "update_goal", update(g.Ref(), "blocked", fill("", "0", "actual blocker")), w.root)
	expectFields(t, resultGoal(t, blocked), map[string]any{"phase": "blocked"})
	g = must(w.goals.Resume(w.root, goal.GoalRef{ID: g.ID, Revision: g.Revision + 1}))
	complete := w.execute(t, "update_goal", update(g.Ref(), "complete", fill("", "0", "")), w.root)
	expectFields(t, resultGoal(t, complete), map[string]any{"phase": "complete", "objective": "edited"})
}

func TestAllowsExactGoalRoundsToCompleteButNotEdit(t *testing.T) {
	w := harness(t, nil)
	s := w.root.Session()
	human := openTurn(t, s, source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "round-owned"}))
	closeTurn(s, human)
	openTurn(t, s, goalSource(created.Ref(), 1))
	expectCode(t, w.execute(t, "update_goal", update(created.Ref(), "edit", `,"objective":"forbidden"`), w.root), "GOAL_TOOL_AUTHORITY_REQUIRED")
	complete := w.execute(t, "update_goal", update(created.Ref(), "complete", `,"objective":"ignored","max_goal_rounds":12,"blocked_reason":"ignored"`), w.root)
	expectFields(t, resultGoal(t, complete), map[string]any{
		"phase": "complete", "revision": 2, "roundsStarted": 1, "objective": "round-owned", "maxGoalRounds": created.MaxGoalRounds,
	})
}

func TestEnforcesTheModelSelfBlockLowerBound(t *testing.T) {
	w := harness(t, map[string]any{"blockedAfterConsecutiveRounds": 3})
	s := w.root.Session()
	turn := openTurn(t, s, source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "blocked eventually"}))
	closeTurn(s, turn)
	ref := created.Ref()
	const reason = `,"blocked_reason":"The required credential is still unavailable."`
	for round := int64(1); round <= 2; round++ {
		turn = openTurn(t, s, goalSource(ref, round))
		expectCode(t, w.execute(t, "update_goal", update(ref, "blocked", reason), w.root), "GOAL_TOOL_BLOCK_THRESHOLD")
		closeTurn(s, turn)
	}
	openTurn(t, s, goalSource(ref, 3))
	blocked := w.execute(t, "update_goal", update(ref, "blocked", reason), w.root)
	g := resultGoal(t, blocked)
	expectFields(t, g, map[string]any{"phase": "blocked", "roundsStarted": 3})
	if fmt.Sprint(g["blockedReason"]) != fmt.Sprint(map[string]any{"code": "model-reported", "message": "The required credential is still unavailable."}) {
		t.Fatal(g)
	}
	if blocked.ConcludesTurn || len(blocked.AdditionalContexts) != 1 {
		t.Fatalf("%+v", blocked)
	}
	text := blocked.AdditionalContexts[0].Content[0].Text
	if !strings.Contains(text, "<goal_blocked>") || !strings.Contains(text, "The required credential is still unavailable.") ||
		!strings.Contains(text, "Do not call any more tools in this run; further work waits for the user's next instruction.") {
		t.Fatal(text)
	}
}

func TestDirectHumanAuthorityBlocksBeforeTheThreshold(t *testing.T) {
	w := harness(t, map[string]any{"blockedAfterConsecutiveRounds": 9})
	openTurn(t, w.root.Session(), source(llm.SourceUser))
	created := must(w.goals.Create(w.root, goal.CreateGoalRequest{Objective: "human stop"}))
	blocked := w.execute(t, "update_goal", update(created.Ref(), "blocked", `,"blocked_reason":"The user asked to stop until a prerequisite is available."`), w.root)
	g := resultGoal(t, blocked)
	expectFields(t, g, map[string]any{"phase": "blocked", "roundsStarted": 0})
	if fmt.Sprint(g["blockedReason"]) != fmt.Sprint(map[string]any{"code": "model-reported", "message": "The user asked to stop until a prerequisite is available."}) {
		t.Fatal(g)
	}
	if blocked.ConcludesTurn || blocked.AdditionalContexts != nil {
		t.Fatalf("%+v", blocked)
	}
}
