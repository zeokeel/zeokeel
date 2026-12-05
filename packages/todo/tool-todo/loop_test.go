// Port of DSH packages/todo/tool-todo/tests/integration.spec.ts (both cases)
// and the loop-driven half of tests/todo-reminder.spec.ts.
//
// Only the model is scripted (agent-loop-testkit.MockAdapter, DSH's
// `core/agent-loop/tests/mock-adapter.ts`); the `todo_write` tool, the
// reminder listeners, the projections and the session log are real.

package tooltodo

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// loopBench is DSH's `loopHarness()`: shared dependencies, the real loop, the
// todo plugin and the `probe` fixture tool.
type loopBench struct {
	t       *testing.T
	root    cordis.Context
	adapter *agentlooptestkit.MockAdapter
	harness *agentlooptestkit.Harness
}

func newLoopBench(t *testing.T, reminder map[string]any, entries ...agentlooptestkit.ScriptEntry) *loopBench {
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
	config := map[string]any{"allowParallelInProgress": true}
	if reminder != nil {
		config["reminder"] = reminder
	}
	if fiber, err := root.Plugin(&Plugin{}, config); err != nil {
		t.Fatalf("tool-todo: %v", err)
	} else if fiber.State() != cordis.Active {
		t.Fatalf("tool-todo: %v (%v)", fiber.State(), fiber.Error())
	}
	probe, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name: "probe", Description: "Continue the test task.", Parameters: tools.ParameterSchemaSpec{},
		Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("ok")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(root, tools.Key)
	if _, err := service.Register(root, probe); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	return &loopBench{t: t, root: root, adapter: adapter, harness: harness}
}

// run creates the agent, sends one user message and waits for idle.
func (b *loopBench) run(id, text string) coreagent.Agent {
	b.t.Helper()
	agent, err := b.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		b.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		b.t.Fatalf("agent did not become idle: %v", err)
	}
	return agent
}

