// Port of DSH packages/experimental/timeline/tests/storage.spec.ts and
// tests/persistence.spec.ts: the owner edit channel, live Session writes, and
// the durable record shapes DSH appends.

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

// ownerPeer creates one owner peer on the mounted connection service.
func (f *timelineFixture) ownerPeer() connection.PeerScope {
	t := f.t
	t.Helper()
	service, ok := cordis.Get(f.ctx, connection.Key)
	if !ok || service == nil {
		t.Fatal("the connection service is missing")
	}
	peer, err := service.CreatePeer(f.ctx, connection.PeerOptions{
		Principal: connection.Principal{Kind: connection.PrincipalOwner}, Interactions: connection.InteractionsAnswer,
	})
	if err != nil {
		t.Fatal(err)
	}
	return peer
}

// rpc calls the Timeline channel directly with one peer.
func (f *timelineFixture) rpc(method string, payload any, peer connection.PeerScope) (connection.ConnectionRpcHandlerResult, error) {
	raw := json.RawMessage(nil)
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			f.t.Fatal(err)
		}
		raw = encoded
	}
	return f.storage().handleRPC(method, raw, context.Background(), peer)
}

func TestProtocolMatchesThePublishedClientContract(t *testing.T) {
	if TimelineChannel != "/timeline" || TimelineEdit != "edit" || TimelineLocale != "locale" {
		t.Fatalf("protocol = %q %q %q", TimelineChannel, TimelineEdit, TimelineLocale)
	}
	valid := []map[string]any{
		{"action": "import", "sessionId": "s", "id": "i", "content": "{}"},
		{"action": "import", "sessionId": "s", "id": "i", "content": "{}", "copy": true, "continue": true},
		{"action": "remove", "sessionId": "s", "tree": "t"},
		{"action": "remove", "sessionId": "s", "tree": "t", "draft": true},
		{"action": "control", "sessionId": "s", "target": map[string]any{"kind": "tree", "tree": "t"}, "id": "note-0000000000000001", "intent": "pause", "text": "Pause."},
		{"action": "delivery", "sessionId": "s", "id": "note-0000000000000001", "delivery": "accepted"},
		{"action": "annotate", "sessionId": "s", "target": map[string]any{"kind": "report", "report": "r"}, "id": "note-0000000000000001", "text": "Check."},
		{"action": "priority", "sessionId": "s", "tree": "t", "task": "x", "priority": "P0"},
		{"action": "priority", "sessionId": "s", "tree": "t", "task": "x", "priority": nil},
	}
	for _, value := range valid {
		if _, err := parseUserEdit(value); err != nil {
			t.Fatalf("%v: %v", value, err)
		}
	}
	invalid := []map[string]any{
		{"action": "unknown", "sessionId": "s"},
		{"action": "remove", "sessionId": "s", "tree": "t", "extra": true},
		{"action": "delivery", "sessionId": "s", "id": "note-0000000000000001", "delivery": "sending"},
		{"action": "control", "sessionId": "s", "target": map[string]any{"kind": "report", "report": "r"}, "id": "note-0000000000000001", "intent": "pause", "text": "Pause."},
		{"action": "annotate", "sessionId": "", "target": map[string]any{"kind": "tree", "tree": "t"}, "id": "note-0000000000000001", "text": "Check."},
		{"action": "annotate", "sessionId": "s", "target": map[string]any{"kind": "tree", "tree": "t"}, "id": "not-a-note", "text": "Check."},
		{"action": "priority", "sessionId": "s", "tree": "t", "task": "x", "priority": "P9"},
		{"action": "import", "sessionId": "s", "id": "i"},
	}
	for _, value := range invalid {
		if _, err := parseUserEdit(value); err == nil {
			t.Fatalf("%v was accepted", value)
		}
	}
}

