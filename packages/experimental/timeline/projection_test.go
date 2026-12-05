// Port of DSH packages/experimental/timeline/tests/projection.spec.ts:
// durable plugin projection replay, activity brackets, and report retention.

package timeline

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// projectionHeader is a fresh session header.
func projectionHeader(id string) session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 1}
}

// initState starts a projection at the given inherited offset.
func initState(id string, createdAt int64, inherited int) *TimelineState {
	header := projectionHeader(id)
	header.CreatedAt = createdAt
	return createProjection().Init(header, session.SessionLogOffset(inherited))
}

// foldWith folds one record described as JSON-shaped data.
func foldWith(state *TimelineState, recordType string, data any) *TimelineState {
	return foldRecord(state, recordType, data)
}

func mustTaskTree(t *testing.T, raw map[string]any) Tree {
	t.Helper()
	return mustTree(t, raw)
}

func TestRejectsInvalidRecordsAtReplayAndKeepsTheSelectedTree(t *testing.T) {
	state := initState("record-owners", 1, 0)
	tree := mustTaskTree(t, map[string]any{"id": "plan", "title": "Plan", "description": "", "tasks": []any{}, "createdAt": float64(1)})
	withTree := foldWith(state, RecordTree, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "callId": "start", "tree": treeJSON(t, tree),
	})
	if withTree == state {
		t.Fatal("the tree record was rejected")
	}
	note := map[string]any{
		"id": "note-0000000000000001", "target": map[string]any{"kind": "tree", "tree": "plan"},
		"text": "What remains?", "createdAt": float64(1), "reply": nil,
	}
	withNote := foldWith(withTree, RecordAnnotation, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "annotation": note,
	})
	if withNote == withTree {
		t.Fatal("the annotation was rejected")
	}
	selected := foldWith(withNote, RecordSelect, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "callId": "start", "treeId": "plan",
	})
	if !reflect.DeepEqual(selected.Calls, []Call{{ID: "start", Tree: "plan"}}) {
		t.Fatalf("calls = %#v", selected.Calls)
	}
	answered := foldWith(selected, RecordReply, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "id": note["id"], "text": "Check recovery.", "createdAt": float64(2),
	})
	if answered == selected || answered.View.Annotations[0].Reply == nil || answered.View.Annotations[0].Reply.Text != "Check recovery." {
		t.Fatalf("reply = %#v", answered.View.Annotations)
	}
	for _, recordType := range []string{RecordImport, RecordImportReady, RecordRemove, RecordAnnotation, RecordDelivery, RecordReply, RecordSelect, RecordReport, RecordFailure} {
		if got := foldWith(answered, recordType, nil); got != answered {
			t.Fatalf("%s with nil data changed the state", recordType)
		}
	}
	for name, test := range map[string]struct {
		recordType string
		data       any
	}{
		"remove missing": {RecordRemove, map[string]any{"version": float64(1), "sessionId": "record-owners", "treeId": "missing"}},
		"select missing": {RecordSelect, map[string]any{"version": float64(1), "sessionId": "record-owners", "callId": "start", "treeId": "missing"}},
		"duplicate annotation": {RecordAnnotation, map[string]any{
			"version": float64(1), "sessionId": "record-owners", "annotation": note,
		}},
		"unknown target tree": {RecordAnnotation, map[string]any{
			"version": float64(1), "sessionId": "record-owners",
			"annotation": withMapField(note, "id", "note-0000000000000002", "target", map[string]any{"kind": "tree", "tree": "missing"}),
		}},
		"reply on append": {RecordAnnotation, map[string]any{
			"version": float64(1), "sessionId": "record-owners",
			"annotation": withMapField(note, "id", "note-0000000000000003", "reply", map[string]any{"text": "Answer", "createdAt": float64(2)}),
		}},
		"control on append": {RecordAnnotation, map[string]any{
			"version": float64(1), "sessionId": "record-owners",
			"annotation": withMapField(note, "id", "note-0000000000000004",
				"control", map[string]any{"action": "pause", "delivery": "accepted", "outcome": nil}),
		}},
		"delivery without control": {RecordDelivery, map[string]any{
			"version": float64(1), "sessionId": "record-owners", "id": "note-0000000000000001", "delivery": "accepted",
		}},
		"duplicate reply": {RecordReply, map[string]any{
			"version": float64(1), "sessionId": "record-owners", "id": note["id"], "text": "Check recovery.", "createdAt": float64(2),
		}},
		"unknown priority task": {RecordPriority, map[string]any{
			"version": float64(1), "sessionId": "record-owners", "treeId": "plan", "taskId": "missing",
			"priority": "P0", "createdAt": float64(2),
		}},
		"import with reply": {RecordImport, map[string]any{
			"version": float64(1), "sessionId": "record-owners", "callId": "import", "tree": treeJSON(t, tree),
			"annotations": []any{note},
		}},
	} {
		if got := foldWith(answered, test.recordType, test.data); got != answered {
			t.Fatalf("%s changed the state", name)
		}
	}

	full := *answered
	fullView := *answered.View
	fullView.Annotations = make([]Annotation, MaxAnnotations)
	for index := range fullView.Annotations {
		fullView.Annotations[index] = Annotation{
			ID: "note-" + hex16(index), Target: AnnotationTarget{Kind: "tree", Tree: "plan"},
			Text: "What remains?", CreatedAt: 1,
		}
	}
	full.View = &fullView
	newNote := map[string]any{
		"id": "note-000000000000ffff", "target": map[string]any{"kind": "tree", "tree": "plan"},
		"text": "What remains?", "createdAt": float64(1), "reply": nil,
	}
	imported := foldWith(state, RecordImport, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "callId": "legacy", "tree": treeJSON(t, tree),
		"annotations": []any{note},
	})
	if imported.View.ActiveTreeID != "plan" || len(imported.View.Trees) != 1 || len(imported.View.Annotations) != 1 {
		t.Fatalf("imported = %#v", imported.View)
	}
	if got := foldWith(state, RecordImportReady, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "callId": "unprepared",
	}); got != state {
		t.Fatal("an unprepared import marker was accepted")
	}
	if got := foldWith(&full, RecordImport, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "callId": "import", "tree": treeJSON(t, tree),
		"annotations": []any{newNote},
	}); got != &full {
		t.Fatal("an import past the discussion limit was accepted")
	}
	if got := foldWith(&full, RecordAnnotation, map[string]any{
		"version": float64(1), "sessionId": "record-owners", "annotation": newNote,
	}); got != &full {
		t.Fatal("an annotation past the discussion limit was accepted")
	}
}

