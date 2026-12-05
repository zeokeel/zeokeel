// Port of DSH packages/plan/plan-mode/tests/{plan-mode,projection}.spec.ts
// (the cases with a Go counterpart; the agent-loop, PTC, and preset
// integration cases are listed in PARITY.md). Agents are fakes carrying real
// store Sessions and real scopes; request boundaries dispatch the real
// pre-step waterfall.

package planmode

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

const testPlanSection = "Test plan mode instructions."

var planConfig = map[string]any{"section": testPlanSection}

// fakeAgent injects into its Session and records steering.
type fakeAgent struct {
	*agenttest.Stub
	mu      sync.Mutex
	steered []llm.Message
}

func (a *fakeAgent) Inject(message llm.Message) error {
	_, err := a.Session().Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	return err
}

func (a *fakeAgent) Steer(message llm.Message) error {
	a.mu.Lock()
	a.steered = append(a.steered, message)
	a.mu.Unlock()
	return nil
}

type bench struct {
	t      *testing.T
	root   cordis.Context
	tools  *tools.ToolsService
	prompt *systemprompt.SystemPrompt
	store  *session.SessionStore
	agents *coreagent.AgentRegistry
	fiber  *cordis.Fiber
}

func mountPlugin(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
	}
	return fiber
}

func baseBench(t *testing.T) *bench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugin(t, root, session.Plugin{}, nil)
	mountPlugin(t, root, sp.Plugin{}, nil)
	mountPlugin(t, root, &coreagent.Plugin{}, nil)
	mountPlugin(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mountPlugin(t, root, &tools.Plugin{}, nil)
	mountPlugin(t, root, toolregistrynative.Plugin{}, nil)
	b := &bench{t: t, root: root}
	b.tools, _ = cordis.Get(root, tools.Key)
	b.prompt, _ = cordis.Get(root, systemprompt.Key)
	b.store, _ = cordis.Get(root, session.Key)
	b.agents, _ = cordis.Get(root, coreagent.Key)
	return b
}

func setup(t *testing.T) *bench {
	t.Helper()
	b := baseBench(t)
	b.load()
	return b
}

func (b *bench) load() {
	b.fiber = mountPlugin(b.t, b.root, &Plugin{}, planConfig)
}

func (b *bench) plan() *PlanModeController {
	controller, ok := cordis.Get(b.root, Key)
	if !ok {
		b.t.Fatal("planMode is not provided")
	}
	return controller
}

// agent creates a live agent; logged plan states land before its creation
// announcement, as a resumed or forked log carries them.
func (b *bench) agent(id string, logged ...bool) *fakeAgent {
	b.t.Helper()
	s, err := b.store.Create(b.root, session.SessionID(id), nil)
	if err != nil {
		b.t.Fatal(err)
	}
	agent := &fakeAgent{Stub: agenttest.WithSession(b.root, s)}
	if _, err := scope.CreateScope(b.root, agent, nil); err != nil {
		b.t.Fatal(err)
	}
	for _, value := range logged {
		appendEvent(b.t, s, EventPlanMode, PlanModeData{Active: value})
	}
	detach, err := b.agents.Enter(agent)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(detach)
	if err := b.agents.Announce(context.Background(), agent, coreagent.SourceStartup); err != nil {
		b.t.Fatal(err)
	}
	return agent
}

func appendEvent(t *testing.T, s *session.Session, eventType string, data any) {
	t.Helper()
	var surface *session.SurfaceIntent
	if eventType == session.EventUserMessage {
		surface = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	if _, err := s.Append(eventType, data, surface); err != nil {
		t.Fatal(err)
	}
}

func openTurn(t *testing.T, s *session.Session) {
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 0})
}

func closeTurn(t *testing.T, s *session.Session) {
	appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 0, Reason: session.TurnEndReason{Kind: "completed"}})
}

func foldPlanMode(events []session.SessionEvent) bool {
	state := &PlanUnitState{}
	for _, event := range events {
		state = ApplyPlanEvent(state, event)
	}
	return state.Active
}

func planEvents(s *session.Session) int {
	count := 0
	for _, event := range s.Events() {
		if event.Type == EventPlanMode {
			count++
		}
	}
	return count
}

func noticeTexts(s *session.Session) []string {
	texts := []string{}
	for _, event := range s.Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, _ := session.DecodeData[llm.Message](event)
		if message.Source.Kind == llm.SourceUser {
			continue
		}
		var parts []string
		for _, block := range message.Content {
			parts = append(parts, block.Text)
		}
		texts = append(texts, strings.Join(parts, ""))
	}
	return texts
}

