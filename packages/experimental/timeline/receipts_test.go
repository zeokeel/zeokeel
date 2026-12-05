// Port of DSH packages/experimental/timeline/tests/receipts.spec.ts: the
// bounded task-update receipt shown as a conversation card.

package timeline

import (
	"encoding/json"
	"testing"
)

func mustTree(t *testing.T, raw map[string]any) Tree {
	t.Helper()
	tree, err := zDecode[Tree](treeSchema, raw)
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	return tree
}

func receiptTree(t *testing.T) Tree {
	t.Helper()
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "group", "title": "Save and recover"},
		map[string]any{"id": "save", "parent": "group", "title": "Save changes", "done": []any{1, 2}, "timeShare": 1},
		map[string]any{"id": "restore", "parent": "group", "title": "Recover changes", "timeShare": 3},
	), 1, 1000, "edit")
	if err != nil {
		t.Fatal(err)
	}
	return mustTree(t, map[string]any{
		"id": "plan", "title": "Recover saved work", "description": "", "createdAt": 1,
		"lastTaskUpdate": 1000, "tasks": taskListJSON(t, tasks),
	})
}

func taskListJSON(t *testing.T, tasks []Task) []any {
	t.Helper()
	value, err := toJSONValue(tasks)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := value.([]any)
	return items
}

func TestKeepsAReceiptUsableWhenARestoredTaskLacksItsParent(t *testing.T) {
	tree := receiptTree(t)
	orphan := taskByID(t, tree.Tasks, "save")
	previous := tree
	previous.Tasks = []Task{orphan}
	patchedTitle := "Verify saved changes"
	patches := patchOf(t, map[string]any{"id": "save", "title": patchedTitle})
	updated := append([]Task(nil), orphan)
	updated[0].Title = patchedTitle
	receipt := taskReceipt(previous, updated, patches, 2000)
	if receipt == nil {
		t.Fatal("missing receipt")
	}
	if receipt.Branch != nil {
		t.Fatalf("branch = %v", *receipt.Branch)
	}
	if len(receipt.Tasks) != 1 {
		t.Fatalf("tasks = %#v", receipt.Tasks)
	}
	item := receipt.Tasks[0]
	if item.ID != "save" || item.Title != patchedTitle || item.Status != "active" || !near(item.After, 0.5) {
		t.Fatalf("task = %#v", item)
	}
	history := recordTaskHistory(nil, []Task{orphan}, 2000)
	if len(history[0].History) != 1 {
		t.Fatalf("history = %#v", history[0].History)
	}
	first := history[0].History[0]
	if first.Status != "active" || !near(first.Progress, 0.5) || first.At != 2000 {
		t.Fatalf("revision = %#v", first)
	}
}

func TestUsesWeightedDerivedProgressTheSharedParentTitleAndNotes(t *testing.T) {
	tree := receiptTree(t)
	patches := patchOf(t,
		map[string]any{"id": "save", "status": "done", "note": "Changes survive reopening."},
		map[string]any{"id": "restore", "done": []any{1, 2}, "note": "Saved changes load; backup recovery remains."},
	)
	tasks, err := patchTasks(tree.Tasks, patches, 361000, 1000, "edit")
	if err != nil {
		t.Fatal(err)
	}
	receipt := taskReceipt(tree, tasks, patches, 361000)
	if receipt == nil {
		t.Fatal("missing receipt")
	}
	if receipt.Tree != "plan" || receipt.Title != "Recover saved work" || receipt.Branch == nil || *receipt.Branch != "Save and recover" {
		t.Fatalf("receipt = %#v", receipt)
	}
	if !near(receipt.Before, 0.125) || !near(receipt.After, 0.625) || receipt.PreviousAt == nil || *receipt.PreviousAt != 1000 || receipt.At != 361000 || receipt.Total != 2 {
		t.Fatalf("receipt = %#v", receipt)
	}
	if len(receipt.Tasks) != 2 {
		t.Fatalf("tasks = %#v", receipt.Tasks)
	}
	save, restore := receipt.Tasks[0], receipt.Tasks[1]
	if save.ID != "save" || !near(save.Before, 0.5) || !near(save.After, 1) || save.Note != "Changes survive reopening." || save.Status != "done" {
		t.Fatalf("save = %#v", save)
	}
	if restore.ID != "restore" || !near(restore.Before, 0) || !near(restore.After, 0.5) || restore.Status != "active" {
		t.Fatalf("restore = %#v", restore)
	}
	if _, err := zParse(taskReceiptSchema, receiptJSON(t, receipt)); err != nil {
		t.Fatalf("receipt schema: %v", err)
	}
}

