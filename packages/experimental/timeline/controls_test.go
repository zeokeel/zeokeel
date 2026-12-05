// Port of DSH packages/experimental/timeline/tests/controls.spec.ts: durable
// asynchronous pause/continue work requests.

package timeline

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// ctlSetup starts the shared plan of the control cases on an existing fixture.
func ctlSetup(f *timelineFixture) (string, AnnotationTarget) {
	f.t.Helper()
	f.mustTool(ToolTree, map[string]any{"action": "start", "title": "Verify recovery"})
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "group", "title": "Recovery checks"},
		map[string]any{"id": "one", "parent": "group", "title": "Check restart", "status": "active", "done": []any{1, 4}},
		map[string]any{"id": "two", "parent": "group", "title": "Check permissions"},
		map[string]any{"id": "other", "title": "Write user guide", "status": "active"},
	}})
	tree := string(f.view().ActiveTreeID)
	if tree == "" {
		f.t.Fatal("Missing tree")
	}
	return tree, AnnotationTarget{Kind: "task", Tree: tree, Task: "group"}
}

// ctlFixture is the DSH `fixture()` of the control cases.
func ctlFixture(t *testing.T) (*timelineFixture, string, AnnotationTarget) {
	t.Helper()
	f := setupTimeline(t, nil)
	tree, target := ctlSetup(f)
	return f, tree, target
}

// ctlRequest is one control edit with a fresh identity.
func ctlRequest(f *timelineFixture, intent string, target AnnotationTarget) UserEdit {
	scope := target
	return UserEdit{
		Action: "control", SessionID: string(f.agent.Session().ID()), ID: randomUUID(), Intent: intent,
		Target: &scope, Text: intent + " the selected work.",
	}
}

// ctlControl applies one control edit and returns its receipt.
func ctlControl(f *timelineFixture, request UserEdit) *ControlResult {
	f.t.Helper()
	result, err := f.edit(request)
	if err != nil {
		f.t.Fatalf("control: %v", err)
	}
	receipt, ok := result.(*ControlResult)
	if !ok {
		f.t.Fatalf("control result = %T", result)
	}
	return receipt
}

// ctlUpdate applies one task patch batch and requires success.
func ctlUpdate(f *timelineFixture, tasks ...map[string]any) {
	f.t.Helper()
	list := make([]any, len(tasks))
	for index, task := range tasks {
		list[index] = task
	}
	f.mustTool(ToolTasks, map[string]any{"tasks": list})
}

// ctlJSON is the JSON text of a value.
func ctlJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// ctlOutcome is the saved outcome status of one annotation ("" = none).
func ctlOutcome(annotation Annotation) string {
	if annotation.Control == nil || annotation.Control.Outcome == nil {
		return ""
	}
	return annotation.Control.Outcome.Status
}

// ctlReload disposes the Timeline plugin and activates a fresh one in the
// same host (DSH `f.plugin.dispose()` + `ctx.plugin(Timeline, ...)`).
func ctlReload(f *timelineFixture) {
	f.t.Helper()
	ctlUnload(f)
	if _, err := f.ctx.Plugin(&Plugin{}, map[string]any{"intervalMs": float64(86400000), "rollupFactors": []any{}}); err != nil {
		f.t.Fatalf("reload: %v", err)
	}
}

// ctlUnload disposes the Timeline plugin fiber.
func ctlUnload(f *timelineFixture) {
	f.t.Helper()
	if err := f.storage().ctx.Fiber().Dispose(); err != nil {
		f.t.Fatalf("unload: %v", err)
	}
}

func TestControlKeepsSiblingsIndependentAndMarksARemovedTreeUnavailable(t *testing.T) {
	f, tree, target := ctlFixture(t)
	left := AnnotationTarget{Kind: "task", Tree: tree, Task: "one"}
	right := AnnotationTarget{Kind: "task", Tree: tree, Task: "two"}
	trees := f.view().Trees
	if controlTargetsOverlap(left, right, trees) {
		t.Fatal("siblings overlap")
	}
	otherTree := right
	otherTree.Tree = "other-tree"
	if controlTargetsOverlap(left, otherTree, trees) {
		t.Fatal("trees overlap")
	}
	if controlTargetsOverlap(AnnotationTarget{Kind: "report", Report: "report-one"}, right, trees) {
		t.Fatal("report overlaps")
	}
	if !controlTargetsOverlap(left, target, trees) {
		t.Fatal("child does not overlap its group")
	}
	if controlTargetsOverlap(left, right, nil) {
		t.Fatal("unknown tasks overlap")
	}
	saved := ctlControl(f, ctlRequest(f, "pause", left))
	outcome := reconcileControl(saved.Annotation, nil, saved.Annotation.CreatedAt+1).Control.Outcome
	if outcome == nil || *outcome != (ControlOutcome{Status: "unavailable", At: saved.Annotation.CreatedAt + 1}) {
		t.Fatalf("outcome = %#v", outcome)
	}
}

