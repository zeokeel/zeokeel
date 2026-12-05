// Port of DSH packages/core/agent-loop/tests/tool-calls.spec.ts "tool-call
// scheduler: failure quiescence" (four cases: the execution-mode/prepare/
// complete stage failures, the scheduler-error precedence over a failing
// recovery append, the cross-agent isolation, and the drain-before-surface
// case) plus "PTC mode native-tool denial through the agent loop".
//
// DSH replaces the shared `pipelineStages` entries and spies on
// `ToolsService.prototype.execute`; the Go equivalents are the Go-only
// `tools.ExecutionSpec` doubles (nil = production behavior, see PARITY.md).
// Each test names the spec case it translates.

package agentloop

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// contentTool registers the spec's `defineContentToolFixture`: a plain
// (exclusive) tool whose id argument is recorded by its body.
func contentTool(t *testing.T, h *harness, name string, execute func(args map[string]any, exec *tools.ToolExecution) (string, error)) {
	t.Helper()
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: name, Description: "exclusive",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string"})},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: execute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
}

// toolResultDetails is one tool/result's call id, error code and source seqs,
// in model order (DSH's `results.map(event => [toolCallId, error?.code])`).
func toolResultDetails(t *testing.T, s *session.Session) [][3]any {
	t.Helper()
	var out [][3]any
	for _, event := range eventsOf(s, session.EventToolResult) {
		data := decode[session.ToolResultData](t, event)
		code := any(nil)
		if data.Error != nil {
			code = data.Error.Code
		}
		var seqs any
		if len(event.SourceEventSeqs) > 0 {
			seqs = event.SourceEventSeqs
		}
		out = append(out, [3]any{string(data.Message.ToolCallID), code, seqs})
	}
	return out
}

// flatMessages renders a request's messages as the spec's flat history:
// `result:<id>` for tool messages, `call:<id>` for tool calls, `user:<text>`
// for user text.
func flatMessages(messages []llm.Message) []string {
	var out []string
	for _, message := range messages {
		if message.Role == llm.RoleTool {
			out = append(out, "result:"+string(message.ToolCallID))
			continue
		}
		for _, block := range message.Content {
			switch block.Type {
			case llm.BlockToolCall:
				out = append(out, "call:"+string(block.ID))
			case llm.BlockText:
				if message.Role == llm.RoleUser {
					out = append(out, "user:"+block.Text)
				}
			}
		}
	}
	return out
}

