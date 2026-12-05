// Port of DSH packages/interaction/tool-ask-user/tests/tool-ask-user.spec.ts.

package toolaskuser

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// --- harness ---

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

type world struct {
	ctx    cordis.Context
	agents *coreagent.AgentRegistry
	tools  *tools.ToolsService
	fiber  *cordis.Fiber
}

// base mounts everything but the tool row.
func base(t *testing.T) *world {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, sessionprojection.Plugin{}, nil)
	agents, err := agenttest.Mount(root)
	if err != nil {
		t.Fatal(err)
	}
	mount(t, root, &systemprompt.Plugin{}, nil)
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	mount(t, root, &userquestions.Plugin{}, nil)
	service, _ := cordis.Get(root, tools.Key)
	return &world{ctx: root, agents: agents, tools: service}
}

// setup is the spec's `setup(config = { mode: 'timed', timeout: -1 })`.
func setup(t *testing.T, config ...map[string]any) *world {
	t.Helper()
	w := base(t)
	value := map[string]any{"mode": "timed", "timeout": -1}
	if len(config) > 0 {
		value = config[0]
	}
	w.fiber = mount(t, w.ctx, &Plugin{}, value)
	return w
}

func (w *world) schema(t *testing.T) llm.ToolSchema {
	t.Helper()
	definition, err := w.tools.Get(ToolName, nil)
	if err != nil || definition == nil {
		t.Fatalf("no %s: %v", ToolName, err)
	}
	schema, err := tools.ProjectToolSchema(definition, true)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func (w *world) schemaJSON(t *testing.T) string {
	raw, err := json.Marshal(w.schema(t))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// execute is executeToolFixture: one call through the real pipeline.
func (w *world) execute(t *testing.T, callID, arguments string, agent coreagent.Agent, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	pipeline, err := tools.NewToolExecutionPipeline(w.ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return w.tools.Get(name, viewing)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared := pipeline.Prepare(tools.ToolExecutionInput{
		CallID: llm.ToolCallID(callID), Name: ToolName, Arguments: json.RawMessage(arguments), Agent: agent, Signal: signal,
	})
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

func text(t *testing.T, result tools.ToolExecutionResult) string {
	t.Helper()
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("content %+v", result.Content)
	}
	return result.Content[0].Text
}

func expectSuccess(t *testing.T, result tools.ToolExecutionResult, want string) {
	t.Helper()
	if result.IsError || text(t, result) != want {
		t.Fatalf("result %+v, want %s", result, want)
	}
}

func expectFailure(t *testing.T, result tools.ToolExecutionResult, name, code string) {
	t.Helper()
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Name != name || result.Error.Info.Code != code {
		t.Fatalf("result %+v (error %+v), want %s/%s", result, result.Error, name, code)
	}
}

type recorder struct {
	mu   sync.Mutex
	seen []userquestions.AskUserQuestionRequest
}

func (r *recorder) all() []userquestions.AskUserQuestionRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]userquestions.AskUserQuestionRequest{}, r.seen...)
}

func answerWith(t *testing.T, w *world, answer func(req userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error)) (*recorder, *cordis.Disposer) {
	t.Helper()
	r := &recorder{}
	disposer, err := userquestions.OnRequest(w.ctx, func(_ context.Context, req userquestions.AskUserQuestionRequestEvent, _ func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
		r.mu.Lock()
		r.seen = append(r.seen, req)
		r.mu.Unlock()
		return answer(req)
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, disposer
}

func answers(items ...userquestions.AskUserQuestionAnswerItem) func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
	return func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{Answers: items}, nil
	}
}

func item(id string, selected []string, custom ...string) userquestions.AskUserQuestionAnswerItem {
	out := userquestions.AskUserQuestionAnswerItem{ID: id, Selected: selected}
	if len(custom) > 0 {
		out.Custom = &custom[0]
	}
	return out
}

func (w *world) enter(t *testing.T, id string, origin session.SessionOrigin) *agenttest.Stub {
	t.Helper()
	agent := agenttest.New(w.ctx, id, origin)
	if _, err := w.agents.Enter(agent); err != nil {
		t.Fatal(err)
	}
	return agent
}

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

const continueQuestion = `{"questions":[{"id":"continue","question":"Continue?"}]}`

// --- tests ---

func TestKeepsTheBlockingLegacyToolWithoutConfig(t *testing.T) {
	w := base(t)
	if err := Apply(w.ctx, Config{}); err != nil {
		t.Fatal(err)
	}
	schema := w.schemaJSON(t)
	if strings.Contains(schema, `"timeout"`) || !strings.Contains(schema, "Ask the user a concise question") {
		t.Fatal(schema)
	}
}