// boundary dispatches pre-step processing and appends the admitted messages
// as the loop does, optionally followed by step/start.
func (b *bench) boundary(agent coreagent.Agent, stepStart bool) {
	b.t.Helper()
	probe := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("boundary probe")}, llm.MessageSource{Kind: llm.SourceUser})
	payload := coreagent.PreStepPayload{Messages: []llm.Message{probe}, Turn: 1, Step: 1, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}}
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(b.root, agent, nil), context.Background(), coreagent.EventPreStep, payload,
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{probe}}, nil
		})
	if err != nil {
		b.t.Fatal(err)
	}
	if decision.Kind == coreagent.DecisionEnter {
		for _, message := range decision.Messages[1:] {
			appendEvent(b.t, agent.Session(), session.EventUserMessage, message)
		}
	}
	if stepStart {
		appendEvent(b.t, agent.Session(), session.EventStepStart, session.StepData{Turn: 1, Step: 1})
	}
}

func (b *bench) set(agent coreagent.Agent, active bool) string {
	b.t.Helper()
	outcome, err := b.plan().Set(agent, active)
	if err != nil {
		b.t.Fatal(err)
	}
	return outcome
}

func stateOf(active bool, pending ...bool) PlanState {
	state := PlanState{Active: active}
	if len(pending) > 0 {
		state.Pending = &pending[0]
	}
	return state
}

func (b *bench) expectState(agent coreagent.Agent, want PlanState) {
	b.t.Helper()
	if got := b.plan().Get(agent); !reflect.DeepEqual(got, want) {
		b.t.Fatalf("state %+v, want %+v", got, want)
	}
}

type assembly struct {
	tools    []string
	sections map[string]string
}

func (b *bench) assemble(agent coreagent.Agent) assembly {
	b.t.Helper()
	actx := &systemprompt.AssembleContext{}
	if agent != nil {
		actx = coreagent.AssembleContextFor(agent)
		step, err := tools.CaptureToolStep(b.tools, agent)
		if err != nil {
			b.t.Fatal(err)
		}
		tools.WithAssemblyToolStep(actx, step)
	}
	result, err := b.prompt.Assemble(context.Background(), actx)
	if err != nil {
		b.t.Fatal(err)
	}
	out := assembly{sections: map[string]string{}}
	for _, tool := range result.Tools {
		out.tools = append(out.tools, tool.Name)
	}
	for _, section := range result.Sections {
		out.sections[section.Name] = section.Text
	}
	return out
}

func (b *bench) registerNamedTools(names ...string) {
	b.t.Helper()
	for _, name := range names {
		tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
			Name:        name,
			Description: "test tool " + name,
			Output: tools.DefineToolOutput[map[string]any, string]{
				Schema: tools.ValueSchemaSpec{Type: "string"},
				Render: func(_ map[string]any, value string) []llm.ContentBlock {
					return []llm.ContentBlock{llm.TextBlock(value)}
				},
			},
			Execute: func(map[string]any, *tools.ToolExecution) (string, error) { return "ran " + name, nil },
		})
		if err != nil {
			b.t.Fatal(err)
		}
		if _, err := b.tools.Register(b.root, tool); err != nil {
			b.t.Fatal(err)
		}
	}
}

const policyText = "The following instructions apply only while plan mode is active.\n\n" + testPlanSection

// --- resolveConfig / fold ---

func TestResolveConfig(t *testing.T) {
	for _, config := range []cordis.Value{nil, map[string]any{}, map[string]any{"section": 1}, map[string]any{"section": "  "}} {
		if _, err := ResolveConfig(config); err == nil {
			t.Fatalf("%v accepted", config)
		}
	}
	if _, err := ResolveConfig(map[string]any{"section": 1}); err == nil || err.Error() != "PlanModeConfig needs a string `section`" {
		t.Fatal(err)
	}
	if _, err := ResolveConfig(map[string]any{"section": " "}); err == nil || err.Error() != "PlanModeConfig needs a non-empty `section`" {
		t.Fatal(err)
	}
	config, err := ResolveConfig(map[string]any{"section": "x"})
	if err != nil || config.Section != "x" {
		t.Fatal(config, err)
	}
	if _, err := ResolveConfig(map[string]any{"section": "x", "mode": 1}); err == nil || !strings.Contains(err.Error(), "unknown key(s) mode") {
		t.Fatal(err)
	}
}