func TestOwnerRPCRejectsNonOwnerAndUnknownMethods(t *testing.T) {
	f := setupTimelineHost(t, nil, true)
	if result, err := f.rpc(TimelineLocale, "zh-CN", nil); err != nil || result.OK || result.Error == nil ||
		result.Error.Code != "timeline/forbidden" || result.Error.Message != "Timeline requests require owner access." {
		t.Fatalf("nil peer = %#v, %v", result, err)
	}
	service, _ := cordis.Get(f.ctx, connection.Key)
	guest, err := service.CreatePeer(f.ctx, connection.PeerOptions{Principal: connection.Principal{Kind: "guest"}})
	if err != nil {
		t.Fatal(err)
	}
	if result, _ := f.rpc(TimelineEdit, map[string]any{"action": "remove", "sessionId": "s", "tree": "t"}, guest); result.OK {
		t.Fatal("a non-owner peer edited Timeline")
	}
	owner := f.ownerPeer()
	if result, _ := f.rpc("unknown", nil, owner); result.OK {
		t.Fatal("an unknown method was accepted")
	}
}

func TestOwnerLocaleAndEditsTravelThroughTheChannel(t *testing.T) {
	f := setupTimelineHost(t, nil, true)
	owner := f.ownerPeer()
	language := ""
	f.storage().setBrowserLanguage = func(value string) { language = value }
	if result, err := f.rpc(TimelineLocale, "zh-CN", owner); err != nil || !result.OK {
		t.Fatalf("locale = %#v, %v", result, err)
	}
	if language != "zh-CN" {
		t.Fatalf("browser language = %q", language)
	}
	if result, err := f.rpc(TimelineLocale, "xx", owner); err != nil || result.OK || result.Error == nil ||
		result.Error.Code != "timeline/request-failed" {
		t.Fatalf("invalid locale = %#v, %v", result, err)
	}

	tree := f.startTree("Review recovery")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "check", "title": "Check recovery", "status": "active", "done": []any{1, 3}},
	}})
	noteID := newID("note", "")
	result, err := f.rpc(TimelineEdit, map[string]any{
		"action": "annotate", "sessionId": string(f.agent.Session().ID()), "id": noteID,
		"target": map[string]any{"kind": "task", "tree": tree, "task": "check"},
		"text":   "Check the saved recovery result.",
	}, owner)
	if err != nil || !result.OK {
		t.Fatalf("annotate = %#v, %v", result, err)
	}
	annotate, ok := result.Value.(*AnnotateResult)
	if !ok || annotate.Action != "annotate" || annotate.Annotation.ID != noteID || annotate.Context == nil {
		t.Fatalf("annotate value = %#v", result.Value)
	}
	if context, ok := annotate.Context.(TaskContext); !ok || context.TaskTitle == nil || *context.TaskTitle != "Check recovery" ||
		context.Progress == nil || context.Progress.Status != "active" {
		t.Fatalf("annotate context = %#v", annotate.Context)
	}
	if result, err := f.rpc(TimelineEdit, map[string]any{
		"action": "priority", "sessionId": string(f.agent.Session().ID()), "tree": tree, "task": "check", "priority": "P0",
	}, owner); err != nil || !result.OK {
		t.Fatalf("priority = %#v, %v", result, err)
	}
	if got := f.view().Trees[0].Tasks[0].Priority; got != "P0" {
		t.Fatalf("priority = %q", got)
	}
	if result, err := f.rpc(TimelineEdit, map[string]any{
		"action": "priority", "sessionId": string(f.agent.Session().ID()), "tree": tree, "task": "missing", "priority": "P0",
	}, owner); err != nil || result.OK {
		t.Fatalf("an unknown task took a priority: %#v, %v", result, err)
	}
	control, err := f.rpc(TimelineEdit, map[string]any{
		"action": "control", "sessionId": string(f.agent.Session().ID()), "target": map[string]any{"kind": "tree", "tree": tree},
		"id": newID("note", ""), "intent": "pause", "text": "Pause at a safe checkpoint.",
	}, owner)
	if err != nil || !control.OK {
		t.Fatalf("control = %#v, %v", control, err)
	}
	controlValue, _ := control.Value.(*ControlResult)
	if controlValue == nil || controlValue.Action != "control" || controlValue.Annotation.Control == nil ||
		controlValue.Annotation.Control.Delivery != "sending" || !controlValue.Dispatch {
		t.Fatalf("control value = %#v", control.Value)
	}
	if _, err := f.rpc(TimelineEdit, map[string]any{
		"action": "delivery", "sessionId": string(f.agent.Session().ID()), "id": controlValue.Annotation.ID, "delivery": "unknown",
	}, owner); err != nil {
		t.Fatal(err)
	}
	// A saved non-sending delivery is a no-op.
	if result, err := f.rpc(TimelineEdit, map[string]any{
		"action": "delivery", "sessionId": string(f.agent.Session().ID()), "id": controlValue.Annotation.ID, "delivery": "accepted",
	}, owner); err != nil || !result.OK {
		t.Fatalf("repeat delivery = %#v, %v", result, err)
	}
	removal, err := f.rpc(TimelineEdit, map[string]any{
		"action": "remove", "sessionId": string(f.agent.Session().ID()), "tree": tree,
	}, owner)
	if err != nil || !removal.OK {
		t.Fatalf("remove = %#v, %v", removal, err)
	}
	if removed, _ := removal.Value.(*RemoveResult); removed == nil || !removed.Removed {
		t.Fatalf("remove value = %#v", removal.Value)
	}
	if len(f.view().Trees) != 0 {
		t.Fatalf("trees = %#v", f.view().Trees)
	}
}

