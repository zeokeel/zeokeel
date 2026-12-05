// Port of DSH packages/plan/plan-mode/tests/integration.spec.ts — the
// `plan mode through the agent loop` suite.
//
// Only the model is scripted (agent-loop-testkit.MockAdapter, DSH's
// `core/agent-loop/tests/mock-adapter.ts`); the loop, the session log, the
// tool runtime and the plan-mode plugin are real. The suite fixes the
// pending-intent flush at the step boundary, the assembly the soft layer
// shapes (the exit tool + the mode section), and the `system/message` surface
// node every prompt transition replaces.
//
// The `plan mode in agent presets` suite is not ported: it needs per-agent
// preset isolation (`ctx.agentPresets.mount` + a Loader `isolate` scope), which
// the ported agent-preset registry expresses only through `internal/agenttest`
// stubs — see PARITY `Not ported`.

package planmode

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// loopWorld is the integration harness: the real spine, the real loop and the
// real plan-mode controller.
type loopWorld struct {
	t       *testing.T
	root    cordis.Context
	service *PlanModeController
	adapter *agentlooptestkit.MockAdapter
	harness *agentlooptestkit.Harness
}

// newLoopWorld is DSH's `harness(adapter)`: prerequisite services, the loop,
// then the plan-mode plugin (same order as DSH).
func newLoopWorld(t *testing.T, entries ...agentlooptestkit.ScriptEntry) *loopWorld {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, root, &Plugin{}, planConfig)
	service, ok := cordis.Get(root, Key)
	if !ok || service == nil {
		t.Fatal("planMode service missing")
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"read", "write"} {
		integrationTool(t, root, name, func(*tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("ran " + name)}, nil
		})
	}
	return &loopWorld{t: t, root: root, service: service, adapter: adapter, harness: harness}
}

// integrationTool registers DSH's `defineContentToolFixture`.
func integrationTool(t *testing.T, ctx cordis.Context, name string, execute func(exec *tools.ToolExecution) ([]llm.ContentBlock, error)) {
	t.Helper()
	tool, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name: name, Description: "test tool " + name, Parameters: tools.ParameterSchemaSpec{},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) { return execute(exec) },
	})
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(ctx, tools.Key)
	if _, err := service.Register(ctx, tool); err != nil {
		t.Fatal(err)
	}
}

// create is `ctx.agentLoop.create(id, {provider: 'mock', model: 'mock'})`.
func (w *loopWorld) create(id string) coreagent.Agent {
	w.t.Helper()
	agent, err := w.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return agent
}

// followup sends one user message.
func (w *loopWorld) followup(agent coreagent.Agent, text string) {
	w.t.Helper()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		w.t.Fatal(err)
	}
	w.waitIdle(agent)
}

// waitIdle blocks until the agent settles.
func (w *loopWorld) waitIdle(agent coreagent.Agent) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		w.t.Fatalf("agent did not become idle: %v", err)
	}
}

// active is DSH's `planActive(ctx, agent)`.
func (w *loopWorld) active(agent coreagent.Agent) bool { return w.service.Get(agent).Active }

// events is DSH's `agent.session.snapshotEvents()`.
func (w *loopWorld) events(agent coreagent.Agent) []session.SessionEvent {
	return agent.Session().SnapshotEvents(0, -1)
}

// find is DSH's `findEvent(log, type, position)`: the first (`last` = false) or
// last (`last` = true) event of type.
func find(t *testing.T, log []session.SessionEvent, eventType string, last bool) session.SessionEvent {
	t.Helper()
	var found *session.SessionEvent
	for index := range log {
		if log[index].Type != eventType {
			continue
		}
		if !last {
			return log[index]
		}
		found = &log[index]
	}
	if found == nil {
		t.Fatalf("no %s event in the session log", eventType)
	}
	return *found
}

// systemText is DSH's `systemText(agent)`: system instructions and updates in
// model-visible order.
func systemText(t *testing.T, agent coreagent.Agent) string {
	t.Helper()
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{}
	for _, message := range messages {
		if message.Role == llm.RoleSystem {
			parts = append(parts, textOf(message))
		}
	}
	return strings.Join(parts, "\n\n")
}