func TestFoldPlanMode(t *testing.T) {
	s, err := session.NewSession("fold", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if foldPlanMode(s.Events()) {
		t.Fatal("empty log is active")
	}
	for _, active := range []bool{true, false, true} {
		appendEvent(t, s, EventPlanMode, PlanModeData{Active: active})
	}
	if !foldPlanMode(s.Events()) {
		t.Fatal("last plan/mode wins")
	}
}

// --- projection ---

func (b *bench) view(s *session.Session) (string, bool) {
	b.t.Helper()
	registry, _ := cordis.Get(b.root, sp.Key)
	snapshot, err := registry.Snapshot(s, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	value, ok := snapshot.Values[ProjectionKey]
	encoded, _ := json.Marshal(value)
	return string(encoded), ok
}

func commandRun(t *testing.T, s *session.Session, id, args string) {
	appendEvent(t, s, commands.EventCommandRun, commands.CommandRunData{CommandID: commands.CommandId(id), Name: "plan", Args: &args, Source: commands.CommandSource{Kind: "user"}})
}

func commandDone(t *testing.T, s *session.Session, id, kind string) {
	appendEvent(t, s, commands.EventCommandDone, commands.CommandDoneData{CommandID: commands.CommandId(id), Kind: kind})
}

func TestPlanProjection(t *testing.T) {
	b := setup(t)
	agent := b.agent("projection")
	s := agent.Session()
	expect := func(want string) {
		t.Helper()
		if got, ok := b.view(s); !ok || got != want {
			t.Fatalf("view %s (%v), want %s", got, ok, want)
		}
	}
	expect(`{"active":false,"pending":false}`)
	commandRun(t, s, "c1", "")
	expect(`{"active":false,"pending":true}`)
	commandDone(t, s, "c1", commands.KindSuccess)
	expect(`{"active":false,"pending":true}`)
	appendEvent(t, s, EventPlanMode, PlanModeData{Active: true})
	expect(`{"active":true,"pending":false}`)
	// A failed selection drops.
	commandRun(t, s, "c2", " off ")
	expect(`{"active":true,"pending":true}`)
	commandDone(t, s, "c2", commands.KindError)
	expect(`{"active":true,"pending":false}`)
	// A matching selection is not pending; non-plan commands are ignored.
	commandRun(t, s, "c3", "draft the migration")
	expect(`{"active":true,"pending":false}`)
	appendEvent(t, s, commands.EventCommandRun, commands.CommandRunData{CommandID: "c4", Name: "other", Source: commands.CommandSource{Kind: "user"}})
	commandDone(t, s, "c3", commands.KindSuccess)
	expect(`{"active":true,"pending":false}`)
	appendEvent(t, s, EventPlanMode, PlanModeData{Active: false})
	if state := b.plan().handle.StateOf(s); !state.Entered || state.Active {
		t.Fatalf("%+v", state)
	}
	// A cold replay refolds the same state from the log alone.
	cold, err := session.NewSession("cold", s.Events(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := b.view(cold); got != `{"active":false,"pending":false}` {
		t.Fatal(got)
	}
}

func TestPlanProjectionFollowsComposition(t *testing.T) {
	b := baseBench(t)
	agent := b.agent("hmr")
	if _, ok := b.view(agent.Session()); ok {
		t.Fatal("plan key without plan-mode")
	}
	b.load()
	if _, ok := b.view(agent.Session()); !ok {
		t.Fatal("plan key missing")
	}
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.view(agent.Session()); ok {
		t.Fatal("plan key survived disposal")
	}
}

// --- get/set ---

func TestDoesNotActivateWithoutProjectionRegistry(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugin(t, root, session.Plugin{}, nil)
	_, _ = root.Plugin(&Plugin{}, planConfig)
	if _, ok := cordis.Get(root, Key); ok {
		t.Fatal("planMode activated without its injections")
	}
}

func TestGetSet(t *testing.T) {
	b := setup(t)
	agent := b.agent("read")
	b.expectState(agent, stateOf(false))
	appendEvent(t, agent.Session(), EventPlanMode, PlanModeData{Active: true})
	b.expectState(agent, stateOf(true))
	openTurn(t, agent.Session())
	if outcome := b.set(agent, false); outcome != OutcomeQueued {
		t.Fatal(outcome)
	}
	b.expectState(agent, stateOf(true, false))

	noop := b.agent("noop")
	openTurn(t, noop.Session())
	if outcome := b.set(noop, false); outcome != OutcomeNoop {
		t.Fatal(outcome)
	}
	if b.set(noop, true) != OutcomeQueued || b.set(noop, true) != OutcomeNoop {
		t.Fatal("expected queued then noop")
	}
	b.expectState(noop, stateOf(false, true))
}

func TestBetweenTurnsSelection(t *testing.T) {
	b := setup(t)
	agent := b.agent("idle")
	if b.set(agent, true) != OutcomeCommitted || !foldPlanMode(agent.Session().Events()) {
		t.Fatal("expected an immediate commit")
	}
	b.expectState(agent, stateOf(true))
	if b.set(agent, false) != OutcomeCommitted || foldPlanMode(agent.Session().Events()) {
		t.Fatal("expected an immediate reversal")
	}
	b.boundary(agent, true)
	if planEvents(agent.Session()) != 2 {
		t.Fatal("boundary appended again")
	}
	if b.set(agent, true) != OutcomeCommitted || b.set(agent, true) != OutcomeNoop {
		t.Fatal("expected commit then noop")
	}
	if got := noticeTexts(agent.Session()); !reflect.DeepEqual(got, []string{
		"The user switched this session to plan mode.",
		"The user switched this session back to the default mode.",
		"The user switched this session to plan mode.",
	}) {
		t.Fatal(got)
	}

	reversed := b.agent("reversed")
	openTurn(t, reversed.Session())
	if b.set(reversed, true) != OutcomeQueued {
		t.Fatal("expected queued")
	}
	closeTurn(t, reversed.Session())
	if b.set(reversed, false) != OutcomeCancelled || planEvents(reversed.Session()) != 0 {
		t.Fatal("expected a silent cancel")
	}
	b.expectState(reversed, stateOf(false))
}

func TestNarrationSource(t *testing.T) {
	encoded, _ := json.Marshal(narration(true).Source)
	if string(encoded) != `{"kind":"plan-mode","form":"notice","summary":"The user switched this session to plan mode."}` {
		t.Fatalf("%s", encoded)
	}
}

// --- boundary flush ---

func TestBoundaryFlush(t *testing.T) {
	b := setup(t)
	inert := b.agent("inert")
	if message, err := b.plan().onBoundary(inert.Session()); message != nil || err != nil || planEvents(inert.Session()) != 0 {
		t.Fatal(message, err)
	}

	agent := b.agent("flush")
	openTurn(t, agent.Session())
	b.set(agent, true)
	b.boundary(agent, false)
	if !foldPlanMode(agent.Session().Events()) {
		t.Fatal("pre-step did not flush")
	}
	b.expectState(agent, stateOf(true))
	if got := noticeTexts(agent.Session()); !reflect.DeepEqual(got, []string{"The user switched this session to plan mode."}) {
		t.Fatal(got)
	}
	b.boundary(agent, true)
	if got := noticeTexts(agent.Session()); len(got) != 1 {
		t.Fatal("narrated twice", got)
	}

	netted := b.agent("netted")
	openTurn(t, netted.Session())
	b.set(netted, true)
	b.set(netted, false)
	b.boundary(netted, false)
	if planEvents(netted.Session()) != 0 || len(noticeTexts(netted.Session())) != 0 {
		t.Fatal("a netted flip logged")
	}

	reentry := b.agent("reentry", true)
	openTurn(t, reentry.Session())
	b.set(reentry, false)
	b.boundary(reentry, true)
	b.set(reentry, true)
	b.boundary(reentry, true)
	if !foldPlanMode(reentry.Session().Events()) || !reflect.DeepEqual(noticeTexts(reentry.Session()), []string{
		"The user switched this session back to the default mode.",
		"The user switched this session to plan mode.",
	}) {
		t.Fatal(noticeTexts(reentry.Session()))
	}
}

func TestBoundaryFlushRemovedOnDispose(t *testing.T) {
	b := setup(t)
	agent := b.agent("disposed")
	openTurn(t, agent.Session())
	b.set(agent, true)
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	b.boundary(agent, false)
	if planEvents(agent.Session()) != 0 {
		t.Fatal("a disposed service flushed")
	}
	if _, ok := cordis.Get(b.root, Key); ok {
		t.Fatal("planMode survived disposal")
	}
	if tool, _ := b.tools.Get(ExitPlanMode, nil); tool != nil {
		t.Fatal("exit tool survived disposal")
	}
	if _, ok := b.assemble(nil).sections["plan:policy"]; ok {
		t.Fatal("plan:policy survived disposal")
	}
}

// --- soft layer ---

func TestSoftLayer(t *testing.T) {
	b := setup(t)
	b.registerNamedTools("read", "write")
	agent := b.agent("soft")
	initial := b.assemble(agent)
	if !reflect.DeepEqual(initial.tools, []string{"read", "write"}) || initial.sections["plan:policy"] != "" {
		t.Fatalf("%+v", initial)
	}
	b.set(agent, true)
	planning := b.assemble(agent)
	if !reflect.DeepEqual(planning.tools, []string{ExitPlanMode, "read", "write"}) || planning.sections["plan:policy"] != policyText {
		t.Fatalf("%+v", planning)
	}
	if planning.sections["plan:status"] != "Plan mode is active. Follow the plan-mode instructions." {
		t.Fatal(planning.sections["plan:status"])
	}
	b.set(agent, false)
	left := b.assemble(agent)
	if !reflect.DeepEqual(left.tools, planning.tools) || left.sections["plan:policy"] != policyText {
		t.Fatalf("%+v", left)
	}
	if left.sections["plan:status"] != "Plan mode is inactive. The plan-mode instructions no longer apply." {
		t.Fatal(left.sections["plan:status"])
	}

	agentless := b.assemble(nil)
	if !reflect.DeepEqual(agentless.tools, []string{ExitPlanMode, "read", "write"}) || agentless.sections["plan:policy"] != "" || agentless.sections["plan:status"] != "" {
		t.Fatalf("%+v", agentless)
	}
	defaulted := b.agent("defaulted")
	if got := b.assemble(defaulted).tools; !reflect.DeepEqual(got, []string{"read", "write"}) {
		t.Fatal(got)
	}
}

// --- /plan ---

func (b *bench) commands() *commands.CommandRuntime {
	mountPlugin(b.t, b.root, &commands.Plugin{}, nil)
	b.root.WhenIdle()
	runtime, _ := cordis.Get(b.root, commands.Key)
	return runtime
}

func run(t *testing.T, runtime *commands.CommandRuntime, agent coreagent.Agent, line string) commands.CommandResult {
	t.Helper()
	execution, err := runtime.Execute(context.Background(), agent, line, nil)
	if err != nil {
		t.Fatal(err)
	}
	if execution == nil {
		t.Fatalf("%s was not resolved", line)
	}
	return execution.Result
}

func success(text string) commands.CommandResult { return commands.Success(text) }

func TestPlanCommand(t *testing.T) {
	b := setup(t)
	runtime := b.commands()
	plain := b.agent("plain-plan-command")
	listed, _ := json.Marshal(runtime.List(plain))
	if string(listed) != `[{"definitionId":"@deepseek-ai/dsh-plan-mode","name":"plan","description":"Enter or leave plan mode","input":{"hint":"[off|message]","attachments":true}}]` {
		t.Fatalf("%s", listed)
	}
	openTurn(t, plain.Session())
	if got := run(t, runtime, plain, "/plan"); !reflect.DeepEqual(got, success("Entering plan mode (applies from the next step). Use /plan off to leave.")) {
		t.Fatal(got)
	}
	b.expectState(plain, stateOf(false, true))
	if len(plain.steered) != 0 {
		t.Fatal("steered without a message")
	}

	message := b.agent("message-plan-command")
	openTurn(t, message.Session())
	run(t, runtime, message, "/plan   draft the migration  ")
	if len(message.steered) != 1 || message.steered[0].Content[0].Text != "draft the migration" || message.steered[0].Source.Kind != llm.SourceUser {
		t.Fatalf("%+v", message.steered)
	}

	inactive := b.agent("inactive-plan-command")
	if got := run(t, runtime, inactive, "/plan off"); !reflect.DeepEqual(got, success("Plan mode is already inactive.")) {
		t.Fatal(got)
	}

	entering := b.agent("entering-plan-command")
	openTurn(t, entering.Session())
	run(t, runtime, entering, "/plan")
	if got := run(t, runtime, entering, "/plan off"); !reflect.DeepEqual(got, success("Plan mode entry cancelled.")) {
		t.Fatal(got)
	}
	b.expectState(entering, stateOf(false, false))
	b.boundary(entering, true)
	b.expectState(entering, stateOf(false))
	if planEvents(entering.Session()) != 0 {
		t.Fatal("cancelled entry logged")
	}

	active := b.agent("active-plan-command", true)
	openTurn(t, active.Session())
	for range 2 {
		if got := run(t, runtime, active, "/plan off"); !reflect.DeepEqual(got, success("Leaving plan mode (applies from the next step).")) {
			t.Fatal(got)
		}
	}
	b.expectState(active, stateOf(true, false))
	b.boundary(active, true)
	b.expectState(active, stateOf(false))

	idle := b.agent("idle-plan-command")
	if got := run(t, runtime, idle, "/plan"); !reflect.DeepEqual(got, success("Plan mode on. Use /plan off to leave.")) {
		t.Fatal(got)
	}
	if got := run(t, runtime, idle, "/plan off"); !reflect.DeepEqual(got, success("Plan mode off.")) {
		t.Fatal(got)
	}
	if foldPlanMode(idle.Session().Events()) {
		t.Fatal("still active")
	}

	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if listed := runtime.List(idle); len(listed) != 0 {
		t.Fatalf("%+v", listed)
	}
}

func TestPlanOffRefusesAttachments(t *testing.T) {
	b := setup(t)
	controller := b.plan()
	agent := b.agent("imaged-off", true)
	result, err := controller.handleCommand(commands.CommandInvocation{Agent: agent, RawInput: " off", Attachments: []llm.ContentBlock{{Type: "image"}}})
	if err != nil || !reflect.DeepEqual(result, commands.Failure("Attachments cannot accompany /plan off.")) {
		t.Fatal(result, err)
	}
	b.expectState(agent, stateOf(true))
	bare := b.agent("imaged-bare")
	openTurn(t, bare.Session())
	attachment := llm.ContentBlock{Type: "image"}
	if _, err := controller.handleCommand(commands.CommandInvocation{Agent: bare, RawInput: "", Attachments: []llm.ContentBlock{attachment}}); err != nil {
		t.Fatal(err)
	}
	if len(bare.steered) != 1 || len(bare.steered[0].Content) != 1 || bare.steered[0].Content[0].Type != "image" {
		t.Fatalf("%+v", bare.steered)
	}
}

// --- exit_plan_mode ---

type reviewBench struct {
	*bench
	mu     sync.Mutex
	asked  []userquestions.AskUserQuestionRequest
	answer func(request userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error)
}

func setupWithReview(t *testing.T, answer func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error)) (*reviewBench, *fakeAgent) {
	t.Helper()
	b := &reviewBench{bench: setup(t), answer: answer}
	mountPlugin(t, b.root, &userquestions.Plugin{}, nil)
	if _, err := userquestions.OnRequest(b.root, func(_ context.Context, request userquestions.AskUserQuestionRequestEvent, next func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
		b.mu.Lock()
		answerer := b.answer
		b.mu.Unlock()
		if answerer == nil {
			return next()
		}
		b.mu.Lock()
		b.asked = append(b.asked, request)
		b.mu.Unlock()
		return answerer(request)
	}); err != nil {
		t.Fatal(err)
	}
	return b, b.agent("agent-1", true)
}

func answering(selected []string, custom *string) func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
	return func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: reviewID, Selected: selected, Custom: custom}}}, nil
	}
}

