// Port of DSH packages/todo/tool-todo/tests/{tool-todo,projection,
// todo-reminder,loader-composition}.spec.ts (the cases with a Go
// counterpart; the agent-loop driven cases are listed in PARITY.md).

package tooltodo

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

type bench struct {
	root  cordis.Context
	tools *tools.ToolsService
	store *session.SessionStore
	sp    *sp.SessionProjectionRegistry
	fiber *cordis.Fiber
}

func mountPlugins(t *testing.T, root cordis.Context, plugins ...cordis.Plugin) {
	t.Helper()
	for _, plugin := range plugins {
		var config cordis.Value
		if _, ok := plugin.(*systemprompt.Plugin); ok {
			config = map[string]any{"includeHarnessIdentity": false}
		}
		fiber, err := root.Plugin(plugin, config)
		if err != nil {
			t.Fatalf("%s: %v", plugin.Name(), err)
		}
		if fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
		}
	}
}

func newBench(t *testing.T, config map[string]any) *bench {
	t.Helper()
	b := baseBench(t)
	if config != nil {
		b.fiber = b.load(t, config)
	}
	return b
}

func baseBench(t *testing.T) *bench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugins(t, root, session.Plugin{}, sp.Plugin{}, &systemprompt.Plugin{}, &tools.Plugin{}, toolregistrynative.Plugin{}, &coreagent.Plugin{})
	b := &bench{root: root}
	b.tools, _ = cordis.Get(root, tools.Key)
	b.store, _ = cordis.Get(root, session.Key)
	b.sp, _ = cordis.Get(root, sp.Key)
	return b
}

func (b *bench) load(t *testing.T, config map[string]any) *cordis.Fiber {
	t.Helper()
	fiber, err := b.root.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	return fiber
}

func (b *bench) agent(t *testing.T, id string) (*agenttest.Stub, cordis.Context) {
	t.Helper()
	s, err := b.store.Create(b.root, session.SessionID(id), nil)
	if err != nil {
		t.Fatal(err)
	}
	stub := agenttest.WithSession(b.root, s)
	scoped, err := scope.CreateScope(b.root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	return stub, scoped.Ctx
}

var callCounter int

func (b *bench) call(t *testing.T, args string, agent coreagent.Agent) tools.ToolExecutionResult {
	t.Helper()
	callCounter++
	input := tools.ToolBatchInput{
		Signal: context.Background(),
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID("call-" + string(rune('a'+callCounter%26))), Name: TodoWriteToolName, Arguments: args}},
		Agent:  agent,
	}
	result, err := b.tools.Execute(input)
	if err != nil {
		t.Fatal(err)
	}
	return result.Results[0].Result
}

func text(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

func lastWrite(t *testing.T, s *session.Session) ([]TodoItem, bool) {
	t.Helper()
	events := s.Events()
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type == EventTodoWrite {
			data, err := session.DecodeData[TodoWriteData](events[index])
			if err != nil {
				t.Fatal(err)
			}
			return data.Todos, true
		}
	}
	return nil, false
}

func (b *bench) definition(t *testing.T) *tools.ToolDefinition {
	t.Helper()
	all, err := b.tools.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, definition := range all {
		if definition.Name == TodoWriteToolName {
			return definition
		}
	}
	return nil
}

var parallelOn = map[string]any{"allowParallelInProgress": true}