// textOf joins the text blocks of one message.
func textOf(message llm.Message) string {
	parts := []string{}
	for _, block := range message.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// requestSystem is DSH's `requestSystem(options)`.
func requestSystem(options *llm.GenerateOptions) string {
	if options == nil {
		return ""
	}
	parts := []string{}
	for _, message := range options.Messages {
		if message.Role == llm.RoleSystem {
			parts = append(parts, textOf(message))
		}
	}
	return strings.Join(parts, "\n\n")
}

// requestToolNames is `options?.tools?.map(tool => tool.name)`.
func requestToolNames(options *llm.GenerateOptions) []string {
	if options == nil {
		return nil
	}
	names := make([]string, 0, len(options.Tools))
	for _, tool := range options.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// headerData decodes a `request/header` payload.
func headerData(t *testing.T, event session.SessionEvent) session.RequestHeaderData {
	t.Helper()
	data, err := session.DecodeData[session.RequestHeaderData](event)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// headerToolNames is `header.data.header.tools?.map(tool => tool.name)`.
func headerToolNames(t *testing.T, event session.SessionEvent) []string {
	t.Helper()
	data := headerData(t, event)
	names := make([]string, 0, len(data.Header.Tools))
	for _, tool := range data.Header.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// sysMessage decodes a `system/message` payload.
func sysMessage(t *testing.T, event session.SessionEvent) session.SystemMessageData {
	t.Helper()
	data, err := session.DecodeData[session.SystemMessageData](event)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ofType keeps the events of one type.
func ofType(log []session.SessionEvent, eventType string) []session.SessionEvent {
	out := []session.SessionEvent{}
	for _, event := range log {
		if event.Type == eventType {
			out = append(out, event)
		}
	}
	return out
}

// notices are the plan-mode user messages (DSH's `source.kind === 'plan-mode'`
// filter, narrowed to plan-mode notices).
func notices(t *testing.T, log []session.SessionEvent) [][]llm.ContentBlock {
	t.Helper()
	out := [][]llm.ContentBlock{}
	for _, event := range ofType(log, session.EventUserMessage) {
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind != SourcePlanMode {
			continue
		}
		out = append(out, message.Content)
	}
	return out
}

// contentTexts is DSH's `[{ type: 'text', text }]` comparison.
func contentTexts(blocks []llm.ContentBlock) []string {
	texts := []string{}
	for _, block := range blocks {
		texts = append(texts, block.Text)
	}
	return texts
}

// surfaceNodes is DSH's `agent.session.surface.nodes`.
func surfaceNodes(agent coreagent.Agent) []session.SessionSeq {
	return agent.Session().Surface().Nodes()
}

const narrationEnter = "The user switched this session to plan mode."

// TestPreTurnSetMakesTheFirstHeaderPlanShaped is DSH's `a pre-turn set() makes
// the FIRST header plan-shaped, and a non-shell call is guidance-constrained
// only`.
func TestPreTurnSetMakesTheFirstHeaderPlanShaped(t *testing.T) {
	w := newLoopWorld(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", "write", map[string]any{}, "Writing during plan.")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Noted in the plan.")),
	)
	agent := w.create("it-plan-seed")
	// Selected while idle: the mode commits immediately, before the first assembly.
	if outcome, err := w.service.Set(agent, true); err != nil || outcome != OutcomeCommitted {
		t.Fatalf("set = %q, %v", outcome, err)
	}

	w.followup(agent, "explore the repo")

	log := w.events(agent)
	planMode := find(t, log, EventPlanMode, false)
	header := find(t, log, session.EventRequestHeader, false)
	systemNode := find(t, log, session.EventSystemMessage, false)
	if !(planMode.Seq < header.Seq) {
		t.Fatalf("plan/mode seq %d !< header seq %d", planMode.Seq, header.Seq)
	}
	if reason := headerData(t, header).Reason; reason != session.HeaderInitial {
		t.Fatalf("header reason = %q", reason)
	}
	if names := headerToolNames(t, header); !slices.Equal(names, []string{ExitPlanMode, "read", "write"}) {
		t.Fatalf("header tools = %v", names)
	}
	// The first system node already carries the section: appended, never replaced.
	if systemNode.SurfaceOp == nil || *systemNode.SurfaceOp != session.AppendOp {
		t.Fatalf("system node surface op = %v", systemNode.SurfaceOp)
	}
	if nodes := ofType(log, session.EventSystemMessage); len(nodes) != 1 {
		t.Fatalf("system nodes = %d", len(nodes))
	}
	if surface := surfaceNodes(agent); len(surface) == 0 || surface[0] != systemNode.Seq {
		t.Fatalf("surface nodes = %v, want %d first", surface, systemNode.Seq)
	}
	if text := systemText(t, agent); !strings.Contains(text, "plan mode") {
		t.Fatalf("system text = %q", text)
	}

	// No tool gate: the write RUNS — plan restrains by the section's guidance
	// alone (enforcement lives on the independent sandbox/approval axes).
	result, err := session.DecodeData[session.ToolResultData](find(t, log, session.EventToolResult, false))
	if err != nil {
		t.Fatal(err)
	}
	if result.Message.IsError != nil && *result.Message.IsError {
		t.Fatalf("tool result = %+v", result)
	}
	if !w.active(agent) {
		t.Fatal("plan mode left active state")
	}
	if got := notices(t, log); len(got) != 1 || !slices.Equal(contentTexts(got[0]), []string{narrationEnter}) {
		t.Fatalf("plan-mode notices = %+v", got)
	}
}

// TestAUserFlipBetweenTurnsAppendsPlanInstructionsAndStatus is DSH's `a user
// flip between turns appends plan instructions and status with the exit tool`.
func TestAUserFlipBetweenTurnsAppendsPlanInstructionsAndStatus(t *testing.T) {
	w := newLoopWorld(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("First turn, default mode.")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Second turn, plan mode.")),
	)
	agent := w.create("it-plan-flip")

	w.followup(agent, "hello")
	if w.active(agent) {
		t.Fatal("plan mode active after a default turn")
	}
	first := find(t, w.events(agent), session.EventRequestHeader, false)
	if names := headerToolNames(t, first); !slices.Equal(names, []string{"read", "write"}) {
		t.Fatalf("first header tools = %v", names)
	}
	firstSystem := find(t, w.events(agent), session.EventSystemMessage, false)
	if strings.Contains(systemText(t, agent), testPlanSection) {
		t.Fatal("plan section present before the flip")
	}

	if outcome, err := w.service.Set(agent, true); err != nil || outcome != OutcomeCommitted {
		t.Fatalf("set = %q, %v", outcome, err)
	}
	w.followup(agent, "now plan")

	log := w.events(agent)
	if !w.active(agent) {
		t.Fatal("plan mode inactive after the flip")
	}
	if got := notices(t, log); len(got) != 1 || !slices.Equal(contentTexts(got[0]), []string{narrationEnter}) {
		t.Fatalf("plan-mode notices = %+v", got)
	}
	systemNodes := ofType(log, session.EventSystemMessage)
	if len(systemNodes) != 2 {
		t.Fatalf("system nodes = %d", len(systemNodes))
	}
	second := systemNodes[1]
	if second.SurfaceOp == nil || *second.SurfaceOp != session.AppendOp {
		t.Fatalf("second surface op = %v", second.SurfaceOp)
	}
	if second.SourceEventSeqs != nil {
		t.Fatalf("second source events = %v", second.SourceEventSeqs)
	}
	if surface := surfaceNodes(agent); len(surface) == 0 || surface[0] != firstSystem.Seq {
		t.Fatalf("surface nodes = %v, want %d first", surface, firstSystem.Seq)
	}
	if text := systemText(t, agent); !strings.Contains(text, "plan mode") {
		t.Fatalf("system text = %q", text)
	}
	reasons := []string{}
	for _, event := range ofType(log, session.EventRequestHeader) {
		reasons = append(reasons, string(headerData(t, event).Reason))
	}
	if !slices.Equal(reasons, []string{string(session.HeaderInitial), string(session.HeaderChange)}) {
		t.Fatalf("header reasons = %v", reasons)
	}
	secondHeader := find(t, log, session.EventRequestHeader, true)
	if names := headerToolNames(t, secondHeader); !slices.Equal(names, []string{ExitPlanMode, "read", "write"}) {
		t.Fatalf("second header tools = %v", names)
	}
}

// TestAModeFlipAtErrorSettlementWaitsUntilTheStepAfterASameStepRetry is DSH's
// `a mode flip at error settlement waits until the step after a same-step
// retry`.
func TestAModeFlipAtErrorSettlementWaitsUntilTheStepAfterASameStepRetry(t *testing.T) {
	w := newLoopWorld(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ErrorResponse("SERVER", "temporarily unavailable")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Recovered with the original step assembly.")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Entered plan mode on the next step.")),
	)
	agent := w.create("it-plan-retry-flip")
	if _, err := coreagent.OnRequestError(w.root, func(_ context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		if payload.Agent != agent {
			return next()
		}
		if _, err := w.service.Set(agent, true); err != nil {
			return nil, err
		}
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}

	w.followup(agent, "plan after the transient failure")

	requests := w.adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	for index, request := range requests {
		if strings.Contains(requestSystem(request), testPlanSection) {
			t.Fatalf("request %d carries the section", index)
		}
	}
	if !slices.Equal(requestToolNames(requests[1]), requestToolNames(requests[0])) {
		t.Fatalf("tools changed across the retry: %v vs %v", requestToolNames(requests[1]), requestToolNames(requests[0]))
	}
	if state := w.service.Get(agent); state.Active || state.Pending == nil || !*state.Pending {
		t.Fatalf("plan state = %+v", state)
	}
	if len(ofType(w.events(agent), EventPlanMode)) != 0 {
		t.Fatal("plan/mode written before the next accepted step")
	}

	w.followup(agent, "continue with the plan")

	requests = w.adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests = %d", len(requests))
	}
	if text := requestSystem(requests[2]); !strings.Contains(text, testPlanSection) {
		t.Fatalf("third request system = %q", text)
	}
	if names := requestToolNames(requests[2]); !slices.Equal(names, []string{ExitPlanMode, "read", "write"}) {
		t.Fatalf("third request tools = %v", names)
	}
	log := w.events(agent)
	planMode := find(t, log, EventPlanMode, false)
	var firstEnd, nextStart *session.SessionEvent
	for index := range log {
		event := log[index]
		if event.Type == session.EventStepEnd {
			if data, err := session.DecodeData[session.StepData](event); err == nil && data.Turn == 1 && data.Step == 1 {
				firstEnd = &log[index]
			}
		}
		if event.Type == session.EventStepStart {
			if data, err := session.DecodeData[session.StepData](event); err == nil && data.Turn == 2 && data.Step == 1 {
				nextStart = &log[index]
			}
		}
	}
	if firstEnd == nil || nextStart == nil {
		t.Fatalf("missing step boundaries in %v", log)
	}
	if !(firstEnd.Seq < planMode.Seq && planMode.Seq < nextStart.Seq) {
		t.Fatalf("ordering firstEnd=%d planMode=%d nextStart=%d", firstEnd.Seq, planMode.Seq, nextStart.Seq)
	}
	systemNodes := ofType(log, session.EventSystemMessage)
	if len(systemNodes) != 2 {
		t.Fatalf("system nodes = %d", len(systemNodes))
	}
	if systemNodes[1].SurfaceOp == nil || *systemNodes[1].SurfaceOp != session.AppendOp {
		t.Fatalf("second surface op = %v", systemNodes[1].SurfaceOp)
	}
	if !(nextStart.Seq < systemNodes[1].Seq) {
		t.Fatalf("next start %d !< system node %d", nextStart.Seq, systemNodes[1].Seq)
	}
	if text := systemText(t, agent); !strings.Contains(text, testPlanSection) {
		t.Fatalf("system text = %q", text)
	}
	if got := notices(t, log); len(got) != 1 || !slices.Equal(contentTexts(got[0]), []string{narrationEnter}) {
		t.Fatalf("plan-mode notices = %+v", got)
	}
}

// TestARejectedPreStepLeavesAQueuedSwitchPending is DSH's `a rejected pre-step
// leaves a queued switch pending until the next accepted step`.
func TestARejectedPreStepLeavesAQueuedSwitchPending(t *testing.T) {
	w := newLoopWorld(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", "select_plan", map[string]any{}, "Selecting plan mode.")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Entered plan mode on the next accepted step.")),
	)
	agent := w.create("it-plan-rejected-step")
	// The selection arrives while the first step's tool runs, so it waits for a
	// pre-step.
	integrationTool(t, w.root, "select_plan", func(*tools.ToolExecution) ([]llm.ContentBlock, error) {
		outcome, err := w.service.Set(agent, true)
		if err != nil {
			return nil, err
		}
		return []llm.ContentBlock{llm.TextBlock(outcome)}, nil
	})
	rejecting, err := coreagent.OnPreStep(w.root, func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if payload.Step == 2 {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
		}
		return next()
	})
	if err != nil {
		t.Fatal(err)
	}

	w.followup(agent, "select plan mode")

	if requests := w.adapter.Requests(); len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	blocked := w.events(agent)
	result, err := session.DecodeData[session.ToolResultData](find(t, blocked, session.EventToolResult, false))
	if err != nil {
		t.Fatal(err)
	}
	if got := contentTexts(result.Message.Content); !slices.Equal(got, []string{OutcomeQueued}) {
		t.Fatalf("tool result = %v", got)
	}
	end, err := session.DecodeData[session.TurnEndData](find(t, blocked, session.EventTurnEnd, false))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "blocked" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
	if len(ofType(blocked, EventPlanMode)) != 0 {
		t.Fatal("plan/mode written for a rejected step")
	}
	if len(notices(t, blocked)) != 0 {
		t.Fatal("narration written for a rejected step")
	}
	if state := w.service.Get(agent); state.Active || state.Pending == nil || !*state.Pending {
		t.Fatalf("plan state = %+v", state)
	}

	rejecting.Dispose()

	w.followup(agent, "continue")

	requests := w.adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if state := w.service.Get(agent); !state.Active || state.Pending != nil {
		t.Fatalf("plan state = %+v", state)
	}
	log := w.events(agent)
	var nextStart *session.SessionEvent
	for index := range log {
		if log[index].Type == session.EventStepStart {
			if data, err := session.DecodeData[session.StepData](log[index]); err == nil && data.Turn == 2 {
				nextStart = &log[index]
			}
		}
	}
	if nextStart == nil {
		t.Fatalf("no second-turn step start in %v", log)
	}
	if planMode := find(t, log, EventPlanMode, false); !(planMode.Seq < nextStart.Seq) {
		t.Fatalf("plan/mode %d !< next start %d", planMode.Seq, nextStart.Seq)
	}
	if got := notices(t, log); len(got) != 1 || !slices.Equal(contentTexts(got[0]), []string{narrationEnter}) {
		t.Fatalf("plan-mode notices = %+v", got)
	}
	if text := requestSystem(requests[1]); !strings.Contains(text, testPlanSection) {
		t.Fatalf("second request system = %q", text)
	}
}