var exitCalls int

func (b *bench) callExit(agent coreagent.Agent, plan string) tools.ToolExecutionResult {
	b.t.Helper()
	exitCalls++
	args, _ := json.Marshal(map[string]string{"plan": plan})
	input := tools.ToolBatchInput{
		Signal: context.Background(),
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID("call-exit-" + string(rune('a'+exitCalls%26))), Name: ExitPlanMode, Arguments: string(args)}},
	}
	if agent != nil {
		input.Agent = agent
		step, err := tools.CaptureToolStep(b.tools, agent)
		if err != nil {
			b.t.Fatal(err)
		}
		input.ToolStep = step
	}
	result, err := b.tools.Execute(input)
	if err != nil {
		b.t.Fatal(err)
	}
	return result.Results[0].Result
}

func resultText(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		parts = append(parts, block.Text)
	}
	return strings.Join(parts, "")
}

func expectError(t *testing.T, result tools.ToolExecutionResult, text string, info *tools.ToolErrorInfo) {
	t.Helper()
	if !result.IsError || resultText(result) != text {
		t.Fatalf("%v %q", result.IsError, resultText(result))
	}
	if info != nil && (result.Error == nil || result.Error.Info == nil || *result.Error.Info != *info) {
		t.Fatalf("%+v", result.Error)
	}
}