func TestRegistersTodoWriteSchema(t *testing.T) {
	b := newBench(t, parallelOn)
	definition := b.definition(t)
	if definition == nil {
		t.Fatal("todo_write is not registered")
	}
	var schema struct {
		Properties map[string]struct {
			Type  string `json:"type"`
			Items struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(definition.Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	todos, ok := schema.Properties["todos"]
	if len(schema.Properties) != 1 || !ok || todos.Type != "array" {
		t.Fatalf("%s", definition.Parameters)
	}
	if len(todos.Items.Properties) != 2 || !reflect.DeepEqual(todos.Items.Properties["status"].Enum, []string{"pending", "in_progress", "completed"}) {
		t.Fatalf("%s", definition.Parameters)
	}
}

func TestAppendsWholeListAndCounts(t *testing.T) {
	b := newBench(t, parallelOn)
	agent, _ := b.agent(t, "writer")
	result := b.call(t, `{"todos":[{"content":"plan","status":"in_progress"},{"content":"build","status":"pending"}]}`, agent)
	if result.IsError {
		t.Fatal(text(result))
	}
	if string(result.Value) != `{"todos":[{"content":"plan","status":"in_progress"},{"content":"build","status":"pending"}],"counts":{"pending":1,"inProgress":1,"completed":0}}` {
		t.Fatalf("%s", result.Value)
	}
	if !strings.Contains(text(result), "1 pending, 1 in progress, 0 completed") {
		t.Fatal(text(result))
	}
	todos, _ := lastWrite(t, agent.Session())
	if !reflect.DeepEqual(todos, []TodoItem{{"plan", StatusInProgress}, {"build", StatusPending}}) {
		t.Fatal(todos)
	}
}

func TestStoresTrimmedContentAndLastWriteWins(t *testing.T) {
	b := newBench(t, parallelOn)
	agent, _ := b.agent(t, "trim")
	b.call(t, `{"todos":[{"content":"  plan the work  ","status":"pending"}]}`, agent)
	todos, _ := lastWrite(t, agent.Session())
	if !reflect.DeepEqual(todos, []TodoItem{{"plan the work", StatusPending}}) {
		t.Fatal(todos)
	}
	b.call(t, `{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"in_progress"}]}`, agent)
	todos, _ = lastWrite(t, agent.Session())
	if !reflect.DeepEqual(todos, []TodoItem{{"a", StatusCompleted}, {"b", StatusInProgress}}) {
		t.Fatal(todos)
	}
}

func TestRejectsMalformedArguments(t *testing.T) {
	b := newBench(t, parallelOn)
	agent, _ := b.agent(t, "bad")
	for _, args := range []string{`{"todos":[{"content":"x","status":"doing"}]}`, `{"todos":"nope"}`} {
		if result := b.call(t, args, agent); !result.IsError {
			t.Fatalf("%s accepted", args)
		}
	}
	cases := []struct{ args, fragment string }{
		{`{"todos":[{"content":"   ","status":"pending"}]}`, "non-empty"},
		{`{"todos":[{"content":"dup","status":"pending"},{"content":"dup","status":"completed"}]}`, "duplicate"},
		{`{"todos":[{"content":"a","status":"pending","children":[]}]}`, "not a declared property"},
	}
	for _, c := range cases {
		result := b.call(t, c.args, agent)
		if !result.IsError || !strings.Contains(text(result), c.fragment) {
			t.Fatalf("%s: %s", c.args, text(result))
		}
		if result.Error == nil || result.Error.Info == nil || *result.Error.Info != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
			t.Fatalf("%s: %+v", c.args, result.Error)
		}
	}
}

const parallelArgs = `{"todos":[{"content":"run subagent a","status":"in_progress"},{"content":"run subagent b","status":"in_progress"}]}`

func TestAllowParallelInProgress(t *testing.T) {
	parallel := newBench(t, parallelOn)
	agent, _ := parallel.agent(t, "parallel")
	result := parallel.call(t, `{"todos":[{"content":"run subagent a","status":"in_progress"},{"content":"run subagent b","status":"in_progress"},{"content":"merge results","status":"pending"}]}`, agent)
	if result.IsError || !strings.Contains(string(result.Value), `"counts":{"pending":1,"inProgress":2,"completed":0}`) {
		t.Fatalf("%s %s", result.Value, text(result))
	}
	description := parallel.definition(t).Description
	if !strings.Contains(description, "several only when work runs in parallel") || strings.Contains(description, "exactly one") {
		t.Fatal(description)
	}

	single := newBench(t, map[string]any{"allowParallelInProgress": false})
	owner, _ := single.agent(t, "single-active")
	result = single.call(t, parallelArgs, owner)
	if !result.IsError || !strings.Contains(text(result), "at most one task may be in_progress") {
		t.Fatal(text(result))
	}
	if *result.Error.Info != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatal(result.Error.Info)
	}
	if _, wrote := lastWrite(t, owner.Session()); wrote {
		t.Fatal("a rejected call reached the log")
	}
	if result := single.call(t, `{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"pending"}]}`, owner); result.IsError {
		t.Fatal(text(result))
	}
	description = single.definition(t).Description
	if !strings.Contains(description, "keep exactly one todo `in_progress`") || strings.Contains(description, "several only") {
		t.Fatal(description)
	}
}

func TestRejectsNonAgentCaller(t *testing.T) {
	b := newBench(t, parallelOn)
	result := b.call(t, `{"todos":[{"content":"a","status":"pending"}]}`, nil)
	if !result.IsError || !strings.Contains(text(result), "owning agent session") {
		t.Fatal(text(result))
	}
	if *result.Error.Info != (tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"}) {
		t.Fatal(result.Error.Info)
	}
}

func TestPresentsCallWithRawInput(t *testing.T) {
	b := newBench(t, parallelOn)
	view := b.definition(t).PresentCall(json.RawMessage(`{"todos":[{"content":"a","status":"pending"}]}`))
	encoded, _ := json.Marshal(view)
	if string(encoded) != `{"card":"generic","title":"Update todo list","kind":"other","rawInput":[{"content":"a","status":"pending"}]}` {
		t.Fatalf("%s", encoded)
	}
}

func TestUnregistersOnDispose(t *testing.T) {
	b := newBench(t, parallelOn)
	if b.definition(t) == nil {
		t.Fatal("missing")
	}
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if b.definition(t) != nil {
		t.Fatal("todo_write survived disposal")
	}
}

func seedMessage(t *testing.T, s *session.Session) {
	t.Helper()
	appendEvent(t, s, session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hi")}, llm.MessageSource{Kind: llm.SourceUser}))
}

func appendEvent(t *testing.T, s *session.Session, eventType string, data any) {
	t.Helper()
	var surface *session.SurfaceIntent
	if eventType == session.EventUserMessage || eventType == session.EventAssistantMessage {
		surface = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	if _, err := s.Append(eventType, data, surface); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) todosView(t *testing.T, s *session.Session) (string, bool) {
	t.Helper()
	snapshot, err := b.sp.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if int(snapshot.AsOfSeq) != int(s.Seq())-1 {
		t.Fatalf("asOfSeq %d at seq %d", snapshot.AsOfSeq, s.Seq())
	}
	value, ok := snapshot.Values[ProjectionKey]
	encoded, _ := json.Marshal(value)
	return string(encoded), ok
}

func TestTodosProjection(t *testing.T) {
	b := newBench(t, parallelOn)
	agent, _ := b.agent(t, "projection")
	s := agent.Session()
	seedMessage(t, s)
	if view, ok := b.todosView(t, s); !ok || view != "null" {
		t.Fatal(view, ok)
	}
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1})
	appendEvent(t, s, EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"a", StatusPending}}})
	appendEvent(t, s, EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"a", StatusCompleted}, {"b", StatusInProgress}}})
	if view, _ := b.todosView(t, s); view != `[{"content":"a","status":"completed"},{"content":"b","status":"in_progress"}]` {
		t.Fatal(view)
	}
	appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}})
	if view, _ := b.todosView(t, s); view != `[{"content":"a","status":"completed"},{"content":"b","status":"in_progress"}]` {
		t.Fatal(view)
	}
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 2})
	if view, _ := b.todosView(t, s); view != "null" {
		t.Fatal(view)
	}
	if contains(b.sp.SummaryKeys(), ProjectionKey) {
		t.Fatal("todos must be excluded from session summaries")
	}
}

