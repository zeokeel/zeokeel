// Port of DSH packages/experimental/timeline/tests/tasks.spec.ts: agent task
// trees, weighted progress, and the next-work queue.

package timeline

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

// mustPatch validates a raw patch batch like DSH's `patchSchema.array().parse`.
func mustPatch(t *testing.T, raws []any) []TaskPatch {
	t.Helper()
	patches, err := zDecode[[]TaskPatch](zArray(patchSchema), raws)
	if err != nil {
		t.Fatalf("patch parse: %v", err)
	}
	return patches
}

// patchOf validates one patch batch given as JSON-shaped objects.
func patchOf(t *testing.T, raws ...any) []TaskPatch { return mustPatch(t, raws) }

func taskByID(t *testing.T, tasks []Task, id string) Task {
	t.Helper()
	if index := taskIndex(tasks, id); index >= 0 {
		return tasks[index]
	}
	t.Fatalf("missing task %s", id)
	return Task{}
}

func near(got, want float64) bool { return math.Abs(got-want) < 1e-14 }

func TestInfersCompleteWorkAndRejectsConflictingPatchesAtomically(t *testing.T) {
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "group", "title": "Group"},
		map[string]any{"id": "middle", "title": "Middle", "parent": "group"},
		map[string]any{"id": "leaf", "title": "Leaf", "parent": "middle", "done": []any{2, 2}},
		map[string]any{"id": "other", "title": "Other"},
	), 1, 4, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if got := taskByID(t, tasks, "leaf").Status; got != "done" {
		t.Fatalf("leaf status = %q", got)
	}
	for _, test := range []struct {
		name    string
		input   []any
		message string
	}{
		{"duplicate", []any{
			map[string]any{"id": "other", "title": "First"},
			map[string]any{"id": "other", "title": "Second"},
		}, "Duplicate task"},
		{"pending units", []any{map[string]any{"id": "leaf", "status": "pending", "note": "Reopened."}}, "Pending tasks"},
		{"done remaining", []any{map[string]any{"id": "leaf", "remaining": 1, "note": "Still due."}}, "Done tasks"},
		{"limit", []any{map[string]any{"id": "extra", "title": "Extra"}}, "At most 4 tasks"},
		{"retire alone", []any{map[string]any{"id": "middle", "status": "retired", "note": "Removed."}}, "Retire the subtree"},
	} {
		_, err := patchTasks(tasks, patchOf(t, test.input...), 2, 4, "edit")
		if err == nil || !strings.Contains(err.Error(), test.message) {
			t.Fatalf("%s: err = %v, want %q", test.name, err, test.message)
		}
	}
	if _, err := patchTasks(nil, patchOf(t, map[string]any{"id": "blocked", "title": "Blocked", "status": "blocked"}), 2, 4, "edit"); err == nil ||
		!strings.Contains(err.Error(), "needs a reason") {
		t.Fatalf("blocked without a note: %v", err)
	}
	retired, err := patchTasks(tasks, patchOf(t, map[string]any{"id": "group", "status": "retired", "subtree": true, "note": "Moved elsewhere."}), 2, 4, "edit")
	if err != nil {
		t.Fatal(err)
	}
	statuses := make([]string, len(retired))
	for index, task := range retired {
		statuses[index] = task.Status
	}
	if !reflect.DeepEqual(statuses, []string{"retired", "retired", "retired", "pending"}) {
		t.Fatalf("statuses = %v", statuses)
	}
	if _, err := patchTasks(retired, patchOf(t, map[string]any{"id": "leaf", "title": "New title"}), 3, 4, "edit"); err == nil ||
		!strings.Contains(err.Error(), "explicit status") {
		t.Fatalf("restoring a retired task: %v", err)
	}
	if tasks[0].Status != "done" {
		t.Fatalf("the prior tree changed: %q", tasks[0].Status)
	}
}

func TestPutsUrgentEligibleLeavesFirstAcrossTrees(t *testing.T) {
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "later", "title": "Later"},
		map[string]any{"id": "urgent", "title": "Urgent"},
		map[string]any{"id": "closed", "title": "Closed", "status": "done"},
	), 1, 3, "edit")
	if err != nil {
		t.Fatal(err)
	}
	withPriority := func(list []Task, priority string) []Task {
		out := append([]Task(nil), list...)
		for index := range out {
			out[index].Priority = Ref(priority)
		}
		return out
	}
	trees := []Tree{
		{ID: "one", Tasks: withPriority(tasks[:1], "P2")},
		{ID: "two", Tasks: withPriority(tasks[1:], "P0")},
	}
	next := prioritizedTasks(trees, 1)
	if len(next) != 1 || next[0].Tree != "two" || next[0].Task != "urgent" || next[0].Priority != "P0" {
		t.Fatalf("next = %#v", next)
	}
}