// "pairs outstanding requests after $phase fails and preserves committed
// results" (it.each execution-mode/prepare/complete).
func TestToolCallsPairsOutstandingRequestsAfterAStageFails(t *testing.T) {
	calls := func() []llm.StreamChunk {
		return multiToolCallResponse(
			callSpec{id: "c1", name: "p", args: map[string]any{"id": "1"}},
			callSpec{id: "c2", name: "p", args: map[string]any{"id": "2"}},
			callSpec{id: "c3", name: "p", args: map[string]any{"id": "3"}},
		)
	}
	for _, phase := range []string{"execution-mode", "prepare", "complete"} {
		t.Run(phase, func(t *testing.T) {
			adapter := newMockAdapter(chunksEntry(calls()), chunksEntry(textResponse("continued")))
			h := newHarness(t, adapter, nil)
			failure := errors.New(phase + " failed")
			var mu sync.Mutex
			var executed []string
			contentTool(t, h, "p", func(args map[string]any, exec *tools.ToolExecution) (string, error) {
				id, _ := args["id"].(string)
				mu.Lock()
				executed = append(executed, id)
				mu.Unlock()
				if id == "1" {
					exec.DeferContext(contextSourceMessage("committed context"))
				}
				return "done-" + id, nil
			})
			h.tools.Spec = &tools.ExecutionSpec{}
			switch phase {
			case "execution-mode":
				h.tools.Spec.ExecutionMode = func(pipeline *tools.ToolExecutionPipeline, input tools.ToolExecutionInput) (tools.ToolExecutionMode, error) {
					if input.CallID == "c2" {
						return tools.ToolExecutionMode{}, failure
					}
					return tools.ToolExecutionMode{Kind: tools.ModeExclusive}, nil
				}
			case "prepare":
				h.tools.Spec.Prepare = func(pipeline *tools.ToolExecutionPipeline, input tools.ToolExecutionInput) (tools.ScheduledToolPreparation, error) {
					if input.CallID == "c2" {
						return tools.ScheduledToolPreparation{}, failure
					}
					return pipeline.Prepare(input), nil
				}
			case "complete":
				h.tools.Spec.Complete = func(pipeline *tools.ToolExecutionPipeline, exec *tools.ToolExecution, outcome tools.ScheduledToolDispatch) (tools.ToolExecutionResult, error) {
					if exec.CallID == "c2" {
						return tools.ToolExecutionResult{}, failure
					}
					return pipeline.Complete(exec, outcome), nil
				}
			}
			a := h.create(t, "failure-"+phase, nil)
			send(t, a, "go")
			waitIdle(t, a)

			var wantExecuted []string
			wantCodes := []any{nil, session.ToolOutcomeUnknown, session.ToolNotStarted}
			if phase == "execution-mode" {
				wantExecuted = []string{"1"}
				wantCodes = []any{nil, session.ToolNotStarted, session.ToolNotStarted}
			} else if phase == "prepare" {
				wantExecuted = []string{"1"}
			} else {
				wantExecuted = []string{"1", "2"}
			}
			mu.Lock()
			gotExecuted := slices.Clone(executed)
			mu.Unlock()
			if !slices.Equal(gotExecuted, wantExecuted) {
				t.Fatalf("executed %v, want %v", gotExecuted, wantExecuted)
			}
			details := toolResultDetails(t, a.Session())
			if len(details) != 3 {
				t.Fatalf("results %v (%v)", details, eventTypes(a.Session()))
			}
			calls := eventsOf(a.Session(), session.EventToolCall)
			for index, want := range wantCodes {
				if details[index][1] != want {
					t.Fatalf("result %d code %v, want %v (all %v)", index, details[index][1], want, details)
				}
			}
			// c1 keeps its committed result and its call sequence.
			if details[0][1] != nil || len(calls) == 0 || !slices.Equal(details[0][2].([]session.SessionSeq), []session.SessionSeq{calls[0].Seq}) {
				t.Fatalf("c1 result %v", details[0])
			}
			// c2's recovery record follows the call it logged; the
			// execution-mode failure happens before c2 starts, so it has none.
			if phase == "execution-mode" {
				if details[1][2] != nil || len(calls) != 1 {
					t.Fatalf("c2 result %v, calls %d", details[1], len(calls))
				}
			} else if len(calls) < 2 || !slices.Equal(details[1][2].([]session.SessionSeq), []session.SessionSeq{calls[1].Seq}) {
				t.Fatalf("c2 result %v", details[1])
			}
			if details[2][2] != nil {
				t.Fatalf("c3 result %v", details[2])
			}
			first := eventsOf(a.Session(), session.EventToolResult)[0]
			c1 := decode[session.ToolResultData](t, first)
			if c1.Message.IsError != nil && *c1.Message.IsError {
				t.Fatalf("c1 is an error: %+v", c1)
			}
			if c1.Message.Content[0].Text != "done-1" {
				t.Fatalf("c1 content %+v", c1.Message.Content)
			}
			for _, event := range eventsOf(a.Session(), session.EventToolResult)[1:] {
				data := decode[session.ToolResultData](t, event)
				if data.Message.IsError == nil || !*data.Message.IsError {
					t.Fatalf("recovery result is not an error: %+v", data)
				}
			}
			reason := lastTurnEnd(t, a.Session())
			if reason.Kind != session.TurnEndError || reason.Error == nil || reason.Error.Code != "UNKNOWN" ||
				reason.Error.Message != failure.Error() {
				t.Fatalf("reason %+v", reason)
			}
			if types := eventTypes(a.Session()); types[len(types)-1] != "turn/end" || types[len(types)-2] != session.EventStepEnd {
				t.Fatalf("types %v", types)
			}

			// The next turn sees the committed result, the recovery records,
			// the deferred context and the new prompt, in order.
			h.tools.Spec = nil
			send(t, a, "continue")
			waitIdle(t, a)
			requests := adapter.Requests()
			if len(requests) != 2 {
				t.Fatalf("requests %d", len(requests))
			}
			want := []string{"user:go", "call:c1", "call:c2", "call:c3", "result:c1", "result:c2", "result:c3", "user:committed context", "user:continue"}
			if got := flatMessages(requests[1].Messages); !slices.Equal(got, want) {
				t.Fatalf("history %v, want %v", got, want)
			}
			if lastTurnEnd(t, a.Session()).Kind != session.TurnEndCompleted {
				t.Fatalf("second turn %+v", lastTurnEnd(t, a.Session()))
			}
			if n := len(eventsOf(a.Session(), session.EventToolResult)); n != 3 {
				t.Fatalf("results grew to %d", n)
			}
		})
	}
}