func contains(set sp.ProjectionKeySelection, key string) bool { _, ok := set[key]; return ok }

func TestTodosKeyFollowsComposition(t *testing.T) {
	b := newBench(t, nil)
	agent, _ := b.agent(t, "hmr")
	seedMessage(t, agent.Session())
	if _, ok := b.todosView(t, agent.Session()); ok {
		t.Fatal("todos without tool-todo")
	}
	fiber := b.load(t, parallelOn)
	if view, ok := b.todosView(t, agent.Session()); !ok || view != "null" {
		t.Fatal(view)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.todosView(t, agent.Session()); ok {
		t.Fatal("todos survived disposal")
	}
}

// --- reminders ---

var reminderPrefixText = strings.Join([]string{
	"<system-reminder>",
	"An open task list has remained unchanged while the work continued. Reconcile it with actual " +
		"progress before proceeding when the list is still useful. Invoke `todo_write` with `todos` set " +
		"to the entire replacement array: move finished work to `completed` as soon as it finishes, " +
		"mark work currently underway `in_progress`, and leave later work `pending`. Rebuild the array " +
		"when its items no longer match the task. If tracking adds no value, clear the recorded list " +
		"with `todos: []`. Keep this maintenance note out of the response to the user.",
	"",
	"Current todo list:",
}, "\n")

const truncationText = "[todo items outside this excerpt omitted; rebuild or clear the list instead of guessing their contents]"

func reminderText(lines ...string) string {
	return strings.Join(append(append([]string{reminderPrefixText}, lines...), "</system-reminder>"), "\n")
}

func appendAssistant(t *testing.T, s *session.Session, step int) {
	t.Helper()
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("assistant")}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	appendEvent(t, s, session.EventAssistantMessage, session.AssistantMessageData{Turn: 1, Step: step, Message: message, Stream: []llm.AssistantStreamRecord{}})
}