const defaultPlan = "# The plan\n\ndo things"

var revision = &tools.ToolErrorInfo{Name: PlanModeErrorName, Code: CodePlanRevisionRequested}

func TestExitToolSchemaAndAdmission(t *testing.T) {
	b := setup(t)
	definition, err := b.tools.Get(ExitPlanMode, nil)
	if err != nil || definition == nil {
		t.Fatal("exit tool missing from the unscoped view", err)
	}
	var parameters struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	_ = json.Unmarshal(definition.Parameters, &parameters)
	if !strings.HasPrefix(definition.Description, "Use only in plan mode.") || len(parameters.Properties) != 1 || !reflect.DeepEqual(parameters.Required, []string{"plan"}) {
		t.Fatalf("%s", definition.Parameters)
	}
	expectError(t, b.callExit(nil, "# The plan"), "Error: exit_plan_mode requires a calling agent", &tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"})

	agent := b.agent("never")
	if slices.Contains(b.assemble(agent).tools, ExitPlanMode) {
		t.Fatal("offered before plan mode")
	}
	expectError(t, b.callExit(agent, defaultPlan), `Error: unknown tool "exit_plan_mode"`, nil)

	left := b.agent("left-plan", true)
	appendEvent(t, left.Session(), EventPlanMode, PlanModeData{Active: false})
	if !slices.Contains(b.assemble(left).tools, ExitPlanMode) {
		t.Fatal("withdrawn after leaving")
	}
	notActive := &tools.ToolErrorInfo{Name: PlanModeErrorName, Code: CodePlanNotActive}
	expectError(t, b.callExit(left, defaultPlan), "Error: exit_plan_mode is only available in plan mode", notActive)

	selected := b.agent("selected")
	openTurn(t, selected.Session())
	if b.set(selected, true) != OutcomeQueued || !slices.Contains(b.assemble(selected).tools, ExitPlanMode) {
		t.Fatal("selected entry not offered")
	}
	expectError(t, b.callExit(selected, defaultPlan), "Error: exit_plan_mode is only available in plan mode", notActive)
	if b.set(selected, false) != OutcomeCancelled || slices.Contains(b.assemble(selected).tools, ExitPlanMode) {
		t.Fatal("cancelled first entry still offered")
	}

	restored := b.agent("restored-left", true, false)
	assembly := b.assemble(restored)
	if !slices.Contains(assembly.tools, ExitPlanMode) || !strings.Contains(assembly.sections["plan:policy"], testPlanSection) ||
		assembly.sections["plan:status"] != "Plan mode is inactive. The plan-mode instructions no longer apply." {
		t.Fatalf("%+v", assembly)
	}
}

func TestExitOfferedToExistingAgents(t *testing.T) {
	b := baseBench(t)
	planning := b.agent("loaded-planning", true)
	left := b.agent("loaded-left", true, false)
	never := b.agent("loaded-never")
	b.load()
	if a := b.assemble(planning); !slices.Contains(a.tools, ExitPlanMode) || a.sections["plan:policy"] != policyText {
		t.Fatalf("%+v", a)
	}
	if !slices.Contains(b.assemble(left).tools, ExitPlanMode) || slices.Contains(b.assemble(never).tools, ExitPlanMode) {
		t.Fatal("existing agents not offered correctly")
	}
}

func TestExitRejectsHeadinglessPlan(t *testing.T) {
	b, agent := setupWithReview(t, answering([]string{approveLabel}, nil))
	for _, plan := range []string{"", "do things"} {
		expectError(t, b.callExit(agent, plan), "Error: invalid arguments: exit_plan_mode requires a non-empty markdown plan starting with a # heading", &tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"})
	}
	if len(b.asked) != 0 || !foldPlanMode(agent.Session().Events()) {
		t.Fatal("asked or left")
	}
}

func TestExitDegradesWithoutReviewChannel(t *testing.T) {
	b := setup(t)
	agent := b.agent("agent-1", true)
	expectError(t, b.callExit(agent, defaultPlan), "Error: no user-questions channel is available to review the plan; ask the user to switch the session mode instead", &tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"})

	review, reviewed := setupWithReview(t, nil)
	expectError(t, review.callExit(reviewed, defaultPlan), "Error: no user-questions answerer accepted the request", nil)
	if !foldPlanMode(reviewed.Session().Events()) {
		t.Fatal("left plan mode")
	}
}

func TestExitApprove(t *testing.T) {
	b, agent := setupWithReview(t, answering([]string{approveLabel}, nil))
	appendEvent(t, agent.Session(), "request/header", map[string]any{"header": map[string]any{"config": map[string]any{"provider": "test", "model": "test-model"}}, "reason": "initial"})
	result := b.callExit(agent, defaultPlan)
	if result.IsError || string(result.Value) != `{"approved":true}` || resultText(result) != "Plan approved — plan mode exited; carry out the plan starting with your next step." {
		t.Fatalf("%s %q", result.Value, resultText(result))
	}
	if !foldPlanMode(agent.Session().Events()) {
		t.Fatal("the fold flipped before the boundary")
	}
	b.expectState(agent, stateOf(true, false))
	assembly := b.assemble(agent)
	if !slices.Contains(assembly.tools, ExitPlanMode) || assembly.sections["plan:status"] != "Plan mode is inactive. The plan-mode instructions no longer apply." {
		t.Fatalf("%+v", assembly)
	}
	b.boundary(agent, true)
	if foldPlanMode(agent.Session().Events()) || len(noticeTexts(agent.Session())) != 0 {
		t.Fatal("approved exit not flushed silently", noticeTexts(agent.Session()))
	}
	if len(b.asked) != 1 || b.asked[0].Agent != coreagent.Agent(agent) {
		t.Fatal(b.asked)
	}
	question := b.asked[0].Questions[0]
	if *question.Detail != defaultPlan || *question.Header != "Plan review" || question.Question != "Approve this plan and leave plan mode?" {
		t.Fatalf("%+v", question)
	}
	if len(question.Options) != 2 || question.Options[0].Label != approveLabel || question.Options[1].Label != keepPlanningLabel {
		t.Fatalf("%+v", question.Options)
	}
	intent, _ := json.Marshal(question.Intent)
	if !strings.HasPrefix(string(intent), `{"kind":"plan-review","approve":"Approve","callId":"call-exit-`) {
		t.Fatalf("%s", intent)
	}
}

func TestExitKeepPlanning(t *testing.T) {
	feedback := "consider the resume path"
	cases := []struct {
		answer func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error)
		text   string
	}{
		{answering([]string{keepPlanningLabel}, &feedback), "Error: The user chose to keep planning; their feedback: consider the resume path"},
		{answering([]string{keepPlanningLabel}, nil), "Error: The user chose to keep planning; revise the plan and present it again."},
		{answering([]string{}, &feedback), "Error: The user chose to keep planning; their feedback: consider the resume path"},
		{answering([]string{approveLabel, keepPlanningLabel}, nil), "Error: The user chose to keep planning; revise the plan and present it again."},
		{answering([]string{approveLabel}, &feedback), "Error: The user chose to keep planning; their feedback: consider the resume path"},
		{func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
			return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{
				{ID: reviewID, Selected: []string{approveLabel}}, {ID: reviewID, Selected: []string{keepPlanningLabel}},
			}}, nil
		}, "Error: The user chose to keep planning; revise the plan and present it again."},
		{func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
			return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{}}, nil
		}, "Error: The user chose to keep planning; revise the plan and present it again."},
	}
	for _, c := range cases {
		b, agent := setupWithReview(t, c.answer)
		expectError(t, b.callExit(agent, defaultPlan), c.text, revision)
		if !foldPlanMode(agent.Session().Events()) {
			t.Fatal("left plan mode")
		}
	}
}

