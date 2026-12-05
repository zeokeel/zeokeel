// Port of DSH packages/experimental/timeline/tests/checkpoint.spec.ts:
// portable task-tree checkpoints.

package timeline

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// fixtureVersion is the published package version DSH's manifest supplies.
const fixtureVersion = "0.2.3-alpha.3"

// checkpointFixture parses the shared checkpoint file.
func checkpointFixture(t *testing.T) any {
	t.Helper()
	raw, err := os.ReadFile("testdata/checkpoint.timeline.json")
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

// withField returns a shallow copy of an object with one field replaced.
func withField(t *testing.T, value any, field string, replacement any) any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("fixture is not an object: %T", value)
	}
	out := map[string]any{}
	for key, item := range object {
		out[key] = item
	}
	out[field] = replacement
	return out
}

// jsonObject decodes canonical checkpoint JSON into a generic map.
func jsonObject(t *testing.T, text string) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestRoundTripsSavedStatusesWithoutRequiringReasons(t *testing.T) {
	file, err := CheckpointFromJSON(map[string]any{
		"format": "dsh-timeline-tree", "version": 1, "title": "Recover saved work",
		"tasks": []any{
			map[string]any{"id": "group", "title": "Old scope"},
			map[string]any{"id": "child", "parent": "group", "title": "Old task"},
			map[string]any{"id": "blocked", "title": "Restore access", "status": "blocked", "note": "Waiting for access."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := file.Restore("source", 1000)
	if err != nil {
		t.Fatal(err)
	}
	edits := patchOf(t,
		map[string]any{"id": "group", "status": "retired", "subtree": true, "note": "Scope removed."},
		map[string]any{"id": "blocked", "note": ""},
	)
	updated, err := patchTasks(saved.Tree.Tasks, edits, 2000, 10, "edit")
	if err != nil {
		t.Fatal(err)
	}
	tree := saved.Tree
	tree.Tasks = updated
	exported := CheckpointFromTree(tree, nil, 2000, "source-session", "")
	text, err := exported.String()
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := CheckpointFromString(text)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reparsed.ToJSON(), exported.ToJSON()) {
		t.Fatalf("round trip differed:\n%#v\n%#v", reparsed.ToJSON(), exported.ToJSON())
	}
}

func TestPreservesEmptyPlansAndTreeDiscussionsWithOptionalClocks(t *testing.T) {
	empty, err := CheckpointFromJSON(map[string]any{
		"format": "dsh-timeline-tree", "version": 1, "title": "New plan", "tasks": []any{},
		"discussions": []any{
			map[string]any{"text": "Review the plan."},
			map[string]any{"text": "Next step?", "reply": map[string]any{"text": "Start with setup."}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := empty.Restore("new-tree", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Tree.Tasks) != 0 || restored.Tree.CreatedAt != 1000 {
		t.Fatalf("tree = %#v", restored.Tree)
	}
	if len(restored.Annotations) != 2 {
		t.Fatalf("annotations = %#v", restored.Annotations)
	}
	first, second := restored.Annotations[0], restored.Annotations[1]
	if first.Target != (AnnotationTarget{Kind: "tree", Tree: "new-tree"}) || first.CreatedAt != 1000 || first.Reply != nil {
		t.Fatalf("first = %#v", first)
	}
	if second.Target.Kind != "tree" || second.CreatedAt != 1000 || second.Reply == nil || second.Reply.CreatedAt != 1000 {
		t.Fatalf("second = %#v", second)
	}
	text, err := empty.String()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := jsonObject(t, text)["metadata"]; ok {
		t.Fatal("an import-only checkpoint exported metadata")
	}
	exported := CheckpointFromTree(restored.Tree, restored.Annotations, 2000, "source-session", "")
	canonical := exported.ToJSON()
	if canonical.ElapsedMs != 0 {
		t.Fatalf("elapsed = %v", canonical.ElapsedMs)
	}
	if len(canonical.Discussions) != 2 || canonical.Discussions[0].Text != "Review the plan." || canonical.Discussions[1].Text != "Next step?" {
		t.Fatalf("discussions = %#v", canonical.Discussions)
	}
}

func TestRejectsAnExportWhoseDetailsExceedThePortableLimit(t *testing.T) {
	tasks := make([]any, 400)
	for index := range tasks {
		tasks[index] = map[string]any{"id": "task-" + itoa(index), "title": "Work", "details": strings.Repeat("测", 2000)}
	}
	file, err := CheckpointFromJSON(map[string]any{
		"format": "dsh-timeline-tree", "version": 1, "title": "Large plan", "tasks": tasks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.String(); err == nil || !strings.Contains(err.Error(), "2 MiB") {
		t.Fatalf("large export = %v", err)
	}
}

func TestEndsExportedElapsedTimeAtTheLastCompletedTask(t *testing.T) {
	complete, err := CheckpointFromJSON(map[string]any{
		"format": "dsh-timeline-tree", "version": 1, "title": "Finished plan", "elapsedMs": 1000,
		"tasks": []any{map[string]any{"id": "one", "title": "Check", "status": "done"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := complete.Restore("finished", 2000)
	if err != nil {
		t.Fatal(err)
	}
	if got := CheckpointFromTree(restored.Tree, nil, 9000, "source-session", "").ToJSON().ElapsedMs; got != 1000 {
		t.Fatalf("elapsed = %v", got)
	}
	active, err := CheckpointFromJSON(map[string]any{
		"format": "dsh-timeline-tree", "version": 1, "title": "Open plan",
		"tasks": []any{
			map[string]any{"id": "one", "title": "Check", "status": "active", "note": "Waiting for sample data."},
			map[string]any{"id": "two", "title": "Verify", "status": "active"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err = active.Restore("active", 2000)
	if err != nil {
		t.Fatal(err)
	}
	first := taskByID(t, restored.Tree.Tasks, "one")
	second := taskByID(t, restored.Tree.Tasks, "two")
	if first.Status != "paused" || first.Note != "Waiting for sample data." {
		t.Fatalf("first = %#v", first)
	}
	if second.Status != "paused" || second.Note != "Imported checkpoint; awaiting continuation." {
		t.Fatalf("second = %#v", second)
	}
}

func TestRoundTripsHierarchyUnitsPrioritiesAndDiscussions(t *testing.T) {
	file, err := CheckpointFromJSON(checkpointFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	restored, err := file.Restore("copied", 300000)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := measureAll(restored.Tree.Tasks, false)[""].Progress, measureAll(file.Tasks, false)[""].Progress; !near(got, want) {
		t.Fatalf("progress = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(restored.Resume, []string{"verify"}) {
		t.Fatalf("resume = %v", restored.Resume)
	}
	verify := taskByID(t, restored.Tree.Tasks, "verify")
	if verify.Status != "paused" || verify.Done != [2]float64{2, 5} || !near(verify.TimeShare, 1.75) || verify.Priority != "P0" ||
		verify.Details != "The saved plan reopens. Verify the last interrupted write before release." {
		t.Fatalf("verify = %#v", verify)
	}
	leaf := taskByID(t, restored.Tree.Tasks, "read")
	if got := prioritiesOf(restored.Tree.Tasks)[leaf.ID]; got != "P1" {
		t.Fatalf("leaf priority = %q", got)
	}
	if restored.Tree.CreatedAt != 180000 {
		t.Fatalf("createdAt = %v", restored.Tree.CreatedAt)
	}
	note := restored.Annotations[0]
	if note.Target != (AnnotationTarget{Kind: "task", Tree: "copied", Task: "verify"}) ||
		note.Text != "Check the interrupted write." || note.Reply == nil || note.Reply.Text != "The restart check is still open." {
		t.Fatalf("note = %#v", note)
	}
	control := note
	control.ID = "note-0123456789abcdef"
	control.Control = &Control{Action: "pause", Delivery: "accepted", Outcome: nil}
	output := CheckpointFromTree(restored.Tree, append(restored.Annotations, control), 300000, "source-session", fixtureVersion)
	exported := output.ToJSON()
	text, err := output.String()
	if err != nil {
		t.Fatal(err)
	}
	metadata, _ := jsonObject(t, text)["metadata"].(map[string]any)
	if metadata["plugin"] != PackageName || metadata["pluginVersion"] != fixtureVersion ||
		metadata["exportedAt"] != "1970-01-01T00:05:00.000Z" || metadata["sourceSessionId"] != "source-session" ||
		metadata["sourceTreeId"] != "copied" || metadata["treeCreatedAt"] != "1970-01-01T00:03:00.000Z" ||
		metadata["lastTaskUpdatedAt"] != "1970-01-01T00:05:00.000Z" {
		t.Fatalf("metadata = %#v", metadata)
	}
	if exported.Metadata != nil {
		t.Fatal("ToJSON exposed import-only metadata")
	}
	if len(exported.Discussions) != 1 {
		t.Fatalf("discussions = %#v", exported.Discussions)
	}
	byID := map[string]CheckpointTask{}
	for _, task := range exported.Tasks {
		byID[task.ID] = task
	}
	if byID["recovery"].Status != "" || byID["recovery"].Done != nil {
		t.Fatalf("group export = %#v", byID["recovery"])
	}
	if byID["verify"].Done == nil || byID["verify"].Status == "" {
		t.Fatalf("leaf export = %#v", byID["verify"])
	}
	originalText, err := file.String()
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := CheckpointFromString(originalText)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reparsed.ToJSON(), file.ToJSON()) {
		t.Fatal("the fixture did not round trip")
	}
	// Exported copies are detached from the source checkpoint.
	restored.Tree.Tasks[0].Title = "Changed copy"
	restored.Tree.Tasks[1].Done[0] = 1
	again, err := file.Restore("another", 300000)
	if err != nil {
		t.Fatal(err)
	}
	if got := taskByID(t, again.Tree.Tasks, "read").Done; got != [2]float64{3, 3} {
		t.Fatalf("source was mutated: %v", got)
	}
	if got := file.ToJSON().Tasks[0].Title; got != "Recover saved work" {
		t.Fatalf("source title = %q", got)
	}
}

func TestRejectsUnsupportedOrDamagedCheckpoints(t *testing.T) {
	fixture := checkpointFixture(t)
	maxSafe := float64(9007199254740991)
	for name, value := range map[string]any{
		"nil":       nil,
		"version 2": withField(t, fixture, "version", 2),
		"cycle": withField(t, fixture, "tasks", []any{
			map[string]any{"id": "self", "title": "Cycle", "parent": "self"},
		}),
		"missing parent": withField(t, fixture, "tasks", []any{
			map[string]any{"id": "missing", "title": "Missing parent", "parent": "absent"},
		}),
		"bad units": withField(t, fixture, "tasks", []any{
			map[string]any{"id": "bad", "title": "Bad units", "done": []any{6, 5}},
		}),
		"unknown discussion task": withField(t, fixture, "discussions", []any{
			map[string]any{"task": "absent", "text": "Unknown task."},
		}),
		"invalid date": withField(t, fixture, "discussions", []any{
			map[string]any{"text": "Invalid date.", "createdAt": maxSafe + 1},
		}),
		"invalid reply date": withField(t, fixture, "discussions", []any{
			map[string]any{"text": "Invalid reply date.", "reply": map[string]any{"text": "Reply.", "createdAt": maxSafe + 1}},
		}),
		"unknown key": withField(t, fixture, "requiredNewBehavior", true),
	} {
		if _, err := CheckpointFromJSON(value); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestBoundsUTF8FileBytesAndIgnoresInertMetadata(t *testing.T) {
	if _, err := CheckpointFromString(strings.Repeat("中", CheckpointBytes/2)); err == nil || !strings.Contains(err.Error(), "2 MiB") {
		t.Fatalf("oversized text = %v", err)
	}
	fixture := checkpointFixture(t)
	informational := withField(t, fixture, "metadata", map[string]any{"futureDescription": "Informational only."})
	parsed, err := CheckpointFromJSON(informational)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.ToJSON().Metadata != nil {
		t.Fatal("inert metadata reached the canonical value")
	}
	descriptive := withField(t, fixture, "metadata", map[string]any{"pluginVersion": "99.0.0"})
	parsed, err = CheckpointFromJSON(descriptive)
	if err != nil {
		t.Fatal(err)
	}
	text, err := parsed.String()
	if err != nil {
		t.Fatal(err)
	}
	metadata, _ := jsonObject(t, text)["metadata"].(map[string]any)
	if metadata["pluginVersion"] != "99.0.0" {
		t.Fatalf("metadata = %#v", metadata)
	}
	if !reflect.DeepEqual(parsed.ToJSON(), func() CheckpointJSON {
		plain, err := CheckpointFromJSON(fixture)
		if err != nil {
			t.Fatal(err)
		}
		return plain.ToJSON()
	}()) {
		t.Fatal("import-only metadata changed the canonical value")
	}
}