// "preserves the scheduler error when recording recovery results also fails".
func TestToolCallsPreservesTheSchedulerErrorWhenRecoveryRecordingFails(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(multiToolCallResponse(callSpec{id: "c1", name: "p", args: map[string]any{}})))
	h := newHarness(t, adapter, nil)
	failure := errors.New("prepare failed")
	recoveryFailure := errors.New("recovery result rejected")
	contentTool(t, h, "p", func(map[string]any, *tools.ToolExecution) (string, error) { return "unused", nil })
	h.tools.Spec = &tools.ExecutionSpec{Prepare: func(*tools.ToolExecutionPipeline, tools.ToolExecutionInput) (tools.ScheduledToolPreparation, error) {
		return tools.ScheduledToolPreparation{}, failure
	}}
	var mu sync.Mutex
	var reported []error
	if _, err := agent.OnError(h.root, func(p agent.ErrorPayload) error {
		mu.Lock()
		reported = append(reported, p.Error)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "recovery-result-failure", nil)
	// The recovery record refuses its append (DSH's throwing
	// `internal/dispatch` listener for `session/event`).
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventToolResult {
			return recoveryFailure
		}
		return nil
	})
	defer remove()

	send(t, a, "go")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 1 {
		t.Fatalf("reported %v", reported)
	}
	combined, ok := reported[0].(*AggregateError)
	if !ok || len(combined.Errors) != 2 || !errors.Is(combined.Errors[0], failure) || !errors.Is(combined.Errors[1], recoveryFailure) {
		t.Fatalf("combined %#v", reported[0])
	}
	if len(eventsOf(a.Session(), session.EventToolResult)) != 0 {
		t.Fatalf("results %v", eventTypes(a.Session()))
	}
	if lastTurnEnd(t, a.Session()).Kind != session.TurnEndError {
		t.Fatalf("reason %+v", lastTurnEnd(t, a.Session()))
	}
}

// "isolates pending requests from child agents and other sessions in the same
// scope".
func TestToolCallsIsolatesPendingRequestsBetweenAgents(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{id: "shared", name: "p", args: map[string]any{}},
			callSpec{id: "pending", name: "p", args: map[string]any{}},
		)),
		chunksEntry(multiToolCallResponse(callSpec{id: "shared", name: "p", args: map[string]any{}})),
		chunksEntry(textResponse("second agent done")),
	)
	h := newHarness(t, adapter, nil)
	enteredDispatch := make(chan struct{}, 1)
	releaseDispatch := make(chan struct{})
	contentTool(t, h, "p", func(map[string]any, *tools.ToolExecution) (string, error) { return "completed", nil })
	h.tools.Spec = &tools.ExecutionSpec{Dispatch: func(pipeline *tools.ToolExecutionPipeline, exec *tools.ToolExecution) (tools.ScheduledToolDispatch, error) {
		if exec.Agent != nil && exec.Agent.ID() == "first-agent" {
			select {
			case enteredDispatch <- struct{}{}:
			default:
			}
			<-releaseDispatch
			return tools.ScheduledToolDispatch{}, errors.New("first agent dispatch failed")
		}
		return pipeline.Dispatch(exec), nil
	}}
	first := h.create(t, "first-agent", nil)
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID: "second-agent", AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	second := handle.Agent
	send(t, first, "first")
	<-enteredDispatch
	send(t, second, "second")
	waitIdle(t, second)
	// A sibling Session in the same scope keeps its own history.
	if _, err := h.store.Create(first.Ctx(), "same-scope-session", nil); err != nil {
		t.Fatal(err)
	}
	close(releaseDispatch)
	waitIdle(t, first)

	details := toolResultDetails(t, first.Session())
	if len(details) != 2 || details[0][1] != session.ToolOutcomeUnknown || details[1][1] != session.ToolNotStarted {
		t.Fatalf("first results %v events %v reason %+v", details, eventTypes(first.Session()), lastTurnEnd(t, first.Session()))
	}
	calls := eventsOf(first.Session(), session.EventToolCall)
	if len(calls) != 1 || details[0][2] == nil || !slices.Equal(details[0][2].([]session.SessionSeq), []session.SessionSeq{calls[0].Seq}) {
		t.Fatalf("first shared result %v", details[0])
	}
	secondResults := eventsOf(second.Session(), session.EventToolResult)
	if len(secondResults) != 1 {
		t.Fatalf("second results %v", eventTypes(second.Session()))
	}
	shared := decode[session.ToolResultData](t, secondResults[0])
	if shared.Message.ToolCallID != "shared" || shared.Message.Content[0].Text != "completed" {
		t.Fatalf("second shared %+v", shared)
	}
	if lastTurnEnd(t, second.Session()).Kind != session.TurnEndCompleted {
		t.Fatalf("second turn %+v", lastTurnEnd(t, second.Session()))
	}
}

