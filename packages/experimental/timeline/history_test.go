// Port of DSH packages/experimental/timeline/tests/history.spec.ts: internal
// task revision history.

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// histCall executes one tool as the caller Agent with an explicit call id.
func histCall(f *timelineFixture, name string, args any, callID string) (any, error) {
	f.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	definition, err := f.tools.Get(name, nil)
	if err != nil || definition == nil {
		f.t.Fatalf("tool %s: %v", name, err)
	}
	return definition.Execute(raw, &tools.ToolExecution{
		CallID: llm.ToolCallID(callID), Agent: f.agent, Signal: context.Background(),
	})
}

// histTree is the first saved tree.
func histTree(f *timelineFixture) Tree {
	f.t.Helper()
	trees := f.view().Trees
	if len(trees) == 0 {
		f.t.Fatal("Missing task tree")
	}
	return trees[0]
}

// histTasks is one timeline_tasks argument object.
func histTasks(tasks ...map[string]any) map[string]any {
	list := make([]any, len(tasks))
	for index, task := range tasks {
		list[index] = task
	}
	return map[string]any{"tasks": list}
}

// histRestart opens a fresh host over the same persistence root and resumes
// the caller Session (DSH `setup({}, undefined, { root, sessionId })`).
func histRestart(t *testing.T, root string, id session.SessionID) (cordis.Context, coreagent.Agent) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{"root": root + "/sessions", "compression": "none"}); err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(ctx, llm.Key)
	if _, err := runtime.RegisterAdapter(ctx, []string{"fixture"}, &timelineAdapter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(&Plugin{}, fixtureConfig(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(ctx); err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(ctx, coreagent.Key)
	handle, err := registry.Resume(ctx, coreagent.ResumeAgentOptions{
		ResumeSessionID: id, AgentOptions: &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"},
	})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	return ctx, handle.Agent
}

func TestHistoryRecordsEditsAndDerivedGroupProgressOnce(t *testing.T) {
	f := setupTimeline(t, nil)
	f.mustTool(ToolTree, map[string]any{"action": "start", "title": "Verify saved revisions"})
	f.mustTool(ToolTasks, histTasks(
		map[string]any{"id": "group", "title": "Check recovery"},
		map[string]any{"id": "check", "parent": "group", "title": "Verify restart", "description": "Original scope."},
	))
	old := histTree(f)
	args := histTasks(map[string]any{"id": "check", "done": []any{1, 2}, "description": "Revised scope.", "note": "Restart works."})
	for range 2 {
		if _, err := histCall(f, ToolTasks, args, "repeatable-edit"); err != nil {
			t.Fatal(err)
		}
	}
	tree := histTree(f)
	if len(tree.Tasks[0].History) != 2 || len(tree.Tasks[1].History) != 2 {
		t.Fatalf("history lengths = %d %d", len(tree.Tasks[0].History), len(tree.Tasks[1].History))
	}
	groupLast := tree.Tasks[0].History[1]
	if groupLast.PreviousProgress == nil || *groupLast.PreviousProgress != 0 || groupLast.Progress != 0.5 {
		t.Fatalf("group revision = %#v", groupLast)
	}
	last := tree.Tasks[1].History[1]
	if last.PreviousProgress == nil || *last.PreviousProgress != 0 || last.Progress != 0.5 ||
		last.Description != "Revised scope." || last.Note != "Restart works." {
		t.Fatalf("leaf revision = %#v", last)
	}
	if tree.Tasks[1].History[0].Description != "Original scope." || len(old.Tasks[1].History) != 1 {
		t.Fatal("the first revision changed")
	}
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "check", "title": "Verify restart"}))
	if len(histTree(f).Tasks[1].History) != 2 {
		t.Fatal("a no-op recorded a revision")
	}
	if _, err := f.tool(ToolTasks, histTasks(map[string]any{"id": "check", "parent": "missing", "note": "Invalid move."})); err == nil {
		t.Fatal("an invalid move was accepted")
	}
	if ctlJSON(t, histTree(f).Tasks[1].History) != ctlJSON(t, tree.Tasks[1].History) {
		t.Fatal("a failed batch recorded a revision")
	}
	if _, err := f.tool(ToolTasks, histTasks(map[string]any{"id": "check", "history": []any{}})); err == nil {
		t.Fatal("a history patch was accepted")
	}
	if _, err := f.edit(UserEdit{
		Action: "priority", SessionID: string(f.agent.Session().ID()), Tree: tree.ID, Task: "check", Priority: Some(Ref("P2")),
	}); err != nil {
		t.Fatal(err)
	}
	history := histTree(f).Tasks[1].History
	if history[len(history)-1].Priority != "P2" {
		t.Fatal("the priority edit was not recorded")
	}
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "group", "status": "retired", "subtree": true, "note": "Scope removed."}))
	for _, task := range histTree(f).Tasks {
		if task.History[len(task.History)-1].Status != "retired" {
			t.Fatalf("task %s did not record retirement", task.ID)
		}
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(ctlJSON(t, tree)), &raw); err != nil {
		t.Fatal(err)
	}
	for _, task := range raw["tasks"].([]any) {
		delete(task.(map[string]any), "history")
	}
	value, err := toJSONValue(raw)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := zDecode[Tree](treeSchema, value)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range parsed.Tasks {
		if len(task.History) != 0 {
			t.Fatal("a missing history did not default to empty")
		}
	}
}