func TestPartitionsNestedRelativeWeightsWhileCountingLeaves(t *testing.T) {
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "group", "title": "Group", "timeShare": 4},
		map[string]any{"id": "done", "parent": "group", "title": "Done", "status": "done", "timeShare": 1},
		map[string]any{"id": "active", "parent": "group", "title": "Active", "done": []any{1, 2}, "timeShare": 3},
		map[string]any{"id": "blocked", "title": "Blocked", "status": "blocked", "done": []any{1, 4}, "timeShare": 2, "note": "Waiting."},
		map[string]any{"id": "paused", "title": "Paused", "status": "paused", "done": []any{1, 2}, "timeShare": 1, "note": "User request."},
		map[string]any{"id": "pending", "title": "Pending", "timeShare": 1},
		map[string]any{"id": "retired", "title": "Retired", "status": "retired", "timeShare": 100, "note": "Removed."},
	), 1000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	overall := measureAll(tasks, true)[""]
	if overall == nil || !near(overall.Progress, 0.4375) {
		t.Fatalf("overall = %#v", overall)
	}
	want := ProgressParts{
		"done":    {Fraction: 0.4375, Leaves: 1, Titles: []string{"Done"}},
		"active":  {Fraction: 0.1875, Leaves: 1, Titles: []string{"Active"}},
		"pending": {Fraction: 0.1875, Leaves: 2, Titles: []string{"Paused", "Pending"}},
		"blocked": {Fraction: 0.1875, Leaves: 1, Titles: []string{"Blocked"}},
	}
	if !reflect.DeepEqual(overall.Parts, want) {
		t.Fatalf("parts = %#v", overall.Parts)
	}
	if plain := measureAll(tasks, false)[""]; plain == nil || plain.Parts != nil {
		t.Fatalf("plain parts = %#v", plain)
	}
}

func TestKeepsTheSameShareOfSiblingWorkAfterSplittingATask(t *testing.T) {
	plan, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "digitize", "title": "Digitize records", "timeShare": 3},
		map[string]any{"id": "publish", "title": "Publish index", "timeShare": 1, "status": "done"},
	), 1, 10, "edit")
	if err != nil {
		t.Fatal(err)
	}
	split, err := patchTasks(plan, patchOf(t,
		map[string]any{"id": "prepare", "parent": "digitize", "title": "Prepare records", "timeShare": 1},
		map[string]any{"id": "scan", "parent": "digitize", "title": "Scan records", "timeShare": 2},
		map[string]any{"id": "extract", "parent": "digitize", "title": "Extract text", "timeShare": 4},
		map[string]any{"id": "check", "parent": "digitize", "title": "Check results", "timeShare": 1},
	), 2, 10, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if got := measureAll(plan, false)[""].Progress; !near(got, 0.25) {
		t.Fatalf("plan progress = %v", got)
	}
	if got := measureAll(split, false)[""].Progress; !near(got, 0.25) {
		t.Fatalf("split progress = %v", got)
	}
	updated, err := patchTasks(split, patchOf(t, map[string]any{"id": "scan", "status": "done", "note": "All records scanned."}), 3, 10, "edit")
	if err != nil {
		t.Fatal(err)
	}
	progress := measureAll(updated, false)
	if got := progress["digitize"].Progress; !near(got, 0.25) {
		t.Fatalf("digitize progress = %v", got)
	}
	if got := progress[""].Progress; !near(got, 0.4375) {
		t.Fatalf("overall progress = %v", got)
	}
}