func TestIgnoresTimestampOnlyEditsAndPreservesAMissingBaseline(t *testing.T) {
	tree := receiptTree(t)
	patches := patchOf(t, map[string]any{"id": "save", "title": "Save changes"})
	tasks, err := patchTasks(tree.Tasks, patches, 2000, 1000, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if receipt := taskReceipt(tree, tasks, patches, 2000); receipt != nil {
		t.Fatalf("a timestamp-only edit produced a receipt: %#v", receipt)
	}
	first := mustTree(t, map[string]any{"id": "first", "title": "New plan", "description": "", "createdAt": 1, "tasks": []any{}})
	added := patchOf(t, map[string]any{"id": "new", "title": "Check recovery", "description": "Restore the saved plan."})
	tasks, err = patchTasks(nil, added, 2000, 1000, "edit")
	if err != nil {
		t.Fatal(err)
	}
	receipt := taskReceipt(first, tasks, added, 2000)
	if receipt == nil || receipt.PreviousAt != nil {
		t.Fatalf("receipt = %#v", receipt)
	}
	item := receipt.Tasks[0]
	if item.Note != "Restore the saved plan." || !near(item.Before, 0) || !near(item.After, 0) {
		t.Fatalf("task = %#v", item)
	}
}

func TestBoundsPreviewsForALargeBatchWithoutLosingTheCount(t *testing.T) {
	first := mustTree(t, map[string]any{"id": "first", "title": "Large plan", "description": "", "createdAt": 1, "tasks": []any{}})
	raws := make([]any, 500)
	for index := range raws {
		raws[index] = map[string]any{
			"id": "task-" + itoa(index), "title": "Verify item " + itoa(index), "status": "done",
		}
	}
	patches := patchOf(t, raws...)
	tasks, err := patchTasks(nil, patches, 2000, 1000, "edit")
	if err != nil {
		t.Fatal(err)
	}
	receipt := taskReceipt(first, tasks, patches, 2000)
	if receipt == nil || receipt.Total != 500 || !near(receipt.Before, 0) || !near(receipt.After, 1) {
		t.Fatalf("receipt = %#v", receipt)
	}
	if len(receipt.Tasks) != 6 {
		t.Fatalf("preview tasks = %d", len(receipt.Tasks))
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) >= 2000 {
		t.Fatalf("receipt is %d bytes", len(encoded))
	}
	tasks[0].Note = "A later note does not change the recorded card."
	if receipt.Tasks[0].Note != "" {
		t.Fatalf("preview note = %q", receipt.Tasks[0].Note)
	}
}

func TestRecordsDecreasesAndSubtreeRetirementWithoutRepeatingGroups(t *testing.T) {
	tree := receiptTree(t)
	patches := patchOf(t, map[string]any{"id": "save", "done": []any{0, 2}, "note": "Reopen the failed save check."})
	tasks, err := patchTasks(tree.Tasks, patches, 2000, 1000, "edit")
	if err != nil {
		t.Fatal(err)
	}
	decreased := taskReceipt(tree, tasks, patches, 2000)
	if decreased == nil || !near(decreased.Before, 0.125) || !near(decreased.After, 0) || decreased.Total != 1 ||
		len(decreased.Tasks) != 1 || decreased.Tasks[0].ID != "save" || !near(decreased.Tasks[0].Before, 0.5) || !near(decreased.Tasks[0].After, 0) {
		t.Fatalf("decreased = %#v", decreased)
	}
	retiredPatches := patchOf(t, map[string]any{"id": "group", "status": "retired", "subtree": true, "note": "This goal is no longer needed."})
	retiredTasks, err := patchTasks(tree.Tasks, retiredPatches, 3000, 1000, "edit")
	if err != nil {
		t.Fatal(err)
	}
	retired := taskReceipt(tree, retiredTasks, retiredPatches, 3000)
	statuses := []string{}
	for _, item := range retired.Tasks {
		statuses = append(statuses, item.Status)
	}
	if len(statuses) != 3 {
		t.Fatalf("retired tasks = %#v", retired.Tasks)
	}
	for _, status := range statuses {
		if status != "retired" {
			t.Fatalf("statuses = %v", statuses)
		}
	}
}

// receiptJSON re-encodes a receipt for schema validation.
func receiptJSON(t *testing.T, receipt *TaskReceipt) any {
	t.Helper()
	value, err := toJSONValue(receipt)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
