// Port of DSH packages/experimental/timeline/tests/pull.spec.ts and the tool
// surface of tests/tools.spec.ts: next-work checkpoints and task-tree edits
// through the real tools pipeline.

package timeline

import (
	"encoding/json"
	"testing"
)

// pullResult parses one timeline_pull result.
type pullResult struct {
	Tree   *struct{ ID, Title string } `json:"tree"`
	Next   string                      `json:"next"`
	Counts map[string]int              `json:"counts"`
	Tasks  []struct {
		ID       string    `json:"id"`
		Parent   *string   `json:"parent"`
		Title    string    `json:"title"`
		Status   string    `json:"status"`
		Done     []float64 `json:"done"`
		Note     string    `json:"note"`
		Priority *string   `json:"priority"`
	} `json:"tasks"`
	Total   int  `json:"total"`
	HasMore bool `json:"hasMore"`
}

func (f *timelineFixture) pull(args map[string]any) pullResult {
	t := f.t
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	text := f.text(ToolPull, args)
	var result pullResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("pull result %q: %v", text, err)
	}
	return result
}

func pullIDs(result pullResult) []string {
	ids := make([]string, len(result.Tasks))
	for index, task := range result.Tasks {
		ids[index] = task.ID
	}
	return ids
}

func TestPullDoesNotCreateAPlanOnAnEmptySession(t *testing.T) {
	f := setupTimeline(t, nil)
	result := f.pull(nil)
	if result.Tree != nil || result.Next != "plan" || len(result.Tasks) != 0 || result.Total != 0 || result.HasMore {
		t.Fatalf("pull = %#v", result)
	}
	for _, args := range []map[string]any{
		{"tree": "tree-missing"}, {"limit": 0}, {"limit": 501}, {"limit": 1.5},
	} {
		if _, err := f.tool(ToolPull, args); err == nil {
			t.Fatalf("pull(%v) was accepted", args)
		}
	}
	if len(f.view().Trees) != 0 {
		t.Fatalf("trees = %#v", f.view().Trees)
	}
}

func TestPullPrefersInheritedPriorityThenActiveLeaves(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Deliver the requested work")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "group", "title": "Implementation"},
		map[string]any{"id": "active", "parent": "group", "title": "Finish active work", "status": "active", "done": []any{1, 4}},
		map[string]any{"id": "pending", "parent": "group", "title": "Next check"},
		map[string]any{"id": "urgent", "title": "Urgent delivery"},
		map[string]any{"id": "urgent-child", "parent": "urgent", "title": "Prepare the delivery"},
		map[string]any{"id": "blocked", "title": "Check service", "status": "blocked", "note": "The service is unavailable."},
		map[string]any{"id": "paused", "title": "Deferred work", "status": "paused", "note": "The user paused this work."},
	}})
	tree := string(f.view().ActiveTreeID)
	if _, err := f.edit(UserEdit{Action: "priority", SessionID: string(f.agent.Session().ID()), Tree: tree, Task: "urgent", Priority: Some(Ref("P0"))}); err != nil {
		t.Fatal(err)
	}
	before := f.view()
	result := f.pull(nil)
	if result.Next != "work" {
		t.Fatalf("next = %q", result.Next)
	}
	if ids := pullIDs(result); len(ids) != 3 || ids[0] != "urgent-child" || ids[1] != "active" || ids[2] != "pending" {
		t.Fatalf("tasks = %v", ids)
	}
	if result.Tasks[0].Priority == nil || *result.Tasks[0].Priority != "P0" {
		t.Fatalf("urgent priority = %#v", result.Tasks[0])
	}
	if done := result.Tasks[1].Done; len(done) != 2 || done[0] != 1 || done[1] != 4 {
		t.Fatalf("active done = %v", done)
	}
	want := map[string]int{"active": 1, "pending": 2, "blocked": 1, "paused": 1, "done": 0}
	for key, value := range want {
		if result.Counts[key] != value {
			t.Fatalf("counts = %#v", result.Counts)
		}
	}
	if after := f.view(); !sameJSON(before, after) {
		t.Fatal("pull edited the view")
	}
}