func (b *bench) propose(t *testing.T, c context.Context, agent coreagent.Agent, terminal coreagent.PreStepDecision) coreagent.PreStepDecision {
	t.Helper()
	if c == nil {
		c = context.Background()
	}
	payload := coreagent.PreStepPayload{Turn: 1, Step: 20, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}}
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(b.root, agent, nil), c, coreagent.EventPreStep, payload,
		func(context.Context) (coreagent.PreStepDecision, error) { return terminal, nil })
	if err != nil {
		t.Fatal(err)
	}
	return decision
}

var enter = coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}

func reminderBench(t *testing.T, reminder map[string]any) *bench {
	t.Helper()
	return newBench(t, map[string]any{"allowParallelInProgress": true, "reminder": reminder})
}

func TestReminderConfigBoundary(t *testing.T) {
	validated, err := ConfigSchema.Validate(map[string]any{"allowParallelInProgress": true})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(validated)
	if string(encoded) != `{"allowParallelInProgress":true,"reminder":{"enabled":false,"intervalSteps":64,"maxReminderChars":16384}}` {
		t.Fatalf("%s", encoded)
	}
	for _, interval := range []float64{0, -1, 1.5, maxSafeInteger + 1} {
		if _, err := ConfigSchema.Validate(map[string]any{"allowParallelInProgress": true, "reminder": map[string]any{"enabled": true, "intervalSteps": interval}}); err == nil {
			t.Fatalf("intervalSteps %v accepted", interval)
		}
	}
	minimum := float64(len(reminderText(truncationText)))
	if float64(MinReminderChars) != minimum {
		t.Fatal(MinReminderChars, minimum)
	}
	if _, err := ConfigSchema.Validate(map[string]any{"allowParallelInProgress": true, "reminder": map[string]any{"maxReminderChars": minimum}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfigSchema.Validate(map[string]any{"allowParallelInProgress": true, "reminder": map[string]any{"maxReminderChars": minimum - 1}}); err == nil {
		t.Fatal("below-minimum cap accepted")
	}
}

func TestReminderDisabledByDefault(t *testing.T) {
	b := newBench(t, parallelOn)
	agent, _ := b.agent(t, "disabled-default")
	appendEvent(t, agent.Session(), EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"Still open", StatusInProgress}}})
	for step := 1; step <= 12; step++ {
		appendAssistant(t, agent.Session(), step)
	}
	if decision := b.propose(t, nil, agent, enter); len(decision.Messages) != 0 {
		t.Fatal(decision)
	}
	checkpoint, err := b.sp.Checkpoint(agent.Session())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := checkpoint[ReminderProjectionKey]; ok {
		t.Fatal("todoReminder registered while disabled")
	}
}

func TestReminderReconstructsDefaultCadence(t *testing.T) {
	b := reminderBench(t, map[string]any{"enabled": true})
	agent, _ := b.agent(t, "resume")
	s := agent.Session()
	appendAssistant(t, s, 0)
	appendEvent(t, s, EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"Resume work", StatusPending}}})
	appendEvent(t, s, session.EventUserMessage, reminderMessage("already anchored"))
	for step := 1; step < 64; step++ {
		appendAssistant(t, s, step)
	}
	if decision := b.propose(t, nil, agent, enter); len(decision.Messages) != 0 {
		t.Fatal(decision)
	}
	appendAssistant(t, s, 64)
	decision := b.propose(t, nil, agent, enter)
	if decision.Kind != coreagent.DecisionEnter || len(decision.Messages) != 1 || decision.Messages[0].Source.Kind != ReminderSourceName {
		t.Fatal(decision)
	}
	encoded, _ := json.Marshal(decision.Messages[0].Source)
	want := `{"kind":"todo-reminder","form":"snapshot","sections":[{"name":"todo-reminder","text":` + mustJSON(decision.Messages[0].Content[0].Text) + `}]}`
	if string(encoded) != want {
		t.Fatalf("%s", encoded)
	}
}

func mustJSON(s string) string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

func TestReminderRendersQuotedContent(t *testing.T) {
	text := renderReminder([]TodoItem{{`Inspect "state"`, StatusCompleted}, {"Apply fix", StatusInProgress}}, DefaultMaxReminderChars)
	if want := reminderText(`1. [completed] "Inspect \"state\""`, `2. [in_progress] "Apply fix"`); text != want {
		t.Fatalf("%q", text)
	}
}