func TestImportRejectsAChangedCheckpointAndReusesTheSameOne(t *testing.T) {
	f := setupTimelineHost(t, nil, true)
	owner := f.ownerPeer()
	tree := mustTaskTree(t, map[string]any{"id": "plan", "title": "Imported plan", "description": "", "tasks": []any{}, "createdAt": float64(1)})
	exported := CheckpointFromTree(tree, nil, 2000, "source-session", "")
	text, err := exported.String()
	if err != nil {
		t.Fatal(err)
	}
	content := text
	request := map[string]any{
		"action": "import", "sessionId": string(f.agent.Session().ID()), "id": "import-once", "content": content,
		"continue": true,
	}
	result, err := f.rpc(TimelineEdit, request, owner)
	if err != nil || !result.OK {
		t.Fatalf("import = %#v, %v", result, err)
	}
	imported, _ := result.Value.(*ImportResult)
	if imported == nil || !imported.Notified || imported.Tree == "" {
		t.Fatalf("import value = %#v", result.Value)
	}
	// The continuation woke the agent. Imports run as Agent maintenance, which
	// (as in DSH) refuses while a turn is active, so retry once it settles.
	if err := f.agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	reused, err := f.rpc(TimelineEdit, request, owner)
	if err != nil || !reused.OK {
		t.Fatalf("retry = %#v (%+v), %v", reused, reused.Error, err)
	}
	if value, _ := reused.Value.(*ImportResult); value == nil || !value.Reused {
		t.Fatalf("retry value = %#v", reused.Value)
	}
	changed := cloneMap(request)
	other := CheckpointFromTree(mustTaskTree(t, map[string]any{"id": "plan", "title": "Another plan", "description": "", "tasks": []any{}, "createdAt": float64(1)}), nil, 2000, "source-session", "")
	otherText, err := other.String()
	if err != nil {
		t.Fatal(err)
	}
	changed["content"] = otherText
	if result, err := f.rpc(TimelineEdit, changed, owner); err != nil || result.OK {
		t.Fatalf("a reused import identity accepted another checkpoint: %#v, %v", result, err)
	}
	if result, err := f.rpc(TimelineEdit, map[string]any{
		"action": "import", "sessionId": string(f.agent.Session().ID()), "id": "broken", "content": "{",
	}, owner); err != nil || result.OK {
		t.Fatalf("a malformed checkpoint was imported: %#v, %v", result, err)
	}
}