func TestPullRechecksBlockersThenKeepsDeliberatePauses(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Check dependencies")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "work", "title": "Prepare data", "status": "active"},
		map[string]any{"id": "dependency", "title": "Use prepared data", "status": "blocked", "note": "Prepared data is missing."},
		map[string]any{"id": "paused", "title": "Optional follow-up", "status": "paused", "note": "The user deferred it."},
		map[string]any{"id": "retired", "title": "Obsolete work", "status": "retired", "note": "No longer requested."},
	}})
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "work", "status": "done", "note": "Prepared data is now saved."},
	}})
	result := f.pull(nil)
	if result.Next != "recheck-blocked" || len(result.Tasks) != 1 || result.Tasks[0].ID != "dependency" ||
		result.Tasks[0].Note != "Prepared data is missing." {
		t.Fatalf("blocked pull = %#v", result)
	}
	for key, want := range map[string]int{"active": 0, "pending": 0, "blocked": 1, "paused": 1, "done": 1} {
		if result.Counts[key] != want {
			t.Fatalf("counts = %#v", result.Counts)
		}
	}
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "dependency", "status": "active", "note": "The saved data is now available."},
	}})
	result = f.pull(nil)
	if result.Next != "work" || len(result.Tasks) != 1 || result.Tasks[0].ID != "dependency" || result.Tasks[0].Status != "active" {
		t.Fatalf("resumed pull = %#v", result)
	}
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "dependency", "status": "done", "note": "The prepared data passed the check."},
	}})
	result = f.pull(nil)
	if result.Next != "paused" || len(result.Tasks) != 0 || result.Counts["blocked"] != 0 || result.Counts["paused"] != 1 || result.Counts["done"] != 2 {
		t.Fatalf("paused pull = %#v", result)
	}
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "paused", "status": "done", "note": "The user resumed it and its result is verified."},
	}})
	result = f.pull(nil)
	if result.Next != "done" || len(result.Tasks) != 0 || result.Counts["done"] != 3 {
		t.Fatalf("done pull = %#v", result)
	}
}

func TestPullKeepsPersistentBlockersVisibleAfterReconfirmation(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Publish the result")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "access", "title": "Verify publishing access", "status": "blocked", "note": "A test account is required."},
	}})
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "access", "status": "blocked", "note": "Rechecked: no test account is available."},
	}})
	result := f.pull(nil)
	if result.Next != "recheck-blocked" || len(result.Tasks) != 1 || result.Tasks[0].Status != "blocked" ||
		result.Tasks[0].Note != "Rechecked: no test account is available." {
		t.Fatalf("pull = %#v", result)
	}
}

func TestPullBoundsSuggestionsAndPermitsACompleteCheck(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Check remaining work")
	tasks := make([]any, 15)
	for index := range tasks {
		tasks[index] = map[string]any{
			"id": "check-" + itoa(index), "title": "Check access " + itoa(index),
			"status": "blocked", "note": "Needs access.",
		}
	}
	f.mustTool(ToolTasks, map[string]any{"tasks": tasks})
	short := f.pull(nil)
	if len(short.Tasks) != 12 || short.Total != 15 || !short.HasMore || short.Counts["blocked"] != 15 {
		t.Fatalf("short pull = %#v", short)
	}
	full := f.pull(map[string]any{"limit": 15})
	if len(full.Tasks) != 15 || full.HasMore {
		t.Fatalf("full pull = %#v", full)
	}
}

func TestPullChecksOnlyTheAddressedGoal(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Earlier goal")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "earlier", "title": "Earlier active work", "status": "active"},
	}})
	earlier := string(f.view().ActiveTreeID)
	f.startTree("Current goal")
	if result := f.pull(nil); result.Next != "plan" {
		t.Fatalf("empty new tree pull = %#v", result)
	}
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "current", "title": "Current result", "status": "done"},
	}})
	selected := string(f.view().ActiveTreeID)
	if result := f.pull(nil); result.Next != "done" || len(result.Tasks) != 0 {
		t.Fatalf("current pull = %#v", result)
	}
	result := f.pull(map[string]any{"tree": earlier})
	if result.Next != "work" || len(result.Tasks) != 1 || result.Tasks[0].ID != "earlier" {
		t.Fatalf("earlier pull = %#v", result)
	}
	if got := string(f.view().ActiveTreeID); got != selected {
		t.Fatalf("active tree = %q, want %q", got, selected)
	}
}