func TestRegistersTheTimedToolOnlyWhenTheRowOptsIn(t *testing.T) {
	w := setup(t, map[string]any{"mode": "timed"})
	schema := w.schemaJSON(t)
	if !strings.Contains(schema, `"timeout":{"type":"integer"`) || !strings.Contains(schema, "pending") ||
		!strings.Contains(schema, "Wait seconds for the entire batch (default 120)") {
		t.Fatal(schema)
	}
}

func TestFallsBackTo120SecondsOnADirectTimedApply(t *testing.T) {
	w := base(t)
	if err := Apply(w.ctx, Config{Mode: ModeTimed}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.schemaJSON(t), "Wait seconds for the entire batch (default 120)") {
		t.Fatal(w.schemaJSON(t))
	}
}

func TestReturnsTheAnswerBatchInsideTheConfiguredWait(t *testing.T) {
	w := setup(t, map[string]any{"mode": "timed", "timeout": 30})
	answerWith(t, w, answers(item("continue", []string{"yes"})))
	agent := w.enter(t, "timed-in-time", "")
	result := w.execute(t, "ask-in-time", continueQuestion, agent, nil)
	expectSuccess(t, result, `{"answers":[{"id":"continue","selected":["yes"]}]}`)
}

func TestDescribesTheConfiguredDefaultTimeout(t *testing.T) {
	w := setup(t, map[string]any{"mode": "timed", "timeout": 45})
	schema := w.schemaJSON(t)
	if !strings.Contains(schema, "Wait seconds for the entire batch (default 45); omit unless the user specifies a duration. Use -1 only when an answer is required before proceeding.") ||
		strings.Contains(schema, "(default 120)") {
		t.Fatal(schema)
	}
}