// findEvent is DSH's `findEvent(log, type, position)`.
func findEvent(t *testing.T, log []session.SessionEvent, eventType string, last bool) session.SessionEvent {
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

// todoWrites keeps every `todo/write` payload of the log.
func todoWrites(t *testing.T, agent coreagent.Agent) []TodoWriteData {
	t.Helper()
	out := []TodoWriteData{}
	for _, event := range agent.Session().SnapshotEvents(0, -1) {
		if event.Type != EventTodoWrite {
			continue
		}
		data, err := session.DecodeData[TodoWriteData](event)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

// reminderEvents are the `todo-reminder` user messages (DSH's `reminders()`).
func reminderEvents(t *testing.T, agent coreagent.Agent) []llm.Message {
	t.Helper()
	out := []llm.Message{}
	for _, event := range agent.Session().SnapshotEvents(0, -1) {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind == ReminderSourceName {
			out = append(out, message)
		}
	}
	return out
}

// requestText is DSH's `requestText(options)`.
func requestText(options *llm.GenerateOptions) string {
	if options == nil {
		return ""
	}
	parts := []string{}
	for _, message := range options.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				parts = append(parts, block.Text)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// containsReminder is DSH's `requestText(request).includes('An open task list
// has remained unchanged')`.
func containsReminder(options *llm.GenerateOptions) bool {
	return strings.Contains(requestText(options), "An open task list has remained unchanged")
}

// TestModelCallsTodoWriteThroughTheLoop is DSH's `model calls todo_write: a
// tool/call, a non-error tool/result, and a todo/write snapshot land`.
func TestModelCallsTodoWriteThroughTheLoop(t *testing.T) {
	b := newLoopBench(t, nil,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", TodoWriteToolName, map[string]any{
			"todos": []any{
				map[string]any{"content": "read the code", "status": "in_progress"},
				map[string]any{"content": "write the fix", "status": "pending"},
			},
		}, "Planning the work.")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Plan recorded.")),
	)
	agent := b.run("it-todo", "plan a two-step task")

	log := agent.Session().SnapshotEvents(0, -1)
	call, err := session.DecodeData[session.ToolCallData](findEvent(t, log, session.EventToolCall, false))
	if err != nil {
		t.Fatal(err)
	}
	if call.Name != TodoWriteToolName {
		t.Fatalf("tool call name = %q", call.Name)
	}
	result, err := session.DecodeData[session.ToolResultData](findEvent(t, log, session.EventToolResult, false))
	if err != nil {
		t.Fatal(err)
	}
	if result.Message.IsError != nil && *result.Message.IsError {
		t.Fatalf("tool result = %+v", result)
	}

	writes := todoWrites(t, agent)
	if len(writes) != 1 {
		t.Fatalf("todo/write events = %d", len(writes))
	}
	if want := []TodoItem{
		{Content: "read the code", Status: StatusInProgress},
		{Content: "write the fix", Status: StatusPending},
	}; !slices.Equal(writes[0].Todos, want) {
		t.Fatalf("todo/write = %+v", writes[0].Todos)
	}
}

// TestASecondTodoWriteReplacesTheList is DSH's `a second todo_write replaces
// the list (last-write-wins on the log)`.
func TestASecondTodoWriteReplacesTheList(t *testing.T) {
	b := newLoopBench(t, nil,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", TodoWriteToolName, map[string]any{
			"todos": []any{map[string]any{"content": "step one", "status": "in_progress"}},
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-2", TodoWriteToolName, map[string]any{
			"todos": []any{
				map[string]any{"content": "step one", "status": "completed"},
				map[string]any{"content": "step two", "status": "in_progress"},
			},
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Done planning.")),
	)
	agent := b.run("it-todo-2", "plan then update")

	writes := todoWrites(t, agent)
	if len(writes) != 2 {
		t.Fatalf("todo/write events = %d", len(writes))
	}
	if want := []TodoItem{
		{Content: "step one", Status: StatusCompleted},
		{Content: "step two", Status: StatusInProgress},
	}; !slices.Equal(writes[len(writes)-1].Todos, want) {
		t.Fatalf("last todo/write = %+v", writes[len(writes)-1].Todos)
	}
}

// TestReminderInjectsTheCurrentListAfterTheConfiguredSteps is DSH's `injects
// the current list after the configured number of assistant messages`.
func TestReminderInjectsTheCurrentListAfterTheConfiguredSteps(t *testing.T) {
	b := newLoopBench(t, map[string]any{"enabled": true, "intervalSteps": 2},
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("todo", TodoWriteToolName, map[string]any{
			"todos": []any{
				map[string]any{"content": `Inspect "state"`, "status": "completed"},
				map[string]any{"content": "Apply fix", "status": "in_progress"},
			},
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("probe-1", "probe", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("probe-2", "probe", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	agent := b.run("threshold", "Do the multi-step task.")

	events := reminderEvents(t, agent)
	if len(events) != 1 {
		t.Fatalf("reminders = %d", len(events))
	}
	wantText := renderReminder([]TodoItem{
		{Content: `Inspect "state"`, Status: StatusCompleted},
		{Content: "Apply fix", Status: StatusInProgress},
	}, DefaultMaxReminderChars)
	if got := events[0].Content; len(got) != 1 || got[0].Text != wantText {
		t.Fatalf("reminder content = %+v", got)
	}
	for _, want := range []string{`1. [completed] "Inspect \"state\""`, `2. [in_progress] "Apply fix"`} {
		if !strings.Contains(wantText, want) {
			t.Fatalf("reminder text lacks %q: %q", want, wantText)
		}
	}
	encoded, err := json.Marshal(events[0].Source)
	if err != nil {
		t.Fatal(err)
	}
	var source map[string]any
	if err := json.Unmarshal(encoded, &source); err != nil {
		t.Fatal(err)
	}
	wantSource := map[string]any{
		"kind": ReminderSourceName, "form": "snapshot",
		"sections": []any{map[string]any{"name": ReminderSourceName, "text": wantText}},
	}
	if !reflect.DeepEqual(source, wantSource) {
		t.Fatalf("reminder source = %v", source)
	}

	requests := b.adapter.Requests()
	if len(requests) < 4 {
		t.Fatalf("requests = %d", len(requests))
	}
	for index, request := range requests[:3] {
		if containsReminder(request) {
			t.Fatalf("request %d already carries the reminder", index)
		}
	}
	if !containsReminder(requests[3]) {
		t.Fatal("the fourth request lacks the reminder")
	}
}

// TestReminderUsesEachInjectedReminderAsTheNextAnchor is DSH's `uses each
// injected reminder as the next cadence anchor`.
func TestReminderUsesEachInjectedReminderAsTheNextAnchor(t *testing.T) {
	b := newLoopBench(t, map[string]any{"enabled": true, "intervalSteps": 1},
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("todo", TodoWriteToolName, map[string]any{
			"todos": []any{map[string]any{"content": "Continue work", "status": "in_progress"}},
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("probe-1", "probe", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("probe-2", "probe", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	agent := b.run("cadence", "Continue until done.")

	if events := reminderEvents(t, agent); len(events) != 2 {
		t.Fatalf("reminders = %d", len(events))
	}
	requests := b.adapter.Requests()
	for index, request := range requests[:2] {
		if containsReminder(request) {
			t.Fatalf("request %d already carries the reminder", index)
		}
	}
	for index, request := range requests[2:] {
		if !containsReminder(request) {
			t.Fatalf("request %d lacks the reminder", index+2)
		}
	}
}

// TestReminderResetsOnAWriteAndStopsOnACompleteList is DSH's `resets on a Todo
// write and stops once the replacement list is complete`.
func TestReminderResetsOnAWriteAndStopsOnACompleteList(t *testing.T) {
	b := newLoopBench(t, map[string]any{"enabled": true, "intervalSteps": 2},
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("todo-open", TodoWriteToolName, map[string]any{
			"todos": []any{map[string]any{"content": "Apply fix", "status": "in_progress"}},
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("probe-1", "probe", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("todo-done", TodoWriteToolName, map[string]any{
			"todos": []any{map[string]any{"content": "Apply fix", "status": "completed"}},
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("probe-2", "probe", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	agent := b.run("write-reset", "Update the task list as work changes.")

	if events := reminderEvents(t, agent); len(events) != 0 {
		t.Fatalf("reminders = %+v", events)
	}
}