func TestTreeToolStartsSelectsAndBoundsTrees(t *testing.T) {
	f := setupTimeline(t, map[string]any{"maxTrees": float64(2)})
	first := f.startTree("First goal")
	if _, err := f.tool(ToolTree, map[string]any{"action": "start", "title": "Second"}); err != nil {
		t.Fatal(err)
	}
	second := string(f.view().ActiveTreeID)
	if first == second {
		t.Fatal("the new tree reused the first identity")
	}
	if _, err := f.tool(ToolTree, map[string]any{"action": "start", "title": "Third"}); err == nil {
		t.Fatal("a third tree was accepted")
	}
	if _, err := f.tool(ToolTree, map[string]any{"action": "select", "id": first}); err != nil {
		t.Fatal(err)
	}
	if got := string(f.view().ActiveTreeID); got != first {
		t.Fatalf("active tree = %q", got)
	}
	if _, err := f.tool(ToolTree, map[string]any{"action": "select", "id": "tree-missing"}); err == nil {
		t.Fatal("an unknown tree was selected")
	}
	if _, err := f.tool(ToolTree, map[string]any{"action": "select", "id": first, "title": "Extra"}); err == nil {
		t.Fatal("select accepted a title")
	}
	if _, err := f.tool(ToolTree, map[string]any{"action": "start", "title": "With id", "id": "assigned"}); err == nil {
		t.Fatal("start accepted a host-assigned id")
	}
	if _, err := f.tool(ToolTree, map[string]any{"action": "start", "title": "  "}); err == nil {
		t.Fatal("start accepted an empty title")
	}
}

func TestTasksToolReturnsReceiptsAndRejectsInvalidBatches(t *testing.T) {
	f := setupTimeline(t, map[string]any{"maxTasks": float64(3)})
	f.startTree("Review the recovery")
	value := f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "group", "title": "Recover"},
		map[string]any{"id": "check", "parent": "group", "title": "Check recovery", "done": []any{1, 2}},
	}})
	taskValue, ok := value.(TaskValue)
	if !ok || taskValue.Receipt == nil {
		t.Fatalf("tasks value = %#v", value)
	}
	if taskValue.Receipt.Total != 2 || taskValue.Receipt.After <= taskValue.Receipt.Before {
		t.Fatalf("receipt = %#v", taskValue.Receipt)
	}
	if !containsAll(taskValue.Content, "\"tree\"", "\"progress\"") {
		t.Fatalf("content = %q", taskValue.Content)
	}
	for name, tasks := range map[string][]any{
		"limit": {
			map[string]any{"id": "a", "title": "A"}, map[string]any{"id": "b", "title": "B"},
		},
		"reason":         {map[string]any{"id": "check", "status": "blocked"}},
		"unknown parent": {map[string]any{"id": "missing", "parent": "absent", "title": "Missing"}},
	} {
		if _, err := f.tool(ToolTasks, map[string]any{"tasks": tasks}); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if _, err := f.tool(ToolTasks, map[string]any{"tasks": []any{}}); err == nil {
		t.Fatal("an empty batch was accepted")
	}
	if _, err := f.tool(ToolTasks, map[string]any{"tree": "tree-missing", "tasks": []any{
		map[string]any{"id": "x", "title": "X"},
	}}); err == nil {
		t.Fatal("an unknown tree was targeted")
	}
}

func TestReadToolListsTheTreeAndReplies(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Read the plan")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "check", "title": "Check recovery", "status": "active", "done": []any{1, 3}},
	}})
	content := f.text(ToolRead, map[string]any{})
	if !containsAll(content, "Check recovery", "active") {
		t.Fatalf("read = %q", content)
	}
	noteID := newID("note", "")
	if _, err := f.edit(UserEdit{
		Action: "annotate", SessionID: string(f.agent.Session().ID()), ID: noteID,
		Target: &AnnotationTarget{Kind: "task", Tree: string(f.view().ActiveTreeID), Task: "check"},
		Text:   "Check the saved recovery result.",
	}); err != nil {
		t.Fatal(err)
	}
	if content := f.text(ToolRead, map[string]any{"annotation": noteID}); !containsAll(content, "Check the saved recovery result.") {
		t.Fatalf("annotation read = %q", content)
	}
	if value := f.mustTool(ToolReply, map[string]any{"id": noteID, "text": "The saved result is retained."}); value == nil {
		t.Fatal("reply returned nothing")
	}
	annotations := f.view().Annotations
	if len(annotations) != 1 || annotations[0].Reply == nil || annotations[0].Reply.Text != "The saved result is retained." {
		t.Fatalf("annotations = %#v", annotations)
	}
	if _, err := f.tool(ToolReply, map[string]any{"id": "note-0000000000000001", "text": "Unknown."}); err == nil {
		t.Fatal("an unknown discussion was answered")
	}
	if _, err := f.tool(ToolRead, map[string]any{"annotation": "note-0000000000000001"}); err == nil {
		t.Fatal("an unknown discussion was read")
	}
}