// "stops new dispatches and drains started bodies before surfacing the first
// failure".
func TestToolCallsDrainsStartedBodiesBeforeSurfacingTheFirstFailure(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(multiToolCallResponse(
		callSpec{id: "c1", name: "p", args: map[string]any{"id": "1"}},
		callSpec{id: "c2", name: "p", args: map[string]any{"id": "2"}},
		callSpec{id: "c3", name: "p", args: map[string]any{"id": "3"}},
	)))
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(3)})
	gated := newGatedTool(t, "p", true)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gated.releaseAll)
	schedulerError := errors.New("scheduler exploded")
	drainedError := errors.New("sibling failed while draining")
	rejectFirst := make(chan error)
	prepareGate := make(chan struct{})
	var gateOnce sync.Once
	releasePrepare := func() { gateOnce.Do(func() { close(prepareGate) }) }
	t.Cleanup(releasePrepare)
	var thirdPrepared sync.Mutex
	thirdEntered := false
	h.tools.Spec = &tools.ExecutionSpec{
		Prepare: func(pipeline *tools.ToolExecutionPipeline, input tools.ToolExecutionInput) (tools.ScheduledToolPreparation, error) {
			prepared := pipeline.Prepare(input)
			if input.CallID == "c3" {
				thirdPrepared.Lock()
				thirdEntered = true
				thirdPrepared.Unlock()
				<-prepareGate
			}
			return prepared, nil
		},
		Dispatch: func(pipeline *tools.ToolExecutionPipeline, exec *tools.ToolExecution) (tools.ScheduledToolDispatch, error) {
			if exec.CallID == "c1" {
				return tools.ScheduledToolDispatch{}, <-rejectFirst
			}
			// The real dispatch settles the gated body; the drain then fails.
			pipeline.Dispatch(exec)
			return tools.ScheduledToolDispatch{}, drainedError
		},
	}
	a := h.create(t, "scheduler-failure", nil)
	send(t, a, "go")
	waitFor(t, "the drained dispatch and the gated prepare", func() bool {
		thirdPrepared.Lock()
		entered := thirdEntered
		thirdPrepared.Unlock()
		return slices.Contains(gated.startedIDs(), "2") && entered
	})
	// The unbuffered hand-off proves c1's dispatch returned; the short pause
	// stands in for DSH's `setImmediate` turns that let the scheduler record
	// the rejection before it checks for one.
	rejectFirst <- schedulerError
	time.Sleep(20 * time.Millisecond)
	releasePrepare()

	startedBeforeDrain := gated.startedIDs()
	idleBeforeDrain := a.Status() == agent.StatusIdle
	if !slices.Equal(startedBeforeDrain, []string{"2"}) {
		t.Fatalf("started before drain %v", startedBeforeDrain)
	}
	if idleBeforeDrain {
		t.Fatal("the turn became idle before the started bodies drained")
	}
	if len(eventsOf(a.Session(), session.EventTurnEnd)) != 0 || len(eventsOf(a.Session(), session.EventToolResult)) != 0 {
		t.Fatalf("events before drain %v", eventTypes(a.Session()))
	}
	for _, id := range gated.pending() {
		gated.release(id)
	}
	waitIdle(t, a)

	if pending := gated.pending(); len(pending) != 0 {
		t.Fatalf("pending %v", pending)
	}
	details := toolResultDetails(t, a.Session())
	if len(details) != 3 {
		t.Fatalf("results %v events %v", details, eventTypes(a.Session()))
	}
	for index, want := range []any{session.ToolOutcomeUnknown, session.ToolOutcomeUnknown, session.ToolOutcomeUnknown} {
		if details[index][1] != want {
			t.Fatalf("result %d %v, want %v", index, details[index], want)
		}
	}
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError || reason.Error.Message != schedulerError.Error() {
		t.Fatalf("reason %+v message %q", reason, reason.Error.Message)
	}
}