func TestReplaysOwnedTurnBracketsIncludingRecovery(t *testing.T) {
	state := initState("timing", 10000, 2)
	events := []session.SessionEvent{
		{Type: session.EventTurnStart, Seq: 0, Time: 0},
		{Type: session.EventTurnEnd, Seq: 1, Time: 1000},
		{Type: session.EventTurnStart, Seq: 2, Time: 20000},
		{Type: session.EventTurnEnd, Seq: 3, Time: 80000},
		{Type: session.EventTurnStart, Seq: 4, Time: 3680000},
	}
	projection := createProjection()
	for _, event := range events {
		state = projection.Apply(state, event)
	}
	want := Activity{Start: 10000, OlderWorkMs: 0, Ranges: []TimeRange{{20000, 80000}}, Open: ptr(3680000.0)}
	if !reflect.DeepEqual(state.Activity, want) {
		t.Fatalf("activity = %#v", state.Activity)
	}
}

func TestBoundsActivityTimingWithoutLosingUncoveredWork(t *testing.T) {
	state := initState("old-activity", 0, 0)
	projection := createProjection()
	const hour = 3600000
	for index := 0; index < 400; index++ {
		start := float64(index * hour)
		state = projection.Apply(state, session.SessionEvent{Type: session.EventTurnStart, Seq: session.SessionSeq(index * 2), Time: int64(start)})
		state = projection.Apply(state, session.SessionEvent{Type: session.EventTurnEnd, Seq: session.SessionSeq(index*2 + 1), Time: int64(start + 1000)})
	}
	if got, want := state.Activity.Start, float64(399*hour+1000-HistoryMs); got != want {
		t.Fatalf("start = %v, want %v", got, want)
	}
	if got := state.Activity.OlderWorkMs; got != 232000 {
		t.Fatalf("older work = %v", got)
	}
	if len(state.Activity.Ranges) != 168 {
		t.Fatalf("ranges = %d", len(state.Activity.Ranges))
	}
	report := mustReport(t, map[string]any{
		"id": "old-base", "level": 0, "start": float64(0), "end": float64(399*hour + 1000), "policy": "[60000]",
		"children": []any{}, "source": "no-activity", "toolCount": 0, "covered": 0, "contextSeq": 0,
		"summary": map[string]any{"progress": []any{"No activity."}, "uncertainties": []any{}, "userActions": []any{}},
	})
	if _, ok := reportRanges(report, &state.Activity); ok {
		t.Fatal("ranges were invented before the retained window")
	}
	folded := foldWith(state, RecordReport, map[string]any{
		"version": float64(1), "sessionId": "old-activity", "report": reportValue(t, report),
	})
	if folded.Activity.OlderWorkMs != 0 {
		t.Fatalf("older work after a base report = %v", folded.Activity.OlderWorkMs)
	}
}