func TestBoundsPreviewTitlesWhileRetainingTheFullLeafCount(t *testing.T) {
	raws := []any{map[string]any{"id": "group", "title": "Group"}}
	for index := 0; index < 12; index++ {
		var parent any
		if index < 8 {
			parent = "group"
		}
		raws = append(raws, map[string]any{
			"id": "work-" + itoa(index), "parent": parent, "title": "Work " + itoa(index+1), "status": "active",
		})
	}
	tasks, err := patchTasks(nil, patchOf(t, raws...), 1, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	measured := measureAll(tasks, true)
	wantTitles := []string{"Work 1", "Work 2", "Work 3", "Work 4", "Work 5", "Work 6"}
	if part := measured["group"].Parts["active"]; !near(part.Fraction, 1) || part.Leaves != 8 || !reflect.DeepEqual(part.Titles, wantTitles) {
		t.Fatalf("group active = %#v", part)
	}
	if part := measured[""].Parts["active"]; !near(part.Fraction, 1) || part.Leaves != 12 || !reflect.DeepEqual(part.Titles, wantTitles) {
		t.Fatalf("root active = %#v", part)
	}
}

func TestPreservesTheFullWeightedPartitionAcrossExtremeWeights(t *testing.T) {
	for _, timeShare := range []float64{math.SmallestNonzeroFloat64, 1, 1e308} {
		tasks, err := patchTasks(nil, patchOf(t,
			map[string]any{"id": "a", "title": "A", "done": []any{1, 2}, "timeShare": timeShare},
			map[string]any{"id": "b", "title": "B", "status": "blocked", "done": []any{1, 3}, "timeShare": timeShare, "note": "Waiting."},
		), 1, 10, "edit")
		if err != nil {
			t.Fatalf("weight %v: %v", timeShare, err)
		}
		for id, measure := range measureAll(tasks, true) {
			if measure.Parts == nil {
				t.Fatalf("weight %v: %s has no parts", timeShare, id)
			}
			if !near(measure.Parts["done"].Fraction, measure.Progress) {
				t.Fatalf("weight %v: %s done fraction = %v (progress %v)", timeShare, id, measure.Parts["done"].Fraction, measure.Progress)
			}
			sum := 0.0
			for _, state := range ProgressStates {
				part := measure.Parts[state]
				if math.IsInf(part.Fraction, 0) || math.IsNaN(part.Fraction) || part.Fraction < 0 {
					t.Fatalf("weight %v: %s %s fraction = %v", timeShare, id, state, part.Fraction)
				}
				sum += part.Fraction
			}
			if !near(sum, 1) {
				t.Fatalf("weight %v: %s fractions sum to %v", timeShare, id, sum)
			}
		}
	}
}

func TestKeepsStatusConfirmationHeadroomAndExcludesEmptyTrees(t *testing.T) {
	if measureAll(nil, true)[""] != nil {
		t.Fatal("an empty tree was measured")
	}
	retired, err := patchTasks(nil, patchOf(t, map[string]any{"id": "x", "title": "X", "status": "retired", "note": "Removed."}), 1, 10, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if measureAll(retired, true)[""] != nil {
		t.Fatal("a retired-only tree was measured")
	}
	tasks, err := patchTasks(nil, patchOf(t, map[string]any{"id": "x", "title": "X", "status": "active", "done": []any{1, 1}}), 1, 10, "edit")
	if err != nil {
		t.Fatal(err)
	}
	overall := measureAll(tasks, true)[""]
	if !near(overall.Progress, 0.9999) {
		t.Fatalf("progress = %v", overall.Progress)
	}
	if !near(overall.Parts["done"].Fraction, 0.9999) {
		t.Fatalf("done fraction = %v", overall.Parts["done"].Fraction)
	}
	if !near(overall.Parts["active"].Fraction, 0.0001) {
		t.Fatalf("active fraction = %v", overall.Parts["active"].Fraction)
	}
	if overall.Parts["done"].Leaves != 0 {
		t.Fatalf("done leaves = %d", overall.Parts["done"].Leaves)
	}
}

func TestKeepsRelativeProgressStableAcrossExtremeWeights(t *testing.T) {
	for _, timeShare := range []float64{math.SmallestNonzeroFloat64, 1, 1e308} {
		tasks, err := patchTasks(nil, patchOf(t,
			map[string]any{"id": "first", "title": "First", "status": "done", "timeShare": timeShare},
			map[string]any{"id": "second", "title": "Second", "done": []any{1, 2}, "timeShare": timeShare},
		), 1000, 20, "edit")
		if err != nil {
			t.Fatal(err)
		}
		if got := measureAll(tasks, false)[""].Progress; !near(got, 0.75) {
			t.Fatalf("weight %v: progress = %v", timeShare, got)
		}
	}
}

func TestDerivesWeightedParentProgressAndParallelRemainingTime(t *testing.T) {
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "root", "title": "Restore sessions", "mode": "parallel"},
		map[string]any{"id": "read", "parent": "root", "title": "Read saved sessions", "status": "done", "timeShare": 1},
		map[string]any{"id": "resume", "parent": "root", "title": "Resume sessions", "status": "active", "done": []any{1, 2}, "timeShare": 3, "remaining": 10},
	), 1000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	overall := measureAll(tasks, false)[""]
	if overall == nil || !near(overall.Progress, 0.625) || overall.Remaining == nil || *overall.Remaining != 10 || overall.Status != "active" {
		t.Fatalf("overall = %#v", overall)
	}
}