func TestControlSuppressesDispatchIfAnotherClientRemovesTheTreeBeforeTheReply(t *testing.T) {
	f, tree, target := ctlFixture(t)
	request := ctlRequest(f, "pause", target)
	storage := f.storage()
	storage.appendHook = func(s *session.Session, recordType string, change func(*TimelineState) (any, error)) error {
		storage.appendHook = nil
		if err := storage.append(s, recordType, change); err != nil {
			return err
		}
		_, err := storage.Edit(UserEdit{Action: "remove", Tree: tree, SessionID: request.SessionID})
		return err
	}
	result := ctlControl(f, request)
	if result.Action != "control" || result.Annotation.ID != request.ID || result.Dispatch {
		t.Fatalf("result = %#v", result)
	}
	if len(f.view().Trees) != 0 || len(f.view().Annotations) != 0 {
		t.Fatalf("view = %#v", f.view())
	}
}

func TestControlSerializesDuplicateAndOverlappingRequestsAndSurvivesReload(t *testing.T) {
	f, tree, target := ctlFixture(t)
	request := ctlRequest(f, "pause", target)
	requests := []UserEdit{request, request, ctlRequest(f, "pause", target)}
	results := make([]*ControlResult, len(requests))
	failures := make([]error, len(requests))
	var wait sync.WaitGroup
	for index := range requests {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result, err := f.edit(requests[index])
			failures[index] = err
			results[index], _ = result.(*ControlResult)
		}()
	}
	wait.Wait()
	dispatched := 0
	for index, result := range results {
		if failures[index] != nil || result == nil {
			t.Fatalf("edit %d: %v", index, failures[index])
		}
		if result.Dispatch {
			dispatched++
		}
	}
	// Go-only: concurrent edits are serialized in arrival order, so exactly
	// one of the three wins (DSH keeps call order: the first).
	if dispatched != 1 || len(f.view().Annotations) != 1 {
		t.Fatalf("dispatched = %d, annotations = %d", dispatched, len(f.view().Annotations))
	}
	saved := f.view().Annotations[0]
	winner := requests[0]
	if saved.ID != request.ID {
		winner = requests[2]
	}
	one := f.view().Trees[0].Tasks[taskIndex(f.view().Trees[0].Tasks, "one")]
	if one.Status != "active" || one.Done != [2]float64{1, 4} {
		t.Fatalf("one = %#v", one)
	}
	resumed := ctlControl(f, ctlRequest(f, "resume", AnnotationTarget{Kind: "tree", Tree: tree}))
	if resumed.Dispatch || resumed.Annotation.ID != winner.ID {
		t.Fatalf("tree resume = %#v", resumed)
	}
	if ctlControl(f, ctlRequest(f, "resume", AnnotationTarget{Kind: "task", Tree: tree, Task: "one"})).Dispatch {
		t.Fatal("task resume dispatched")
	}
	read := f.mustTool(ToolRead, map[string]any{"annotation": winner.ID})
	if !strings.Contains(ctlJSON(t, read), "Recovery checks") {
		t.Fatalf("read = %s", ctlJSON(t, read))
	}
	changed := winner
	changed.Intent = "resume"
	if _, err := f.edit(changed); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("reuse = %v", err)
	}
	ctlReload(f)
	if annotations := f.view().Annotations; len(annotations) != 1 || ctlJSON(t, annotations[0]) != ctlJSON(t, saved) {
		t.Fatalf("reloaded = %#v", annotations)
	}
	if ctlControl(f, winner).Dispatch {
		t.Fatal("reloaded duplicate dispatched")
	}
}