// fakePtcRuntime is the spec's FakePtcRuntime: a runtime that never runs.
type fakePtcRuntime struct{ ptcruntime.BasePtcRuntime }

func (fakePtcRuntime) Language() string              { return "typescript" }
func (fakePtcRuntime) Isolation() string             { return "fake" }
func (fakePtcRuntime) ExecutionInstructions() string { return "" }
func (fakePtcRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	if request.TimeoutMs == nil {
		value := 120_000.0
		request.TimeoutMs = &value
	}
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}
func (fakePtcRuntime) Run(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	return ptcruntime.PtcRunResult{}, nil
}

// fakeRuntimePlugin provides a fake runtime as `ctx.ptcRuntime`.
type fakeRuntimePlugin struct{ runtime ptcruntime.PtcRuntime }

func (*fakeRuntimePlugin) Name() string { return "fake-ptc-runtime" }
func (p *fakeRuntimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, ptcruntime.Key, p.runtime)
	return err
}

// "denies a model-direct native-tool call under PTC mode: tool body never runs
// and session records UNKNOWN_TOOL".
func TestToolCallsDeniesANativeCallUnderPTCMode(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	adapter := newMockAdapter(chunksEntry(multiToolCallResponse(callSpec{
		id: "call-1", name: "write", args: map[string]any{"file_path": "/tmp/test", "content": "hello"},
	})))
	// The PTC root in place of the native one (DSH's ptcModeHarness): the wire
	// advertises `run_code` only, so a provider that emits a native call must
	// be denied.
	mount(t, root,
		pluginEntry{llm.Plugin{}, nil},
		pluginEntry{session.Plugin{}, nil},
		pluginEntry{sp.Plugin{}, nil},
		pluginEntry{&systemprompt.Plugin{}, map[string]any{"personaPrefix": ""}},
		pluginEntry{&tools.Plugin{}, nil},
		pluginEntry{&agent.Plugin{}, nil},
	)
	mount(t, root, pluginEntry{&fakeRuntimePlugin{runtime: fakePtcRuntime{}}, nil})
	ptc := &toolregistryptc.Plugin{}
	mount(t, root, pluginEntry{ptc, nil})
	h := &harness{root: root}
	h.llm, _ = cordis.Get(root, llm.Key)
	h.tools, _ = cordis.Get(root, tools.Key)
	h.agents, _ = cordis.Get(root, agent.Key)
	h.store, _ = cordis.Get(root, session.Key)
	h.adapter = adapter
	if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	mount(t, root, pluginEntry{&Plugin{}, map[string]any{"agents": []any{}}})
	h.loop, _ = cordis.Get(root, Key)
	if h.loop == nil {
		t.Fatal("agentLoop service missing")
	}

	toolInvoked := false
	contentTool(t, h, "write", func(map[string]any, *tools.ToolExecution) (string, error) {
		toolInvoked = true
		return "written", nil
	})
	a := h.create(t, "code-native", nil)
	send(t, a, "write a file")
	waitIdle(t, a)

	if toolInvoked {
		t.Fatal("the denied native tool body ran")
	}
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 1 {
		t.Fatalf("results %v", eventTypes(a.Session()))
	}
	data := decode[session.ToolResultData](t, results[0])
	if data.Error == nil || data.Error.Name != "ToolNotFoundError" || data.Error.Code != "UNKNOWN_TOOL" {
		t.Fatalf("result %+v", data.Error)
	}
}