func TestRejectsCyclesAndInvalidGroupUpdatesWithoutMutatingTheTree(t *testing.T) {
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "a", "title": "A"},
		map[string]any{"id": "b", "parent": "a", "title": "B"},
	), 1000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	before := append([]Task(nil), tasks...)
	if _, err := patchTasks(tasks, patchOf(t, map[string]any{"id": "a", "parent": "b", "note": "Move"}), 2000, 20, "edit"); err == nil ||
		!strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle: %v", err)
	}
	if _, err := patchTasks(tasks, patchOf(t, map[string]any{"id": "a", "done": []any{1, 2}, "note": "Estimate"}), 2000, 20, "edit"); err == nil ||
		!strings.Contains(err.Error(), "Keep the group; retry with state changes only on its leaves") {
		t.Fatalf("group units: %v", err)
	}
	if _, err := patchTasks(tasks, patchOf(t, map[string]any{"id": "a", "subtree": true, "note": "Superseded"}), 2000, 20, "edit"); err == nil ||
		!strings.Contains(err.Error(), "requires status") {
		t.Fatalf("subtree without status: %v", err)
	}
	if !reflect.DeepEqual(tasks, before) {
		t.Fatalf("the prior tree changed: %#v", tasks)
	}
}

func TestRequiresAReasonForBlockedWorkAndPreservesPartialProgress(t *testing.T) {
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "release", "title": "Release"},
		map[string]any{"id": "check", "parent": "release", "title": "Check", "status": "done", "timeShare": 1},
		map[string]any{"id": "ship", "parent": "release", "title": "Ship", "done": []any{1, 3}, "timeShare": 3},
	), 1000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := patchTasks(tasks, patchOf(t, map[string]any{"id": "ship", "status": "blocked"}), 2000, 20, "edit"); err == nil ||
		!strings.Contains(err.Error(), "note") {
		t.Fatalf("blocked without reason: %v", err)
	}
	blocked, err := patchTasks(tasks, patchOf(t, map[string]any{"id": "ship", "status": "blocked", "remaining": nil, "note": "Waiting for release access."}), 2000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	group := measureAll(blocked, false)["release"]
	if group == nil || !near(group.Progress, 0.5) || group.Remaining != nil || group.Status != "blocked" {
		t.Fatalf("blocked group = %#v", group)
	}
	if done := taskByID(t, blocked, "ship").Done; done != [2]float64{1, 3} {
		t.Fatalf("ship done = %v", done)
	}
	resumed, err := patchTasks(blocked, patchOf(t, map[string]any{"id": "ship", "status": "active", "remaining": 3, "note": "Release access is available."}), 3000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	group = measureAll(resumed, false)["release"]
	if group == nil || !near(group.Progress, 0.5) || group.Remaining == nil || *group.Remaining != 3 || group.Status != "active" {
		t.Fatalf("resumed group = %#v", group)
	}
}

func TestUpdatesRawGroupStatusWhenAFormerLeafGainsChildren(t *testing.T) {
	leaf, err := patchTasks(nil, patchOf(t, map[string]any{"id": "group", "title": "Review", "status": "done"}), 1000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	group, err := patchTasks(leaf, patchOf(t, map[string]any{"id": "child", "parent": "group", "title": "Check", "status": "pending"}), 2000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if got := taskByID(t, group, "group").Status; got != "pending" {
		t.Fatalf("group status = %q", got)
	}
	finished, err := patchTasks(group, patchOf(t, map[string]any{"id": "child", "status": "done", "note": "Verified."}), 3000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if got := taskByID(t, finished, "group").Status; got != "done" {
		t.Fatalf("finished group status = %q", got)
	}
}

func TestRetiresASubtreePermitsRestorationAndKeepsDeferredStates(t *testing.T) {
	tasks, err := patchTasks(nil, patchOf(t,
		map[string]any{"id": "a", "title": "A"},
		map[string]any{"id": "b", "parent": "a", "title": "B"},
	), 1000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err = patchTasks(tasks, patchOf(t, map[string]any{"id": "a", "status": "retired", "subtree": true, "note": "Superseded"}), 2000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.Status != "retired" {
			t.Fatalf("task %s status = %q", task.ID, task.Status)
		}
	}
	if measureAll(tasks, false)[""] != nil {
		t.Fatal("a retired tree was measured")
	}
	tasks, err = patchTasks(tasks, patchOf(t, map[string]any{"id": "a", "status": "paused", "note": "Resume later"}), 3000, 20, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if got := measureAll(tasks, false)[""].Status; got != "paused" {
		t.Fatalf("restored status = %q", got)
	}
}

// itoa avoids importing strconv in this file's helpers.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