func TestHistoryRetainsEachRevisionWithoutRepeatingFullDetails(t *testing.T) {
	f := setupTimeline(t, nil)
	f.mustTool(ToolTree, map[string]any{"action": "start", "title": "Verify saved revisions"})
	details := strings.Repeat("Evidence ", 400)
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "check", "title": "Verify restart", "description": "Check recovery.", "details": details}))
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "check", "done": []any{1, 2}, "note": "Restart check passed."}))
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "check", "details": details + "Updated."}))
	task := histTree(f).Tasks[0]
	if task.Details != details+"Updated." {
		t.Fatal("details not saved")
	}
	got := [][2]any{}
	for _, revision := range task.History {
		got = append(got, [2]any{revision.Description, len(revision.Details)})
	}
	want := [][2]any{{"Check recovery.", 400}, {"Check recovery.", 0}, {"Check recovery.", 400}}
	if ctlJSON(t, got) != ctlJSON(t, want) {
		t.Fatalf("revisions = %v", got)
	}
}

func TestHistoryKeepsHistoryThroughRestartAndCheckpointsButExcludesItFromInputs(t *testing.T) {
	f, clock, _ := reportFixture(t, map[string]any{"intervalMs": float64(60000)})
	f.mustTool(ToolTree, map[string]any{"action": "start", "title": "Verify saved revisions"})
	archived := "Archived text visible only in change history."
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "check", "title": "Verify restart", "description": archived}))
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "check", "description": "Current scope.", "details": "The saved plan can reopen."}))
	for _, call := range []struct {
		name string
		args map[string]any
	}{{ToolRead, map[string]any{}}, {ToolRead, map[string]any{"task": "check"}}, {ToolPull, map[string]any{}}} {
		text := ctlJSON(t, f.mustTool(call.name, call.args))
		if strings.Contains(text, archived) || strings.Contains(text, "history") {
			t.Fatalf("%s %v = %s", call.name, call.args, text)
		}
	}
	f.startTurn()
	clock.AdvanceTo(*f.state().Activity.Open + 60000)
	if !waitReport(t, f, 5*stdtime.Second) {
		return
	}
	f.adapter.mu.Lock()
	checks := len(f.adapter.checks)
	inputs := ""
	for _, options := range append(append([]*llm.GenerateOptions{}, f.adapter.main...), f.adapter.checks...) {
		inputs += ctlJSON(t, options.Messages) + ctlJSON(t, options.System)
	}
	f.adapter.mu.Unlock()
	if checks != 1 || strings.Contains(inputs, archived) {
		t.Fatalf("checks = %d, archived in inputs = %v", checks, strings.Contains(inputs, archived))
	}
	tree := histTree(f)
	file, err := CheckpointFromTree(tree, nil, now(), string(f.agent.Session().ID()), "").String()
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := CheckpointFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := checkpoint.Restore("copy", now())
	if err != nil {
		t.Fatal(err)
	}
	if ctlJSON(t, restored.Tree.Tasks[0].History) != ctlJSON(t, tree.Tasks[0].History) {
		t.Fatal("the checkpoint dropped history")
	}
	closeRelease(f.adapter)
	f.flush()
	id := f.agent.Session().ID()
	if err := f.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	next, agent := histRestart(t, f.root, id)
	storage, _ := cordis.Get(next, Key)
	trees := storage.StateOf(agent.Session()).View.Trees
	if len(trees) == 0 || ctlJSON(t, trees[0].Tasks[0].History) != ctlJSON(t, tree.Tasks[0].History) {
		t.Fatal("history did not survive the restart")
	}
}

func TestHistoryDoesNotPublishARevisionWhenItsDurableWriteFails(t *testing.T) {
	f := setupTimeline(t, nil)
	f.mustTool(ToolTree, map[string]any{"action": "start", "title": "Verify saved revisions"})
	f.mustTool(ToolTasks, histTasks(map[string]any{"id": "check", "title": "Verify restart"}))
	before := ctlJSON(t, f.view().Trees)
	storage := f.storage()
	storage.flushHook = func(*session.Session) (bool, error) {
		storage.flushHook = nil
		return false, errors.New("Write failed")
	}
	if _, err := f.tool(ToolTasks, histTasks(map[string]any{"id": "check", "details": "This write fails."})); err == nil {
		t.Fatal("a failed write succeeded")
	}
	if ctlJSON(t, f.view().Trees) != before {
		t.Fatal("a failed write published a revision")
	}
}