func TestControlConfirmsAPauseOnlyAfterEveryUnfinishedLeafInScopeStops(t *testing.T) {
	f, _, target := ctlFixture(t)
	request := ctlRequest(f, "pause", target)
	ctlControl(f, request)
	if _, err := f.edit(UserEdit{Action: "delivery", SessionID: request.SessionID, ID: request.ID, Delivery: "accepted"}); err != nil {
		t.Fatal(err)
	}
	ctlUpdate(f, map[string]any{"id": "other", "status": "paused", "note": "Outside the selected branch."})
	if ctlOutcome(f.view().Annotations[0]) != "" {
		t.Fatal("outside work confirmed the pause")
	}
	ctlUpdate(f, map[string]any{"id": "one", "status": "paused", "note": "Safe checkpoint."})
	// The group now derives Paused, but its second leaf is still Pending.
	if ctlOutcome(f.view().Annotations[0]) != "" {
		t.Fatal("pending leaf confirmed the pause")
	}
	ctlUpdate(f, map[string]any{"id": "two", "status": "blocked", "note": "Test account unavailable."})
	receipt := f.view().Annotations[0]
	if receipt.Control.Delivery != "accepted" || ctlOutcome(receipt) != "applied" {
		t.Fatalf("receipt = %#v", receipt.Control)
	}
	ctlUpdate(f, map[string]any{"id": "one", "status": "active", "note": "User requested follow-up."})
	if ctlJSON(t, f.view().Annotations[0]) != ctlJSON(t, receipt) {
		t.Fatal("a later resume changed the confirmed receipt")
	}
	tasks := f.view().Trees[0].Tasks
	if tasks[taskIndex(tasks, "one")].Done != [2]float64{1, 4} {
		t.Fatal("progress changed")
	}
}

func TestControlDistinguishesAnAnswerFromAPlanUpdateAndConfirmsContinueInScope(t *testing.T) {
	f, _, target := ctlFixture(t)
	ctlUpdate(f,
		map[string]any{"id": "one", "status": "paused", "note": "Waiting for user."},
		map[string]any{"id": "two", "status": "blocked", "note": "Needs access."},
	)
	request := ctlRequest(f, "resume", target)
	ctlControl(f, request)
	reply := f.mustTool(ToolReply, map[string]any{"id": request.ID, "text": "The permission check still needs access."})
	if !strings.Contains(ctlJSON(t, reply), "answered") {
		t.Fatalf("reply = %s", ctlJSON(t, reply))
	}
	if ctlOutcome(f.view().Annotations[0]) != "answered" {
		t.Fatal("not answered")
	}
	ctlUpdate(f, map[string]any{"id": "other", "done": []any{1, 2}, "note": "An unrelated guide section is ready."})
	if ctlOutcome(f.view().Annotations[0]) != "answered" {
		t.Fatal("outside update changed the outcome")
	}
	ctlUpdate(f, map[string]any{"id": "one", "status": "active", "note": "Restart check can continue."})
	if ctlOutcome(f.view().Annotations[0]) != "applied" {
		t.Fatal("not applied")
	}
	receipt := f.view().Annotations[0]
	f.mustTool(ToolReply, map[string]any{"id": request.ID, "text": "The permission check still needs access."})
	if ctlJSON(t, f.view().Annotations[0]) != ctlJSON(t, receipt) {
		t.Fatal("a repeated reply changed the receipt")
	}
	storage := f.storage()
	current := *storage.StateOf(f.agent.Session())
	storage.appendHook = func(s *session.Session, recordType string, change func(*TimelineState) (any, error)) error {
		storage.appendHook = nil
		if err := storage.append(s, recordType, change); err != nil {
			return err
		}
		// A stale projection can know a request before it has caught up with the reply.
		view := *current.View
		view.Annotations = nil
		for _, item := range current.View.Annotations {
			if item.Control != nil {
				control := *item.Control
				control.Outcome = nil
				item.Control = &control
			}
			view.Annotations = append(view.Annotations, item)
		}
		stale := current
		stale.View = &view
		storage.stateHook = func(*session.Session) *TimelineState {
			storage.stateHook = nil
			return &stale
		}
		return nil
	}
	stale := f.mustTool(ToolReply, map[string]any{"id": request.ID, "text": "The permission check still needs access."})
	storage.appendHook, storage.stateHook = nil, nil
	if !strings.Contains(ctlJSON(t, stale), "unconfirmed") {
		t.Fatalf("stale reply = %s", ctlJSON(t, stale))
	}
	if _, err := f.tool(ToolReply, map[string]any{"id": request.ID, "text": "Replacement claim."}); err == nil {
		t.Fatal("a replacement reply was accepted")
	}
}