func TestExitDismissedReviewConcludesTurn(t *testing.T) {
	b, agent := setupWithReview(t, func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("the user cancelled ask_user_question", "ASK_CANCELLED", nil)
	})
	result := b.callExit(agent, defaultPlan)
	if result.IsError || !result.ConcludesTurn || resultText(result) != "The user dismissed the plan review to reply in their own words; plan mode remains active." {
		t.Fatalf("%+v", result)
	}

	b.mu.Lock()
	b.answer = func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("ask_user_question was aborted before the user answered", "ASK_ABORTED", nil)
	}
	b.mu.Unlock()
	expectError(t, b.callExit(agent, defaultPlan), "Error: ask_user_question was aborted before the user answered", nil)

	b.mu.Lock()
	b.answer = func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{}, errors.New("review aborted")
	}
	b.mu.Unlock()
	expectError(t, b.callExit(agent, defaultPlan), "Error: review aborted", &tools.ToolErrorInfo{Name: "UserQuestionError", Code: "PROVIDER_ERROR"})
	if !foldPlanMode(agent.Session().Events()) {
		t.Fatal("left plan mode")
	}
}

func TestExitInterruptedByDisposal(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	b, agent := setupWithReview(t, func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		close(entered)
		<-release
		return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: reviewID, Selected: []string{approveLabel}}}}, nil
	})
	done := make(chan tools.ToolExecutionResult, 1)
	go func() { done <- b.callExit(agent, defaultPlan) }()
	<-entered
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	close(release)
	result := <-done
	expectError(t, result, "Error: the plan-mode service was reloaded while the plan was under review; present the plan again", &tools.ToolErrorInfo{Name: PlanModeErrorName, Code: CodePlanReviewInterrupted})
	if !foldPlanMode(agent.Session().Events()) {
		t.Fatal("left plan mode")
	}
}

func TestExitPresentation(t *testing.T) {
	b := setup(t)
	definition, _ := b.tools.Get(ExitPlanMode, nil)
	call, _ := json.Marshal(definition.PresentCall(json.RawMessage(`{"plan":"## Fix the flake\n\nsteps"}`)))
	if string(call) != `{"card":"generic","title":"Fix the flake","kind":"other","content":[{"type":"text","text":"## Fix the flake\n\nsteps"}]}` {
		t.Fatalf("%s", call)
	}
	call, _ = json.Marshal(definition.PresentCall(json.RawMessage(`{"plan":"no heading here"}`)))
	if string(call) != `{"card":"generic","title":"Plan","kind":"other","content":[{"type":"text","text":"no heading here"}]}` {
		t.Fatalf("%s", call)
	}
	content := []llm.ContentBlock{llm.TextBlock("ok")}
	result, _ := json.Marshal(definition.PresentResult(json.RawMessage(`{"plan":"# P"}`), tools.ToolResult{Content: content}))
	if string(result) != `{"card":"generic","title":"Plan review","content":[{"type":"text","text":"ok"}]}` {
		t.Fatalf("%s", result)
	}
}