func TestPersistedTimelineRecordsMatchTheDSHShapes(t *testing.T) {
	f := setupTimeline(t, nil)
	tree := f.startTree("Recovery review")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "check", "title": "Check recovery", "status": "active", "done": []any{1, 3}, "weight": 2.5},
	}})
	if _, err := f.edit(UserEdit{
		Action: "annotate", SessionID: string(f.agent.Session().ID()), ID: "note-0000000000000001",
		Target: &AnnotationTarget{Kind: "task", Tree: tree, Task: "check"}, Text: "Check the saved result.",
	}); err != nil {
		t.Fatal(err)
	}
	f.text(ToolReply, map[string]any{"id": "note-0000000000000001", "text": "The saved result is retained."})
	if _, err := f.edit(UserEdit{
		Action: "priority", SessionID: string(f.agent.Session().ID()), Tree: tree, Task: "check", Priority: Some(Ref("P0")),
	}); err != nil {
		t.Fatal(err)
	}
	f.flush()

	records := storedPluginRecords(t, f.root, string(f.agent.Session().ID()))
	types := make([]string, len(records))
	for index, record := range records {
		types[index] = record.recordType
	}
	want := []string{
		RecordTree, RecordTree, RecordAnnotation, RecordReply, RecordPriority,
	}
	if len(types) < len(want) || strings.Join(types[:len(want)], ",") != strings.Join(want, ",") {
		t.Fatalf("record types = %v", types)
	}
	treeRecord := records[1].json
	if !regexp.MustCompile(`^\{"version":1,"sessionId":"timeline-fixture","callId":"[^"]+","tree":\{`).MatchString(treeRecord) {
		t.Fatalf("tree record = %s", treeRecord)
	}
	for _, key := range []string{
		`"id":"check","parent":null,"title":"Check recovery","description":"","status":"active","done":[1,3],` +
			`"timeShare":2.5,"remaining":null,"mode":"serial","note":"","details":"","priority":null,` +
			`"createdAt":`,
	} {
		if !strings.Contains(treeRecord, key) {
			t.Fatalf("tree task order = %s", treeRecord)
		}
	}
	if !regexp.MustCompile(`"receipt":\{"version":1,"tree":"tree-[0-9a-f]+","title":"Recovery review","branch":null`).MatchString(treeRecord) {
		t.Fatalf("tree receipt = %s", treeRecord)
	}
	annotation := records[2].json
	if !regexp.MustCompile(`^\{"version":1,"sessionId":"timeline-fixture","annotation":\{"id":"note-0000000000000001","target":\{"kind":"task","tree":"tree-[0-9a-f]+","task":"check"\},"text":"Check the saved result\.","createdAt":[0-9.]+,"reply":null\}\}$`).MatchString(annotation) {
		t.Fatalf("annotation record = %s", annotation)
	}
	reply := records[3].json
	if !regexp.MustCompile(`^\{"version":1,"sessionId":"timeline-fixture","id":"note-0000000000000001","text":"The saved result is retained\.","createdAt":[0-9.]+\}$`).MatchString(reply) {
		t.Fatalf("reply record = %s", reply)
	}
	priority := records[4].json
	if !regexp.MustCompile(`^\{"version":1,"sessionId":"timeline-fixture","treeId":"tree-[0-9a-f]+","taskId":"check","priority":"P0","createdAt":[0-9.]+\}$`).MatchString(priority) {
		t.Fatalf("priority record = %s", priority)
	}
}

// storedRecord is one plugin record read back from the durable session log.
type storedRecord struct {
	recordType string
	json       string
}

// storedPluginRecords reopens one saved Session and returns its Timeline
// plugin records in append order.
func storedPluginRecords(t *testing.T, root, id string) []storedRecord {
	t.Helper()
	persistence, err := sessionpersistencejsonl.NewJsonlSessionPersistence(
		sessionpersistencejsonl.Config{Root: filepath.Join(root, "sessions"), Compression: sessionpersistencejsonl.CompressionNone},
		sessionpersistencejsonl.NewJsonlBackendTracker("timeline-storage-test"),
		func(string) {},
	)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := persistence.Open(context.Background(), session.SessionID(id), sessionpersistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatal(err)
	}
	records := []storedRecord{}
	for _, event := range read.Events {
		record, ok := session.PluginRecordOf(event)
		if !ok || !strings.HasPrefix(record.Type, "plugin:timeline/") {
			continue
		}
		encoded, err := sf.MarshalJS(record.Data)
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, storedRecord{recordType: record.Type, json: string(encoded)})
	}
	return records
}

// errorsAs is errors.As for a TimelineError.
func errorsAs(err error, target any) bool { return errors.As(err, target) }