func TestKeepsTheDeclaredFailureIdentity(t *testing.T) {
	record := map[string]any{"version": float64(1), "sessionId": "replay", "id": "failed-report", "message": "Request timed out."}
	decoded, err := zDecode[FailureRecord](failureRecordSchema, record)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.ID != "failed-report" || decoded.Message != "Request timed out." {
		t.Fatalf("decoded = %#v", decoded)
	}
	invalid := map[string]any{"version": float64(1), "sessionId": "replay", "id": "", "message": "Request timed out."}
	if _, err := zDecode[FailureRecord](failureRecordSchema, invalid); err == nil {
		t.Fatal("an empty failure id was accepted")
	}
}

func TestKeepsReportDiscussionsOnAppendAndDropsThemOnExpiry(t *testing.T) {
	state := initState("report-discussions", 0, 0)
	save := func(id string, end float64) {
		state = foldWith(state, RecordReport, map[string]any{
			"version": float64(1), "sessionId": "report-discussions",
			"report": map[string]any{
				"id": id, "level": 0, "start": end - 1, "end": end, "policy": "[60000]", "children": []any{},
				"source": "no-activity", "toolCount": 0, "covered": 0, "contextSeq": 0,
				"summary": map[string]any{"progress": []any{"No activity."}, "uncertainties": []any{}, "userActions": []any{}},
			},
		})
	}
	save("first", 1)
	state = foldWith(state, RecordAnnotation, map[string]any{
		"version": float64(1), "sessionId": "report-discussions",
		"annotation": map[string]any{
			"id": "note-0000000000000001", "target": map[string]any{"kind": "report", "report": "first"},
			"text": "Is the task still active?", "createdAt": float64(1), "reply": nil,
		},
	})
	annotations := state.View.Annotations
	if len(annotations) != 1 {
		t.Fatalf("annotations = %#v", annotations)
	}
	save("second", 2)
	if &state.View.Annotations[0] != &annotations[0] && !reflect.DeepEqual(state.View.Annotations, annotations) {
		t.Fatal("an unrelated report changed the discussions")
	}
	save("first", 2)
	if ids := reportIDs(state.View.Reports); !reflect.DeepEqual(ids, []string{"second", "first"}) {
		t.Fatalf("reports = %v", ids)
	}
	if !reflect.DeepEqual(state.View.Annotations, annotations) {
		t.Fatal("replacing a report changed the discussions")
	}
	save("recent", HistoryMs+3)
	if ids := reportIDs(state.View.Reports); !reflect.DeepEqual(ids, []string{"recent"}) {
		t.Fatalf("retained reports = %v", ids)
	}
	if len(state.View.Annotations) != 0 {
		t.Fatalf("expired discussions = %#v", state.View.Annotations)
	}
	report := state.View.Reports[0]
	reports := make([]IntervalReport, 5*(HistoryMs/MinuteMs))
	for index := range reports {
		reports[index] = report
		reports[index].ID = "report-" + itoa(index)
	}
	view := *state.View
	view.Reports = reports
	state = state.withView(view)
	save("newest", report.End+1)
	if len(state.View.Reports) != len(reports) {
		t.Fatalf("reports = %d", len(state.View.Reports))
	}
	if state.View.Reports[0].ID != reports[1].ID || state.View.Reports[len(state.View.Reports)-1].ID != "newest" {
		t.Fatalf("reports = %v", reportIDs(state.View.Reports))
	}
}

func TestSkipsAMalformedInheritedRecord(t *testing.T) {
	state := initState("damaged-fork", 1, 1)
	malformed := session.SessionEvent{Type: RecordTree, Seq: 0, Time: 1, Ignorable: true, Data: nil}
	if got := createProjection().Apply(state, malformed); got != state {
		t.Fatal("a malformed inherited record changed the state")
	}
}

// withMapField copies an object and replaces fields.
func withMapField(source map[string]any, replacements ...any) map[string]any {
	out := map[string]any{}
	for key, value := range source {
		out[key] = value
	}
	for index := 0; index+1 < len(replacements); index += 2 {
		out[replacements[index].(string)] = replacements[index+1]
	}
	return out
}

// treeJSON re-encodes a tree for record data.
func treeJSON(t *testing.T, tree Tree) any {
	t.Helper()
	value, err := toJSONValue(tree)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// reportValue re-encodes a report for record data.
func reportValue(t *testing.T, report IntervalReport) any {
	t.Helper()
	value, err := toJSONValue(report)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// reportIDs lists report identities.
func reportIDs(reports []IntervalReport) []string {
	ids := make([]string, len(reports))
	for index, report := range reports {
		ids[index] = report.ID
	}
	return ids
}

// hex16 is a 16-digit lowercase hex number (note ids).
func hex16(value int) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 16)
	for index := 15; index >= 0; index-- {
		out[index] = digits[value&0xf]
		value >>= 4
	}
	return string(out)
}

// Compile-time guard that a folded object stays a valid sf.Value.
var _ = func() bool { _, ok := sf.AsObject(sf.Value(nil)); return !ok }
