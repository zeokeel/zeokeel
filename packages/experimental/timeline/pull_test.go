// Port of DSH packages/experimental/timeline/tests/pull.spec.ts through the
// real tool pipeline (DSH tests/execute-tool.ts) with the spec's strict
// `resultSchema`. The six `it` cases' behaviors are also asserted on the
// direct tool body in tools_test.go (TestPull*); this file pins the
// pipeline-dispatched results and their wire shape.

package timeline

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// pullResultSchema is the spec's zod `resultSchema`.
var pullResultSchema = zObject(
	zF("tree", zNullable(zObject(zF("id", zStr()), zF("title", zStr())))),
	zF("next", zEnum("work", "recheck-blocked", "paused", "done", "plan")),
	zF("counts", zObject(
		zF("active", zNum()), zF("pending", zNum()), zF("blocked", zNum()), zF("paused", zNum()), zF("done", zNum()),
	)),
	zF("tasks", zArray(zObject(
		zF("id", zStr()), zF("parent", zNullable(zStr())), zF("title", zStr()), zF("status", zStr()),
		zF("done", zArray(zNum())), zF("note", zStr()), zF("priority", zNullable(zStr())),
	))),
	zF("total", zNum()),
	zF("hasMore", zBool()),
)

// pullCall runs timeline_pull through the pipeline and validates the shape.
func pullCall(f *timelineFixture, args map[string]any) pullResult {
	f.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	result := delExec(f, f.agent, ToolPull, args)
	if result.IsError {
		f.t.Fatalf("pull(%v) failed: %s", args, delResultText(result))
	}
	text := delResultText(result)
	value, err := sf.ParseJSON([]byte(text))
	if err != nil {
		f.t.Fatalf("pull text %q: %v", text, err)
	}
	if _, err := zParse(pullResultSchema, value); err != nil {
		f.t.Fatalf("pull result shape: %v\n%s", err, text)
	}
	parsed, err := zDecode[pullResult](pullResultSchema, value)
	if err != nil {
		f.t.Fatal(err)
	}
	return parsed
}

func TestPullPipelineDoesNotCreateAPlanAndRejectsInvalidQueries(t *testing.T) {
	f := setupTimeline(t, nil)
	if result := pullCall(f, nil); result.Tree != nil || result.Next != "plan" || len(result.Tasks) != 0 || result.Total != 0 || result.HasMore {
		t.Fatalf("pull = %#v", result)
	}
	for _, args := range []map[string]any{{"tree": "tree-missing"}, {"limit": 0}, {"limit": 501}, {"limit": 1.5}} {
		if result := delExec(f, f.agent, ToolPull, args); !result.IsError {
			t.Fatalf("pull(%v) was accepted", args)
		}
	}
	if len(f.view().Trees) != 0 {
		t.Fatal("pull created a tree")
	}
}

func TestPullPipelinePrefersInheritedPriorityWithoutEditing(t *testing.T) {
	f := setupTimeline(t, nil)
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Deliver the requested work"})
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "group", "title": "Implementation"},
		map[string]any{"id": "active", "parent": "group", "title": "Finish active work", "status": "active", "done": []any{1, 4}},
		map[string]any{"id": "pending", "parent": "group", "title": "Next check"},
		map[string]any{"id": "urgent", "title": "Urgent delivery"},
		map[string]any{"id": "urgent-child", "parent": "urgent", "title": "Prepare the delivery"},
		map[string]any{"id": "blocked", "title": "Check service", "status": "blocked", "note": "The service is unavailable."},
		map[string]any{"id": "paused", "title": "Deferred work", "status": "paused", "note": "The user paused this work."},
	}})
	if _, err := f.edit(UserEdit{
		Action: "priority", SessionID: string(f.agent.Session().ID()), Tree: string(f.view().ActiveTreeID),
		Task: "urgent", Priority: Some(Ref("P0")),
	}); err != nil {
		t.Fatal(err)
	}
	before := stringify(f.view())
	result := pullCall(f, nil)
	if result.Next != "work" || len(result.Tasks) != 3 || result.Tasks[0].ID != "urgent-child" || result.Tasks[1].ID != "active" || result.Tasks[2].ID != "pending" {
		t.Fatalf("pull = %#v", result)
	}
	if result.Tasks[0].Priority == nil || *result.Tasks[0].Priority != "P0" {
		t.Fatalf("priority = %v", result.Tasks[0].Priority)
	}
	if counts := result.Counts; counts["active"] != 1 || counts["pending"] != 2 || counts["blocked"] != 1 || counts["paused"] != 1 || counts["done"] != 0 {
		t.Fatalf("counts = %v", counts)
	}
	if after := stringify(f.view()); after != before {
		t.Fatal("pull edited the view")
	}
}