func TestRegistersAModelFacingToolSchema(t *testing.T) {
	w := setup(t)
	schema := w.schema(t)
	var parameters struct {
		Type       string   `json:"type"`
		Required   []string `json:"required"`
		Properties struct {
			Questions struct {
				Type  string `json:"type"`
				Items struct {
					Properties map[string]struct {
						Type  string `json:"type"`
						Items struct {
							Properties map[string]struct {
								Type string `json:"type"`
							} `json:"properties"`
						} `json:"items"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"questions"`
			Timeout struct {
				Type string `json:"type"`
			} `json:"timeout"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	if schema.Name != ToolName || parameters.Type != "object" || parameters.Properties.Questions.Type != "array" ||
		parameters.Properties.Timeout.Type != "integer" || !reflect.DeepEqual(parameters.Required, []string{"questions"}) {
		t.Fatalf("%s", schema.Parameters)
	}
	props := parameters.Properties.Questions.Items.Properties
	for name, typ := range map[string]string{"id": "string", "question": "string", "header": "string", "options": "array", "multi_select": "boolean"} {
		if props[name].Type != typ {
			t.Fatalf("%s: %s", name, schema.Parameters)
		}
	}
	options := props["options"].Items.Properties
	if options["label"].Type != "string" || options["description"].Type != "string" || len(options) != 2 {
		t.Fatalf("%s", schema.Parameters)
	}
	if !strings.Contains(schema.Description, SkippedAnswerGuidance) {
		t.Fatal(schema.Description)
	}
}

func headerEvent(t *testing.T, seq int, schemas ...llm.ToolSchema) session.SessionEvent {
	t.Helper()
	data := `{"header":{"config":{"provider":"deepseek-official","model":"deepseek-v4-flash"},"tools":` + jsonOf(t, schemas) + `},"reason":"initial"}`
	return event(t, seq, session.EventRequestHeader, data)
}

func event(t *testing.T, seq int, typ, raw string) session.SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return session.SessionEvent{Type: typ, Seq: session.SessionSeq(seq), Time: int64(seq), Data: value}
}

func askedEvent(t *testing.T, seq int, callID, arguments string) session.SessionEvent {
	return event(t, seq, session.EventToolCall, jsonOf(t, session.ToolCallData{Turn: 1, Step: 1, CallID: llm.ToolCallID(callID), Name: ToolName, Arguments: arguments}))
}

func resultedEvent(t *testing.T, seq int, callID, text string) session.SessionEvent {
	message := llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: llm.ToolCallID(callID), Content: []llm.ContentBlock{llm.TextBlock(text)}})
	return event(t, seq, session.EventToolResult, jsonOf(t, session.ToolResultData{Turn: 1, Step: 1, Message: message}))
}

func TestCordisSelectsTheExactLegacyBlockingTool(t *testing.T) {
	w := setup(t, map[string]any{"mode": "legacy"})
	seen, first := answerWith(t, w, answers(item("continue", []string{"yes"})))
	all, err := w.tools.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, definition := range all {
		if definition.Name == ToolName {
			count++
		}
	}
	schema := w.schema(t)
	if count != 1 || schema.Description != "Ask the user a concise question when you need confirmation, a choice, or missing information before proceeding. "+
		"An answer item with empty selected and no custom means the user skipped that question: continue without it, do not ask it again, and do not treat the skip as permission." ||
		!strings.Contains(string(schema.Parameters), `"description":"Questions to ask the user before continuing."`) ||
		strings.Contains(string(schema.Parameters), `"timeout"`) {
		t.Fatalf("%d %s", count, jsonOf(t, schema))
	}
	// The projection tells the two tools apart by this schema alone.
	if userquestions.IsTimedAskUserQuestionSchema(schema.Name, schema.Parameters) {
		t.Fatal("legacy schema reads as timed")
	}
	folded := userquestions.FoldUserQuestions([]session.SessionEvent{
		headerEvent(t, 0, schema),
		askedEvent(t, 1, "ask-legacy", continueQuestion),
	})
	if got := jsonOf(t, folded); got != `{"active":[],"settled":[]}` {
		t.Fatal(got)
	}

	result := w.execute(t, "ask-legacy", continueQuestion, nil, nil)
	expectSuccess(t, result, `{"answers":[{"id":"continue","selected":["yes"]}]}`)
	if string(result.Value) != `{"answers":[{"id":"continue","selected":["yes"]}]}` {
		t.Fatal(string(result.Value))
	}
	request := seen.all()[0]
	if request.Wait != nil || request.Agent != nil || jsonOf(t, request.Questions) != `[{"id":"continue","question":"Continue?"}]` {
		t.Fatalf("%+v", request)
	}

	// Every optional field crosses the seam exactly; a custom answer comes back verbatim.
	first.Dispose()
	seen, _ = answerWith(t, w, answers(item("pkg", []string{}, "bun")))
	agent := w.enter(t, "legacy-agent", "")
	detailed := w.execute(t, "ask-legacy-detailed", `{"questions":[{"id":"pkg","question":"Which package manager?","header":"Setup","multi_select":false,"options":[{"label":"pnpm (Recommended)","description":"Workspace default."},{"label":"npm"}]}]}`, agent, nil)
	request = seen.all()[0]
	if request.Agent != coreagent.Agent(agent) ||
		jsonOf(t, request.Questions) != `[{"id":"pkg","question":"Which package manager?","header":"Setup","options":[{"label":"pnpm (Recommended)","description":"Workspace default."},{"label":"npm"}],"multiSelect":false}]` {
		t.Fatalf("%+v %s", request, jsonOf(t, request.Questions))
	}
	expectSuccess(t, detailed, `{"answers":[{"id":"pkg","selected":[],"custom":"bun"}]}`)
}

func TestAsksTheProviderKeyedByTheCall(t *testing.T) {
	w := setup(t)
	seen, _ := answerWith(t, w, answers(item("pkg", []string{"pnpm"})))
	result := w.execute(t, "ask-1", `{"questions":[{"id":"pkg","question":"Which package manager should I use?","options":[{"label":"pnpm","description":"Use pnpm workspaces."}]}]}`, nil, nil)
	expectSuccess(t, result, `{"answers":[{"id":"pkg","selected":["pnpm"]}]}`)
	request := seen.all()[0]
	if jsonOf(t, request.Questions) != `[{"id":"pkg","question":"Which package manager should I use?","options":[{"label":"pnpm","description":"Use pnpm workspaces."}]}]` ||
		request.Wait == nil || request.Wait.CallID != "ask-1" || request.Wait.Timed {
		t.Fatalf("%+v", request)
	}
}

func TestPassesRecommendedOptionLabelsThrough(t *testing.T) {
	w := setup(t)
	seen, _ := answerWith(t, w, answers(item("pkg", []string{"pnpm (Recommended)"})))
	w.execute(t, "ask-recommended", `{"questions":[{"id":"pkg","question":"Which package manager should I use?","options":[{"label":"pnpm (Recommended)"},{"label":"npm"}]}]}`, nil, nil)
	if got := jsonOf(t, seen.all()[0].Questions[0].Options); got != `[{"label":"pnpm (Recommended)"},{"label":"npm"}]` {
		t.Fatal(got)
	}
}

func TestProjectsCustomAnswersAndMultiSelectChoices(t *testing.T) {
	w := setup(t)
	answerWith(t, w, answers(
		item("targets", []string{"tests", "docs"}, "release notes"),
		item("labels-only", []string{"tests"}),
		item("notes", []string{}, "ship today"),
		item("optional", []string{}),
	))
	result := w.execute(t, "ask-multi", `{"questions":[`+
		`{"id":"targets","question":"What should I update?","options":[{"label":"tests"},{"label":"docs"}],"multi_select":true},`+
		`{"id":"labels-only","question":"Which labels should I keep?","options":[{"label":"tests"},{"label":"docs"}],"multi_select":true},`+
		`{"id":"notes","question":"Any note?"},{"id":"optional","question":"Anything else?"}]}`, nil, nil)
	want := `{"answers":[{"id":"targets","selected":["tests","docs"],"custom":"release notes"},{"id":"labels-only","selected":["tests"]},{"id":"notes","selected":[],"custom":"ship today"},{"id":"optional","selected":[]}]}`
	expectSuccess(t, result, want)
	if string(result.Value) != want {
		t.Fatal(string(result.Value))
	}
}

func TestPassesTheToolSignalToTheRequest(t *testing.T) {
	w := setup(t)
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	var followed bool
	answerWith(t, w, func(req userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		// The request signal is the call's (pipeline-fused) signal: it
		// follows the caller's cancellation.
		cancel(errors.New("caller stopped"))
		followed = req.Signal != nil && req.Signal.Err() != nil
		return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{item("continue", []string{"ok"})}}, nil
	})
	w.execute(t, "ask-2", continueQuestion, nil, signal)
	if !followed {
		t.Fatal("request signal does not follow the tool signal")
	}
}

func TestPassesHeaderAndAResumedRuntimeRoot(t *testing.T) {
	w := setup(t)
	seen, _ := answerWith(t, w, answers(item("continue", []string{"ok"})))
	agent := w.enter(t, "resumed-root", "")
	result := w.execute(t, "ask-3", `{"questions":[{"id":"continue","header":"Confirm","question":"Continue?"}]}`, agent, nil)
	expectSuccess(t, result, `{"answers":[{"id":"continue","selected":["ok"]}]}`)
	request := seen.all()[0]
	if jsonOf(t, request.Questions) != `[{"id":"continue","question":"Continue?","header":"Confirm"}]` || request.Agent.ID() != agent.ID() {
		t.Fatalf("%+v", request)
	}
}

func TestReportsPendingWhenTheClientSettlesTheDeadline(t *testing.T) {
	w := setup(t, map[string]any{"mode": "timed", "timeout": 1})
	seen, _ := answerWith(t, w, func(userquestions.AskUserQuestionRequest) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("client countdown ended", userquestions.CodeAskTimedOut, nil)
	})
	agent := w.enter(t, "timed-root", "")
	settled := w.execute(t, "ask-timeout", continueQuestion, agent, nil)
	request := seen.all()[0]
	if request.Wait == nil || request.Wait.CallID != "ask-timeout" || !request.Wait.Timed {
		t.Fatalf("%+v", request)
	}
	if settled.IsError || !strings.HasPrefix(string(settled.Value), `{"pending":true,"callId":"ask-timeout"`) {
		t.Fatalf("%+v %s", settled, settled.Value)
	}
	content := text(t, settled)
	var payload map[string]any
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 3 || payload["pending"] != true || payload["callId"] != "ask-timeout" ||
		!strings.Contains(payload["message"].(string), "This is pending, not a skipped answer.") {
		t.Fatal(content)
	}
	if !strings.Contains(content, "No answer batch arrived before the timeout.") || !strings.Contains(content, "Do not treat this as permission.") {
		t.Fatal(content)
	}
	schema := w.schema(t)
	if !userquestions.IsTimedAskUserQuestionSchema(schema.Name, schema.Parameters) {
		t.Fatal("timed schema not recognised")
	}
	folded := userquestions.FoldUserQuestions([]session.SessionEvent{
		headerEvent(t, 0, schema),
		askedEvent(t, 1, "ask-timeout", continueQuestion),
		resultedEvent(t, 2, "ask-timeout", content),
	})
	if got := jsonOf(t, folded.Active); got != `[{"callId":"ask-timeout","questions":[{"id":"continue","question":"Continue?"}],"state":"continued"}]` {
		t.Fatal(got)
	}
}

func TestHoldsAnUnclaimedTimedQuestionUntilTheDeadline(t *testing.T) {
	w := setup(t, map[string]any{"mode": "timed", "timeout": 1})
	agent := w.enter(t, "timed-unclaimed", "")
	started := time.Now()
	result := w.execute(t, "ask-unclaimed", continueQuestion, agent, nil)
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond {
		t.Fatalf("settled after %v", elapsed)
	}
	if result.IsError || !strings.HasPrefix(string(result.Value), `{"pending":true,"callId":"ask-unclaimed"`) {
		t.Fatalf("%+v", result)
	}
}

func TestRequiresALiveAgentForTheTimedPath(t *testing.T) {
	w := setup(t, map[string]any{"mode": "timed"})
	result := w.execute(t, "ask-no-agent", continueQuestion, nil, nil)
	expectFailure(t, result, "ToolContextUnavailableError", "TOOL_CONTEXT_UNAVAILABLE")
	if text(t, result) != "Error: timed questions require a live agent" {
		t.Fatal(text(t, result))
	}
}

func TestRejectsInvalidTimeouts(t *testing.T) {
	for _, timeout := range []string{"0", "1.5", "2147484"} {
		w := setup(t)
		result := w.execute(t, "ask-invalid-"+timeout, `{"questions":[{"id":"continue","question":"Continue?"}],"timeout":`+timeout+`}`, nil, nil)
		expectFailure(t, result, "ToolArgsError", "INVALID_ARGS")
		if !regexp.MustCompile(`(?i)timeout.*integer`).MatchString(text(t, result)) {
			t.Fatalf("%s: %s", timeout, text(t, result))
		}
	}
}

func TestRejectsDuplicateQuestionIDsBeforeDispatch(t *testing.T) {
	w := setup(t)
	seen, _ := answerWith(t, w, answers())
	result := w.execute(t, "ask-duplicate-ids", `{"questions":[{"id":"scope","question":"Choose a scope."},{"id":"scope","question":"Confirm the scope."}],"timeout":-1}`, nil, nil)
	expectFailure(t, result, "ToolArgsError", "INVALID_ARGS")
	if text(t, result) != `Error: invalid arguments: question id "scope" must be unique within this call` || len(seen.all()) != 0 {
		t.Fatal(text(t, result))
	}
}

func TestAllowsSeparateTimedCallsToReuseAQuestionID(t *testing.T) {
	w := setup(t)
	seen, _ := answerWith(t, w, answers(item("scope", []string{"Tools"})))
	for _, callID := range []string{"first-scope", "second-scope"} {
		if result := w.execute(t, callID, `{"questions":[{"id":"scope","question":"Choose a scope."}],"timeout":-1}`, nil, nil); result.IsError {
			t.Fatalf("%+v", result)
		}
	}
	if len(seen.all()) != 2 {
		t.Fatal(len(seen.all()))
	}
}

func TestReturnsStructuredUserQuestionsErrors(t *testing.T) {
	w := setup(t)
	expectFailure(t, w.execute(t, "ask-no-provider", continueQuestion, nil, nil), userquestions.ErrorName, userquestions.CodeNoProvider)
}

func TestRejectsALiveSubagentWithDelegatedCaller(t *testing.T) {
	w := setup(t)
	seen, _ := answerWith(t, w, answers(item("continue", []string{"ok"})))
	w.enter(t, "root", "")
	child := w.enter(t, "child", session.OriginSubagent)
	result := w.execute(t, "ask-delegated", continueQuestion, child, nil)
	expectFailure(t, result, userquestions.ErrorName, userquestions.CodeDelegatedCaller)
	if text(t, result) != "Error: human interaction is unavailable while the calling agent is owned by another live agent; include the unresolved question or decision in the child agent's final result" {
		t.Fatal(text(t, result))
	}
	if len(seen.all()) != 0 {
		t.Fatal("answerer was asked")
	}
}

func TestReturnsAStructuredErrorForEmptyBatches(t *testing.T) {
	w := setup(t)
	expectFailure(t, w.execute(t, "ask-empty", `{"questions":[]}`, nil, nil), userquestions.ErrorName, userquestions.CodeEmptyQuestions)
}

func TestUnregistersTheToolWhenItsFiberIsDisposed(t *testing.T) {
	w := base(t)
	fiber := mount(t, w.ctx, &Plugin{}, nil)
	if definition, _ := w.tools.Get(ToolName, nil); definition == nil {
		t.Fatal("not registered")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if definition, _ := w.tools.Get(ToolName, nil); definition != nil {
		t.Fatal("still registered")
	}
}

func TestInvalidRowConfigFailsActivation(t *testing.T) {
	root := base(t).ctx
	fiber, err := root.Plugin(&Plugin{}, map[string]any{"mode": "timed", "timeout": 0})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("timeout 0 accepted")
	}
}