func TestReminderExcerpts(t *testing.T) {
	cases := []struct {
		name     string
		todos    []TodoItem
		expected string
		absent   string
	}{
		{
			name: "centers on the completed-to-unfinished transition",
			todos: []TodoItem{
				{strings.Repeat("old completed item ", 20), StatusCompleted},
				{"earlier completed item", StatusCompleted},
				{"just finished", StatusCompleted},
				{"working now", StatusInProgress},
				{"next", StatusPending},
				{strings.Repeat("界", 100), StatusPending},
			},
			expected: reminderText(`3. [completed] "just finished"`, `4. [in_progress] "working now"`, `5. [pending] "next"`, truncationText),
			absent:   "earlier completed item",
		},
		{
			name: "keeps unfinished work when the preceding completed item does not fit",
			todos: []TodoItem{
				{strings.Repeat("completed ", 100), StatusCompleted},
				{"working now", StatusInProgress},
				{"next", StatusPending},
			},
			expected: reminderText(`2. [in_progress] "working now"`, `3. [pending] "next"`, truncationText),
		},
		{
			name:     "keeps a first unfinished item without a completed boundary",
			todos:    []TodoItem{{"working now", StatusInProgress}, {strings.Repeat("界", 100), StatusPending}},
			expected: reminderText(`1. [in_progress] "working now"`, truncationText),
		},
		{
			name: "backfills earlier completed work",
			todos: []TodoItem{
				{"earlier", StatusCompleted},
				{"just finished", StatusCompleted},
				{"working now", StatusInProgress},
				{strings.Repeat("界", 100), StatusPending},
			},
			expected: reminderText(`1. [completed] "earlier"`, `2. [completed] "just finished"`, `3. [in_progress] "working now"`, truncationText),
		},
		{
			name:     "omits an oversized item at the minimum cap",
			todos:    []TodoItem{{strings.Repeat("界", 100), StatusInProgress}},
			expected: reminderText(truncationText),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			limit := jsLength(c.expected)
			b := reminderBench(t, map[string]any{"enabled": true, "intervalSteps": 1, "maxReminderChars": limit})
			agent, _ := b.agent(t, "excerpt")
			appendEvent(t, agent.Session(), EventTodoWrite, TodoWriteData{Todos: c.todos})
			appendAssistant(t, agent.Session(), 1)
			decision := b.propose(t, nil, agent, enter)
			if len(decision.Messages) != 1 || decision.Messages[0].Content[0].Text != c.expected {
				t.Fatalf("%+v", decision.Messages)
			}
			if c.absent != "" && strings.Contains(c.expected, c.absent) {
				t.Fatal(c.absent)
			}
		})
	}
}

func TestReminderResetsAndStopsOnCompleteList(t *testing.T) {
	b := reminderBench(t, map[string]any{"enabled": true, "intervalSteps": 2})
	agent, _ := b.agent(t, "write-reset")
	s := agent.Session()
	appendEvent(t, s, EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"Apply fix", StatusInProgress}}})
	appendAssistant(t, s, 1)
	appendEvent(t, s, EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"Apply fix", StatusCompleted}}})
	appendAssistant(t, s, 2)
	appendAssistant(t, s, 3)
	if decision := b.propose(t, nil, agent, enter); len(decision.Messages) != 0 {
		t.Fatal(decision)
	}
}

func TestReminderInertWhenRestrictedRejectedOrAborted(t *testing.T) {
	b := reminderBench(t, map[string]any{"enabled": true, "intervalSteps": 1})
	due := func(id string) (*agenttest.Stub, cordis.Context) {
		agent, ctx := b.agent(t, id)
		appendEvent(t, agent.Session(), EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"Pending", StatusPending}}})
		appendAssistant(t, agent.Session(), 1)
		return agent, ctx
	}
	restricted, scoped := due("restricted")
	if _, err := b.tools.Restrict(scoped, tools.ToolRestriction{Deny: []string{TodoWriteToolName}}); err != nil {
		t.Fatal(err)
	}
	if decision := b.propose(t, nil, restricted, enter); len(decision.Messages) != 0 {
		t.Fatal(decision)
	}
	rejected, _ := due("rejected")
	if decision := b.propose(t, nil, rejected, coreagent.PreStepDecision{Kind: coreagent.DecisionReject}); decision.Kind != coreagent.DecisionReject || len(decision.Messages) != 0 {
		t.Fatal(decision)
	}
	aborted, _ := due("aborted")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if decision := b.propose(t, cancelled, aborted, enter); len(decision.Messages) != 0 {
		t.Fatal(decision)
	}
	control, _ := due("control")
	if decision := b.propose(t, nil, control, enter); len(decision.Messages) != 1 {
		t.Fatal(decision)
	}
}