// TestIntroducesPolicyOnceAndSendsOnlyStatusOnExitAndReentry is DSH's
// `introduces policy once and sends only status on exit and reentry`.
func TestIntroducesPolicyOnceAndSendsOnlyStatusOnExitAndReentry(t *testing.T) {
	w := newLoopWorld(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")),
	)
	agent := w.create("plan-status-cycle")
	for _, active := range []bool{true, false, true} {
		if _, err := w.service.Set(agent, active); err != nil {
			t.Fatal(err)
		}
		w.followup(agent, "continue")
	}
	updates := []session.SystemMessageData{}
	for _, event := range ofType(w.events(agent), session.EventSystemMessage) {
		updates = append(updates, sysMessage(t, event))
	}
	if len(updates) != 3 {
		t.Fatalf("system updates = %d", len(updates))
	}
	if !strings.Contains(textOf(updates[0].Message), testPlanSection) {
		t.Fatalf("first update = %q", textOf(updates[0].Message))
	}
	sections := [][]string{}
	for _, update := range updates[1:] {
		names := []string{}
		for _, section := range update.Message.Source.Sections {
			names = append(names, section.Name)
		}
		sections = append(sections, names)
	}
	if !reflect.DeepEqual(sections, [][]string{{"plan:status"}, {"plan:status"}}) {
		t.Fatalf("status sections = %v", sections)
	}
	if got := []string{textOf(updates[1].Message), textOf(updates[2].Message)}; !slices.Equal(got, []string{
		"Plan mode is inactive. The plan-mode instructions no longer apply.",
		"Plan mode is active. Follow the plan-mode instructions.",
	}) {
		t.Fatalf("status texts = %q", got)
	}
}