// Compile-time guard: the test reads the same session directory the host writes.
var _ = os.Getenv

func TestAnnotateKeepsWholeTreeContextAndTreatsUnchangedPriorityAsANoOp(t *testing.T) {
	f := setupTimeline(t, nil)
	tree := f.startTree("Check session recovery")
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "check", "title": "Check"},
	}})
	if _, err := f.edit(UserEdit{
		Action: "priority", SessionID: string(f.agent.Session().ID()), Tree: tree, Task: "check",
		Priority: Some(Ref("")),
	}); err != nil {
		t.Fatal(err)
	}
	for _, record := range storedPluginRecords(t, f.root, string(f.agent.Session().ID())) {
		if record.recordType == RecordPriority {
			t.Fatalf("an unchanged priority was saved: %s", record.json)
		}
	}
	input := UserEdit{
		Action: "annotate", SessionID: string(f.agent.Session().ID()), ID: "note-0000000000000001",
		Target: &AnnotationTarget{Kind: "tree", Tree: tree}, Text: "Check the plan.",
	}
	value, err := f.edit(input)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := value.(*AnnotateResult)
	if saved == nil || saved.Context == nil {
		t.Fatalf("annotate = %#v", value)
	}
	context, ok := saved.Context.(TaskContext)
	if !ok || context.Kind != "tree" || context.Task != "" || context.Progress != nil || context.TreeTitle != "Check session recovery" {
		t.Fatalf("context = %#v", saved.Context)
	}
	repeated, err := f.edit(input)
	if err != nil || !sameJSON(repeated, value) {
		t.Fatalf("repeat = %#v, %v", repeated, err)
	}
	changed := input
	changed.Target = &AnnotationTarget{Kind: "report", Report: "report-missing"}
	if _, err := f.edit(changed); err == nil || !strings.Contains(err.Error(), "cannot be reused") {
		t.Fatalf("identity reuse = %v", err)
	}
	unknown := input
	unknown.ID = "note-0000000000000002"
	unknown.Target = &AnnotationTarget{Kind: "report", Report: "report-missing"}
	if _, err := f.edit(unknown); err == nil || !strings.Contains(err.Error(), "Unknown Timeline report") {
		t.Fatalf("unknown report = %v", err)
	}
}

func TestRejectsEditsAgainstUnavailableTargetsAndUnacknowledgedSessions(t *testing.T) {
	f := setupTimeline(t, nil)
	id := string(f.agent.Session().ID())
	if _, err := f.edit(UserEdit{Action: "remove", SessionID: "unknown", Tree: "missing"}); err == nil ||
		!strings.Contains(err.Error(), "Open the conversation") {
		t.Fatalf("unknown session = %v", err)
	}
	if _, err := f.edit(UserEdit{
		Action: "delivery", SessionID: id, ID: "note-0000000000000001", Delivery: "accepted",
	}); err == nil || !strings.Contains(err.Error(), "Unknown Timeline control request") {
		t.Fatalf("delivery without control = %v", err)
	}
	if _, err := f.edit(UserEdit{
		Action: "priority", SessionID: id, Tree: "missing", Task: "absent", Priority: Some(Ref("P1")),
	}); err == nil || !strings.Contains(err.Error(), "Unknown available Timeline task") {
		t.Fatalf("unknown priority task = %v", err)
	}
	storage := f.storage()
	storage.flushHook = func(*session.Session) (bool, error) { return false, nil }
	if _, err := storage.Edit(UserEdit{Action: "remove", SessionID: id, Tree: "missing"}); err == nil ||
		!strings.Contains(err.Error(), "durable session persistence") {
		t.Fatalf("failed flush = %v", err)
	}
	storage.flushHook = nil
	header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: "offline", CreatedAt: 1}
	offline, err := session.NewSession("offline", nil, header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Append(offline, RecordTree, func(*TimelineState) (any, error) {
		return TreeRecord{Version: 1, SessionID: "offline", CallID: "offline", Tree: Tree{ID: "offline", Title: "Offline", Tasks: []Task{}, CreatedAt: 1}}, nil
	}); err == nil || !strings.Contains(err.Error(), "live session") {
		t.Fatalf("detached append = %v", err)
	}
}