func TestReminderListenersRemovedOnDisposal(t *testing.T) {
	b := reminderBench(t, map[string]any{"enabled": true, "intervalSteps": 1})
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	agent, _ := b.agent(t, "disposed")
	appendEvent(t, agent.Session(), EventTodoWrite, TodoWriteData{Todos: []TodoItem{{"Pending", StatusPending}}})
	appendAssistant(t, agent.Session(), 1)
	if decision := b.propose(t, nil, agent, enter); len(decision.Messages) != 0 {
		t.Fatal(decision)
	}
}

// --- loader composition ---

func boot(t *testing.T, config map[string]any) (*bench, *cordisloader.Entry) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := cordisloader.Start(root, cordisloader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	row := cordisloader.EntryOptions{"id": "todo", "name": PackageName}
	if config != nil {
		row["config"] = config
	}
	entries := []cordisloader.EntryOptions{
		{"id": "sessions", "name": session.PackageName},
		{"id": "agent", "name": coreagent.PackageName},
		{"id": "system-prompt", "name": systemprompt.PackageName},
		{"id": "tools", "name": tools.PackageName},
		{"id": "native", "name": toolregistrynative.PackageName},
		{"id": "projections", "name": sp.PackageName},
		row,
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	var todo *cordisloader.Entry
	for _, entry := range l.Entries() {
		if entry.LocalID() == "todo" {
			todo = entry
		}
	}
	b := &bench{root: root}
	b.tools, _ = cordis.Get(root, tools.Key)
	b.store, _ = cordis.Get(root, session.Key)
	b.sp, _ = cordis.Get(root, sp.Key)
	return b, todo
}

func TestLoaderComposition(t *testing.T) {
	b, _ := boot(t, map[string]any{"allowParallelInProgress": false})
	if description := b.definition(t).Description; !strings.Contains(description, "keep exactly one todo `in_progress`") ||
		strings.Contains(description, "several only") {
		t.Fatal(description)
	}
	owner, _ := b.agent(t, "loader-single")
	result := b.call(t, parallelArgs, owner)
	if !result.IsError || !strings.Contains(text(result), "at most one task may be in_progress") {
		t.Fatal(text(result))
	}
	if result.Error == nil || result.Error.Info == nil || *result.Error.Info != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatalf("%+v", result.Error)
	}
	for _, event := range owner.Session().SnapshotEvents(0, -1) {
		if event.Type == EventTodoWrite {
			t.Fatal("a rejected parallel write was logged")
		}
	}

	b, _ = boot(t, map[string]any{"allowParallelInProgress": true, "reminder": map[string]any{"enabled": true, "intervalSteps": 1}})
	if description := b.definition(t).Description; !strings.Contains(description, "several only when work runs in parallel") {
		t.Fatal(description)
	}
	owner, _ = b.agent(t, "loader-parallel")
	if result := b.call(t, parallelArgs, owner); result.IsError {
		t.Fatal(text(result))
	}
	appendAssistant(t, owner.Session(), 1)
	decision := b.propose(t, nil, owner, enter)
	if len(decision.Messages) != 1 || decision.Messages[0].Source.Kind != ReminderSourceName {
		t.Fatal(decision)
	}
}

func TestLoaderRejectsInvalidConfig(t *testing.T) {
	for _, c := range []struct {
		config   map[string]any
		fragment string
	}{
		{map[string]any{}, "allowParallelInProgress"},
		{map[string]any{"allowParallelInProgress": "no"}, "allowParallelInProgress"},
		{map[string]any{"allowParallelInProgress": true, "reminder": map[string]any{"enabled": true, "intervalSteps": 0}}, "intervalSteps"},
	} {
		b, entry := boot(t, c.config)
		if b.definition(t) != nil {
			t.Fatalf("%v: tool registered", c.config)
		}
		fiber := entry.Fiber()
		if fiber == nil || fiber.Error() == nil || !strings.Contains(fiber.Error().Error(), c.fragment) {
			t.Fatalf("%v: %v", c.config, fiber)
		}
	}
}
