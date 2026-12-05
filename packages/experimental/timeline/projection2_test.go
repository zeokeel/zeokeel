// Port of DSH packages/experimental/timeline/tests/projection.spec.ts: the
// cases that need a live session store (fork inheritance, replay and the
// live report view) and the wire-view identity of the record-owner case.
// The pure fold cases live in projection_test.go.

package timeline

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// pj2Host mounts sessions and session projections and registers Timeline's projection.
func pj2Host(t *testing.T) (cordis.Context, *session.SessionStore, *cordis.Fiber, TimelineReader) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	registry, err := ctx.Plugin(sessionprojection.Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := registerProjection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store, _ := cordis.Get(ctx, session.Key)
	if store == nil {
		t.Fatal("sessions service missing")
	}
	return ctx, store, registry, reader
}

// pj2Append appends one Timeline record with JSON-shaped data.
func pj2Append(t *testing.T, s *session.Session, recordType string, data any) session.SessionSeq {
	t.Helper()
	value, err := toJSONValue(data)
	if err != nil {
		t.Fatal(err)
	}
	seq, err := session.AppendPluginRecord(s, recordType, value)
	if err != nil {
		t.Fatalf("append %s: %v", recordType, err)
	}
	return seq
}

func pj2JSON(t *testing.T, value any) any {
	t.Helper()
	out, err := toJSONValue(value)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProjectionWireViewIsTheStateViewAndLegacyImportSelectsTheTree(t *testing.T) {
	state := initState("record-owners", 1, 0)
	tree := mustTaskTree(t, map[string]any{"id": "plan", "title": "Plan", "description": "", "tasks": []any{}, "createdAt": float64(1)})
	base := func(extra map[string]any) map[string]any {
		out := map[string]any{"version": float64(1), "sessionId": "record-owners"}
		for key, value := range extra {
			out[key] = value
		}
		return out
	}
	selected := foldRecord(state, RecordTree, base(map[string]any{"callId": "start", "tree": treeJSON(t, tree)}))
	selected = foldRecord(selected, RecordSelect, base(map[string]any{"callId": "start", "treeId": "plan"}))
	if view := createProjection().Wire.View(selected); view != any(selected.View) {
		t.Fatal("the wire view is not the state view")
	}
	note := map[string]any{
		"id": "note-0000000000000001", "target": map[string]any{"kind": "tree", "tree": "plan"},
		"text": "What remains?", "createdAt": float64(1), "reply": nil,
	}
	imported := foldRecord(state, RecordImport, base(map[string]any{"callId": "legacy", "tree": treeJSON(t, tree), "annotations": []any{note}}))
	want := []Annotation{{ID: "note-0000000000000001", Target: AnnotationTarget{Kind: "tree", Tree: "plan"}, Text: "What remains?", CreatedAt: 1}}
	if imported.View.ActiveTreeID != "plan" || !reflect.DeepEqual(imported.View.Trees, []Tree{tree}) || !reflect.DeepEqual(imported.View.Annotations, want) {
		t.Fatalf("imported view = %#v", imported.View)
	}
}

func TestProjectionCopiesTheSelectedForestAtTheForkPoint(t *testing.T) {
	ctx, store, _, reader := pj2Host(t)
	source, err := store.Create(ctx, "fork-source", nil)
	if err != nil {
		t.Fatal(err)
	}
	sid := string(source.ID())
	first := mustTree(t, map[string]any{"id": "first", "title": "First plan", "description": "", "tasks": []any{}, "createdAt": float64(1)})
	task := map[string]any{
		"id": "verify", "parent": nil, "title": "Verify recovery", "description": "",
		"status": "active", "done": []any{float64(2), float64(3)}, "timeShare": 1.5, "remaining": float64(0), "mode": "serial",
		"note": "", "details": "", "priority": nil, "createdAt": float64(2), "updatedAt": float64(3),
	}
	second := mustTree(t, map[string]any{"id": "second", "title": "Second plan", "description": "", "createdAt": float64(2), "tasks": []any{task}})
	pj2Append(t, source, RecordTree, TreeRecord{Version: 1, SessionID: sid, CallID: "first", Tree: first})
	pj2Append(t, source, RecordTree, TreeRecord{Version: 1, SessionID: sid, CallID: "second", Tree: second})
	target := AnnotationTarget{Kind: "tree", Tree: "second"}
	note := Annotation{ID: "note-0000000000000001", Target: target, Text: "Keep the first two checks.", CreatedAt: 4}
	control := Annotation{ID: "note-0000000000000002", Target: target, Text: "Pause here.", CreatedAt: 5,
		Control: &Control{Action: "pause", Delivery: "sending"}}
	pj2Append(t, source, RecordAnnotation, AnnotationRecord{Version: 1, SessionID: sid, Annotation: note})
	pj2Append(t, source, RecordAnnotation, AnnotationRecord{Version: 1, SessionID: sid, Annotation: control})
	pj2Append(t, source, RecordDelivery, DeliveryRecord{Version: 1, SessionID: sid, ID: control.ID, Delivery: "accepted"})
	cut := pj2Append(t, source, RecordPriority, PriorityRecord{Version: 1, SessionID: sid, TreeID: "second", TaskID: "verify", Priority: "P1", CreatedAt: 6})
	pj2Append(t, source, RecordRemove, RemovalRecord{Version: 1, SessionID: sid, TreeID: "first"})

	fork, err := store.Fork(ctx, source, &cut, "fork-child")
	if err != nil {
		t.Fatal(err)
	}
	forkState := reader.StateOf(fork)
	if ids := treeIDs(forkState.View.Trees); !reflect.DeepEqual(ids, []string{"first", "second"}) {
		t.Fatalf("fork trees = %v", ids)
	}
	if forkState.View.ActiveTreeID != "second" {
		t.Fatalf("fork selection = %q", forkState.View.ActiveTreeID)
	}
	copied := forkState.View.Trees[1].Tasks[0]
	if copied.Status != "active" || copied.Done != [2]float64{2, 3} || copied.TimeShare != 1.5 || copied.Priority != "P1" {
		t.Fatalf("fork task = %#v", copied)
	}
	if !reflect.DeepEqual(forkState.View.Annotations, []Annotation{note}) {
		t.Fatalf("fork annotations = %#v", forkState.View.Annotations)
	}
	if len(forkState.Calls) != 0 {
		t.Fatalf("fork calls = %#v", forkState.Calls)
	}
	sourceView := reader.StateOf(source).View
	if len(sourceView.Annotations) != 2 || !reflect.DeepEqual(sourceView.Annotations[0], note) ||
		sourceView.Annotations[1].Control == nil || sourceView.Annotations[1].Control.Delivery != "accepted" || sourceView.Annotations[1].Control.Outcome != nil {
		t.Fatalf("source annotations = %#v", sourceView.Annotations)
	}
	if ids := treeIDs(sourceView.Trees); !reflect.DeepEqual(ids, []string{"second"}) {
		t.Fatalf("source trees = %v", ids)
	}
	pj2Append(t, source, RecordReply, ReplyRecord{Version: 1, SessionID: sid, ID: control.ID, Text: "I can pause after the check.", CreatedAt: 7})
	last := reader.StateOf(source).View.Annotations[1]
	if last.Control == nil || last.Control.Outcome == nil || last.Control.Outcome.Status != "answered" {
		t.Fatalf("answered control = %#v", last.Control)
	}
	afterReply, err := store.Fork(ctx, source, nil, "fork-after-reply")
	if err != nil {
		t.Fatal(err)
	}
	if got := reader.StateOf(afterReply).View.Annotations; !reflect.DeepEqual(got, []Annotation{note}) {
		t.Fatalf("after-reply fork annotations = %#v", got)
	}

	completed := second
	completed.Tasks = append([]Task{}, second.Tasks...)
	completed.Tasks[0].Priority = "P1"
	completed.Tasks[0].Status = "done"
	completed.Tasks[0].Done = [2]float64{3, 3}
	completed.Tasks[0].UpdatedAt = 7
	pj2Append(t, fork, RecordTree, TreeRecord{Version: 1, SessionID: string(fork.ID()), CallID: "child-update", Tree: completed})
	nested, err := store.Fork(ctx, fork, nil, "fork-grandchild")
	if err != nil {
		t.Fatal(err)
	}
	nestedView, forkView := reader.StateOf(nested).View, reader.StateOf(fork).View
	if !reflect.DeepEqual(nestedView.Trees, forkView.Trees) {
		t.Fatalf("nested trees = %#v", nestedView.Trees)
	}
	if nestedView.Trees[1].Tasks[0].Done != [2]float64{3, 3} {
		t.Fatalf("nested done = %v", nestedView.Trees[1].Tasks[0].Done)
	}
	if !reflect.DeepEqual(nestedView.Annotations, []Annotation{note}) {
		t.Fatalf("nested annotations = %#v", nestedView.Annotations)
	}
	if done := reader.StateOf(source).View.Trees[0].Tasks[0].Done; done != [2]float64{2, 3} {
		t.Fatalf("source done = %v", done)
	}
}

func TestProjectionReplaysPlansAndLimitsTheLiveReportViewWithoutDeletingHistory(t *testing.T) {
	ctx, store, registry, reader := pj2Host(t)
	s, err := store.Create(ctx, "replay", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	sid := string(s.ID())
	var events []session.SessionEvent
	if _, err := session.OnEvent(ctx, func(owner *session.Session, event session.SessionEvent) {
		if owner == s {
			events = append(events, event)
		}
	}); err != nil {
		t.Fatal(err)
	}
	tree := mustTree(t, map[string]any{"id": "work", "title": "Recovery", "description": "", "tasks": []any{}, "createdAt": float64(1)})
	pj2Append(t, s, RecordTree, TreeRecord{Version: 1, SessionID: sid, CallID: "tree", Tree: tree})
	reportRaw := map[string]any{
		"id": "one", "level": 0, "start": float64(0), "end": float64(60000), "policy": "test", "children": []any{},
		"source": "no-activity", "toolCount": 0, "covered": 0, "contextSeq": 0,
		"summary": map[string]any{"progress": []any{"No activity."}, "uncertainties": []any{}, "userActions": []any{}},
	}
	report := mustReport(t, reportRaw)
	for _, field := range []string{"start", "end", "createdAt"} {
		damaged := withMapField(reportRaw, field, float64(9007199254740991))
		current := reader.StateOf(s)
		if got := foldRecord(current, RecordReport, map[string]any{"version": float64(1), "sessionId": sid, "report": damaged}); got != current {
			t.Fatalf("a report with an unsafe %s was accepted", field)
		}
	}
	pj2Append(t, s, RecordReport, ReportRecord{Version: 1, SessionID: sid, Report: report})
	annotation := Annotation{ID: "note-0000000000000001", Target: AnnotationTarget{Kind: "report", Report: "one"},
		Text: "Check the previous result.", CreatedAt: report.End}
	pj2Append(t, s, RecordAnnotation, AnnotationRecord{Version: 1, SessionID: sid, Annotation: annotation})
	if got := reader.StateOf(s).View.Annotations; !reflect.DeepEqual(got, []Annotation{annotation}) {
		t.Fatalf("annotations = %#v", got)
	}
	later := report
	later.ID, later.Start, later.End = "two", 604800000, 604860001
	pj2Append(t, s, RecordReport, ReportRecord{Version: 1, SessionID: sid, Report: later})
	if ids := reportIDs(reader.StateOf(s).View.Reports); !reflect.DeepEqual(ids, []string{"two"}) {
		t.Fatalf("reports = %v", ids)
	}
	if got := reader.StateOf(s).View.Annotations; len(got) != 0 {
		t.Fatalf("expired annotations = %#v", got)
	}
	count := func(recordType string) int {
		total := 0
		for _, event := range events {
			if record, ok := session.PluginRecordOf(event); ok && string(record.Type) == recordType {
				total++
			}
		}
		return total
	}
	if count(RecordReport) != 2 || count(RecordAnnotation) != 1 {
		t.Fatalf("log records: reports %d, annotations %d", count(RecordReport), count(RecordAnnotation))
	}
	if err := registry.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(sessionprojection.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	resumed, err := registerProjection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	view := resumed.StateOf(s).View
	if !reflect.DeepEqual(view.Trees, []Tree{tree}) || !reflect.DeepEqual(reportIDs(view.Reports), []string{"two"}) || len(view.Annotations) != 0 {
		t.Fatalf("resumed view = %#v", view)
	}
	fork, err := store.Fork(ctx, s, nil, "fork")
	if err != nil {
		t.Fatal(err)
	}
	child := resumed.StateOf(fork)
	if !reflect.DeepEqual(child.View.Trees, []Tree{tree}) || len(child.View.Reports) != 0 {
		t.Fatalf("fork view = %#v", child.View)
	}
	if child.LastReportEnd != float64(fork.Header().CreatedAt) {
		t.Fatalf("fork lastReportEnd = %v, createdAt %v", child.LastReportEnd, fork.Header().CreatedAt)
	}
}

// treeIDs lists tree identities.
func treeIDs(trees []Tree) []string {
	ids := make([]string, len(trees))
	for index, tree := range trees {
		ids[index] = tree.ID
	}
	return ids
}