func TestPreservesConcurrentTaskPatchesAndRejectsInvalidEdits(t *testing.T) {
	f := setupTimeline(t, nil)
	f.startTree("Release checks")
	type outcome struct{ err error }
	results := make(chan outcome, 2)
	for _, id := range []string{"first", "second"} {
		go func(id string) {
			_, err := f.tool(ToolTasks, map[string]any{"tasks": []any{
				map[string]any{"id": id, "title": "Check " + id, "status": "active"},
			}})
			results <- outcome{err: err}
		}(id)
	}
	for range 2 {
		if result := <-results; result.err != nil {
			t.Fatalf("concurrent patch: %v", result.err)
		}
	}
	before := f.view()
	ids := make([]string, len(before.Trees[0].Tasks))
	for index, task := range before.Trees[0].Tasks {
		ids[index] = task.ID
	}
	// DSH's single event loop orders the two submissions; Go goroutines reach
	// the per-session queue in either order, so only the set is fixed.
	sort.Strings(ids)
	if !reflect.DeepEqual(ids, []string{"first", "second"}) {
		t.Fatalf("tasks = %v", ids)
	}
	if _, err := f.tool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "first", "parent": "missing", "note": "Move task."},
	}}); err == nil {
		t.Fatal("an invalid parent was accepted")
	}
	if !sameJSON(f.view(), before) {
		t.Fatal("the stored view changed after a rejected edit")
	}
}

func TestRejectsAnOversizedTreeWriteBeforeItReachesTheLog(t *testing.T) {
	f := setupTimeline(t, nil)
	tasks := make([]Task, 180)
	for index := range tasks {
		tasks[index] = Task{
			ID: "task-" + itoa(index), Title: "Task " + itoa(index), Details: strings.Repeat("测", 4000),
		}
	}
	err := f.storage().Append(f.agent.Session(), RecordTree, func(*TimelineState) (any, error) {
		return TreeRecord{
			Version: 1, SessionID: string(f.agent.Session().ID()), CallID: "huge",
			Tree: Tree{ID: "huge", Title: "Huge", Tasks: tasks, CreatedAt: 1},
		}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "2 MiB") {
		t.Fatalf("oversized write = %v", err)
	}
	var timelineError *TimelineError
	if !errorsAs(err, &timelineError) || timelineError.Code != CodeInvalidArgument {
		t.Fatalf("error code = %#v", err)
	}
	if len(f.view().Trees) != 0 {
		t.Fatalf("trees = %#v", f.view().Trees)
	}
	f.flush()
	if records := storedPluginRecords(t, f.root, string(f.agent.Session().ID())); len(records) != 0 {
		t.Fatalf("records = %#v", records)
	}
}

func TestBoundsDiscussionsPerSession(t *testing.T) {
	f := setupTimeline(t, nil)
	tree := f.startTree("Limit discussions")
	state := f.state()
	full := *state
	fullView := *state.View
	fullView.Annotations = make([]Annotation, MaxAnnotations)
	for index := range fullView.Annotations {
		fullView.Annotations[index] = Annotation{
			ID: "note-" + hex16(index), Target: AnnotationTarget{Kind: "tree", Tree: tree},
			Text: "Existing.", CreatedAt: 1,
		}
	}
	full.View = &fullView
	f.storage().stateHook = func(*session.Session) *TimelineState { return &full }
	_, err := f.edit(UserEdit{
		Action: "annotate", SessionID: string(f.agent.Session().ID()), ID: "note-000000000000ffff",
		Target: &AnnotationTarget{Kind: "tree", Tree: tree}, Text: "Too many.",
	})
	if err == nil || !strings.Contains(err.Error(), "discussions per Session") {
		t.Fatalf("limit = %v", err)
	}
}

func TestClosedStorageRejectsAppends(t *testing.T) {
	f := setupTimeline(t, nil)
	storage := f.storage()
	if err := f.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	err := storage.Append(f.agent.Session(), RecordTree, func(*TimelineState) (any, error) { return nil, nil })
	if err == nil || !strings.Contains(err.Error(), "storage is closed") {
		t.Fatalf("closed append = %v", err)
	}
}