// TestADismissedPlanReviewEndsTheTurnWithoutAnotherModelRequest is DSH's
// `a dismissed plan review ends the turn without another model request`.
func TestADismissedPlanReviewEndsTheTurnWithoutAnotherModelRequest(t *testing.T) {
	w := newLoopWorld(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-exit", ExitPlanMode, map[string]any{"plan": "# Plan\n\ndo things"}, "")),
		// Consumed only if the dismissal regresses to another model request.
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Waiting for your message.")),
	)
	mountPlugin(t, w.root, &userquestions.Plugin{}, nil)
	if _, err := userquestions.OnRequest(w.root, func(context.Context, userquestions.AskUserQuestionRequestEvent, func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("the user cancelled ask_user_question", "ASK_CANCELLED", nil)
	}); err != nil {
		t.Fatal(err)
	}
	agent := w.create("it-plan-dismiss")
	if _, err := w.service.Set(agent, true); err != nil {
		t.Fatal(err)
	}

	w.followup(agent, "plan it")

	if requests := w.adapter.Requests(); len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	log := w.events(agent)
	result, err := session.DecodeData[session.ToolResultData](find(t, log, session.EventToolResult, false))
	if err != nil {
		t.Fatal(err)
	}
	if result.Message.IsError != nil && *result.Message.IsError {
		t.Fatalf("tool result = %+v", result)
	}
	if got := contentTexts(result.Message.Content); !slices.Equal(got, []string{
		"The user dismissed the plan review to reply in their own words; plan mode remains active.",
	}) {
		t.Fatalf("tool result content = %v", got)
	}
	end, err := session.DecodeData[session.TurnEndData](find(t, log, session.EventTurnEnd, false))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "completed" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
	if !w.active(agent) {
		t.Fatal("plan mode left active state")
	}
}
