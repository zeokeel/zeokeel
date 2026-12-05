// Port of DSH packages/experimental/timeline/tests/reminders.spec.ts (the
// prompt-facing behaviors): turn-start plan context, unavailable storage, the
// same-turn snapshot, and the stale task-tree reminder.

package timeline

import (
	"context"
	"strings"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// assemble builds the system prompt for one turn signal.
func (f *timelineFixture) assemble(signal context.Context) *systemprompt.PromptAssembly {
	f.t.Helper()
	prompt, ok := cordis.Get(f.ctx, systemprompt.Key)
	if !ok || prompt == nil {
		f.t.Fatal("the systemPrompt service is missing")
	}
	assembly, err := prompt.Assemble(context.Background(), coreagent.AssembleContextFor(f.agent, signal))
	if err != nil {
		f.t.Fatalf("assemble: %v", err)
	}
	return assembly
}

// contextText returns one named prompt context.
func (f *timelineFixture) contextText(assembly *systemprompt.PromptAssembly, name string) string {
	f.t.Helper()
	for _, item := range assembly.Contexts {
		if item.Name == name {
			return item.Text
		}
	}
	return ""
}

func TestPlanContextDescribesOnlyTheActiveTreeAtTurnStart(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Previous release")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "archive", "title": "Archive the previous release"},
	}})
	f.startTree("Recover the study planner")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "goal", "title": "Release acceptance"},
		map[string]any{"id": "group", "parent": "goal", "title": "Application review"},
		map[string]any{"id": "review", "parent": "group", "title": "Review timer recovery", "status": "paused", "done": []any{1, 4}, "note": "User requested a checkpoint."},
		map[string]any{"id": "permission", "parent": "group", "title": "Verify permissions", "status": "blocked", "note": "Waiting for a test account."},
	}})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	text := f.contextText(f.assemble(signal), "timeline:state")
	for _, part := range []string{
		"Current Timeline plan (turn-start state, not a new request)", "Review timer recovery",
		"Application review", "Release acceptance", "Previous release", "groups", "Waiting for a test account.",
	} {
		if !strings.Contains(text, part) {
			t.Fatalf("plan context is missing %q:\n%s", part, text)
		}
	}
	if strings.Contains(text, "Archive the previous release") {
		t.Fatalf("plan context lists another tree's task:\n%s", text)
	}
	// One saved snapshot per turn: edits do not change the text of the same turn.
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "review", "status": "active", "note": "The user asked to continue timer recovery."},
	}})
	sameTurn := f.contextText(f.assemble(signal), "timeline:state")
	if sameTurn != text {
		t.Fatalf("same-turn context changed:\n%s", sameTurn)
	}
	nextTurn := f.contextText(f.assemble(nil), "timeline:state")
	if !strings.Contains(nextTurn, `"status":"active","done":[1,4]`) || strings.Contains(nextTurn, `"status":"paused","done":[1,4]`) {
		t.Fatalf("next-turn context = %s", nextTurn)
	}
}

func TestUnavailableStorageKeepsThatContextStableWithinTheTurn(t *testing.T) {
	f := setupTimeline(t, nil)
	f.storage().availableHook = func(*session.Session) bool { return false }
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	before := f.contextText(f.assemble(signal), "timeline:state")
	if !strings.Contains(before, "Timeline storage is unavailable") || !strings.Contains(before, "preserve saved plans") {
		t.Fatalf("unavailable context = %q", before)
	}
	f.storage().availableHook = nil
	if again := f.contextText(f.assemble(signal), "timeline:state"); again != before {
		t.Fatalf("the same turn changed: %q", again)
	}
	if fresh := f.contextText(f.assemble(nil), "timeline:state"); strings.Contains(fresh, "storage is unavailable") {
		t.Fatalf("recovered context = %q", fresh)
	}
}

func TestRemindsAfterStaleIterations(t *testing.T) {
	f := setupTimeline(t, map[string]any{"reminderIterations": float64(2)})
	f.adapter.mainStep = func(*llm.GenerateOptions) []llm.StreamChunk {
		f.adapter.mu.Lock()
		f.adapter.mainCalls++
		call := f.adapter.mainCalls
		f.adapter.mu.Unlock()
		if call == 1 {
			return agentlooptestkit.ToolCallResponse("reminder-echo", "echo", map[string]any{}, "")
		}
		return textChunksOf("Main task finished.")
	}
	if err := f.agent.Followup(userTextMessage("Do the work.")); err != nil {
		f.t.Fatal(err)
	}
	waitFor(t, 5*stdtime.Second, func() bool { return f.agent.Status() == coreagent.StatusIdle })
	f.adapter.mu.Lock()
	requests := append([]*llm.GenerateOptions(nil), f.adapter.main...)
	f.adapter.mu.Unlock()
	if len(requests) < 2 {
		t.Fatalf("main requests = %d", len(requests))
	}
	if strings.Contains(requestText(requests[0]), "Task progress checkpoint") {
		t.Fatal("the first stale request already reminded")
	}
	if !strings.Contains(requestText(requests[1]), "Task progress checkpoint: Save changes") {
		t.Fatalf("the second stale request did not remind:\n%s", requestText(requests[1]))
	}
}

// requestText joins the model-visible text of one request.
func requestText(options *llm.GenerateOptions) string {
	text := ""
	if options.System != nil {
		text += *options.System
	}
	for _, message := range options.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				text += "\n" + block.Text
			}
		}
	}
	return text
}