func TestControlKeepsUnknownDeliveryPendingAndPermitsOnlyAnExplicitLaterRetry(t *testing.T) {
	clock := &manualClock{}
	restore := SetClock(clock)
	defer restore()
	f, _, target := ctlFixture(t)
	first := ctlRequest(f, "pause", target)
	ctlControl(f, first)
	for _, delivery := range []string{"unknown", "accepted"} {
		if _, err := f.edit(UserEdit{Action: "delivery", SessionID: first.SessionID, ID: first.ID, Delivery: delivery}); err != nil {
			t.Fatal(err)
		}
	}
	// A late or duplicate admission acknowledgement cannot replace the saved delivery outcome.
	if control := f.view().Annotations[0].Control; control.Delivery != "unknown" || control.Outcome != nil {
		t.Fatalf("control = %#v", control)
	}
	clock.AdvanceTo(clock.Now() + ControlWaitMs + 1)
	if ctlOutcome(f.view().Annotations[0]) != "" || len(f.view().Annotations) != 1 {
		t.Fatal("an elapsed wait changed the saved request")
	}
	if !ctlControl(f, ctlRequest(f, "pause", target)).Dispatch {
		t.Fatal("the explicit retry was not dispatched")
	}
	if ctlOutcome(f.view().Annotations[0]) != "superseded" || ctlOutcome(f.view().Annotations[1]) != "" {
		t.Fatalf("outcomes = %q %q", ctlOutcome(f.view().Annotations[0]), ctlOutcome(f.view().Annotations[1]))
	}
	f.tool(ToolReply, map[string]any{"id": first.ID, "text": "The first request was received."})
	if ctlOutcome(f.view().Annotations[1]) != "" {
		t.Fatal("an older reply settled the newer request")
	}
	ctlUpdate(f,
		map[string]any{"id": "one", "status": "paused", "note": "Safe checkpoint."},
		map[string]any{"id": "two", "status": "paused", "note": "Deferred as requested."},
	)
	if ctlOutcome(f.view().Annotations[0]) != "superseded" || ctlOutcome(f.view().Annotations[1]) != "applied" {
		t.Fatalf("outcomes = %q %q", ctlOutcome(f.view().Annotations[0]), ctlOutcome(f.view().Annotations[1]))
	}
}

func TestControlRecordsCompletionAndRetirementWithoutClaimingThePauseApplied(t *testing.T) {
	f, tree, _ := ctlFixture(t)
	request := ctlRequest(f, "pause", AnnotationTarget{Kind: "task", Tree: tree, Task: "one"})
	ctlControl(f, request)
	ctlUpdate(f, map[string]any{"id": "one", "status": "done", "note": "All restart checks passed."})
	if ctlOutcome(f.view().Annotations[0]) != "completed" {
		t.Fatal("not completed")
	}
	again := ctlControl(f, ctlRequest(f, "pause", *request.Target))
	if again.Dispatch || ctlOutcome(again.Annotation) != "completed" {
		t.Fatalf("repeat = %#v", again)
	}
	retire := ctlRequest(f, "pause", AnnotationTarget{Kind: "task", Tree: tree, Task: "other"})
	ctlControl(f, retire)
	ctlUpdate(f, map[string]any{"id": "other", "status": "retired", "note": "Guide is out of scope."})
	annotations := f.view().Annotations
	if ctlOutcome(annotations[len(annotations)-1]) != "unavailable" {
		t.Fatal("not unavailable")
	}
	if ctlControl(f, retire).Dispatch {
		t.Fatal("retired retry dispatched")
	}
	if _, err := f.edit(ctlRequest(f, "pause", *retire.Target)); err == nil || !strings.Contains(err.Error(), "Unknown available") {
		t.Fatalf("new request on a retired task = %v", err)
	}
}

func TestControlRejectsFailedSavesAndModelWrittenRequestsAndExposesWholePlanRequests(t *testing.T) {
	f, _, _ := reportFixture(t, map[string]any{"intervalMs": float64(86400000)})
	tree, _ := ctlSetup(f)
	storage := f.storage()
	storage.flushHook = func(*session.Session) (bool, error) {
		storage.flushHook = nil
		return false, errors.New("Write failed")
	}
	request := ctlRequest(f, "pause", AnnotationTarget{Kind: "tree", Tree: tree})
	if _, err := f.edit(request); err == nil || !strings.Contains(err.Error(), "Write failed") {
		t.Fatalf("failed save = %v", err)
	}
	if len(f.view().Annotations) != 0 {
		t.Fatal("a failed save left an annotation")
	}
	ctlReload(f)
	ctlControl(f, request)
	if text := ctlJSON(t, f.mustTool(ToolRead, map[string]any{"annotation": request.ID})); !strings.Contains(text, "Verify recovery") {
		t.Fatalf("read = %s", text)
	}
	if text := ctlJSON(t, f.mustTool(ToolRead, map[string]any{})); !strings.Contains(text, request.ID) {
		t.Fatalf("read = %s", text)
	}
	if _, err := f.tool(ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "one", "control": map[string]any{"action": "pause"}}}}); err == nil {
		t.Fatal("a model-written request was accepted")
	}
	f.startTurn()
	f.adapter.mu.Lock()
	main := ctlJSON(t, f.adapter.main[0].Messages) + ctlJSON(t, f.adapter.main[0].System)
	f.adapter.mu.Unlock()
	if !strings.Contains(main, "requestedAction") || !strings.Contains(main, request.ID) {
		t.Fatalf("main request = %s", main)
	}
}
