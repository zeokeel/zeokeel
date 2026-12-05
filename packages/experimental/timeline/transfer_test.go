// Port of DSH packages/experimental/timeline/tests/transfer.spec.ts.

package timeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// xferAgent is the caller Agent with a replaceable followup (DSH
// `vi.spyOn(f.agent, 'followup')`).
type xferAgent struct {
	coreagent.Agent
	mu       sync.Mutex
	followup func(message llm.Message) error
}

func (a *xferAgent) Followup(message llm.Message) error {
	a.mu.Lock()
	replace := a.followup
	a.mu.Unlock()
	if replace != nil {
		return replace(message)
	}
	return a.Agent.Followup(message)
}

func xferContent(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/checkpoint.timeline.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// xferCheckpoint is the fixture checkpoint with members replaced (nil deletes).
func xferCheckpoint(t *testing.T, changes map[string]any) string {
	t.Helper()
	value, err := sf.ParseJSON([]byte(xferContent(t)))
	if err != nil {
		t.Fatal(err)
	}
	object, _ := sf.AsObject(value)
	for key, change := range changes {
		if change == nil {
			object = object.Without(key)
			continue
		}
		converted, err := toJSONValue(change)
		if err != nil {
			t.Fatal(err)
		}
		object = object.With(key, converted)
	}
	return stringify(object)
}

func xferFixture(t *testing.T, overrides map[string]any) *persHost {
	t.Helper()
	return persSetup(t, t.TempDir(), overrides, nil, persSessionID, false)
}

func xferImportContent(h *persHost, id, content string, copy, proceed bool) (*ImportResult, error) {
	raw, err := h.edit(UserEdit{
		Action: "import", SessionID: string(h.agent.Session().ID()), ID: id, Content: content, Copy: copy, Continue: proceed,
	})
	if err != nil {
		return nil, err
	}
	result, ok := raw.(*ImportResult)
	if !ok {
		return nil, errors.New("Missing import result")
	}
	return result, nil
}

func xferImport(h *persHost, id string, copy, proceed bool) (*ImportResult, error) {
	return xferImportContent(h, id, xferContent(h.t), copy, proceed)
}

func xferMustImport(h *persHost, id string, copy, proceed bool) *ImportResult {
	h.t.Helper()
	result, err := xferImport(h, id, copy, proceed)
	if err != nil {
		h.t.Fatalf("import %s: %v", id, err)
	}
	return result
}

func xferRejects(t *testing.T, err error, message string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("err = %v, want %q", err, message)
	}
}

// xferFlushes replaces the next storage flushes in order (nil = the real
// flush); later flushes are real (DSH `mockImplementationOnce` chains on
// `ctx.sessions.flush`).
func xferFlushes(h *persHost, steps ...func(s *session.Session) (bool, error)) {
	var mu sync.Mutex
	index := 0
	h.storage().flushHook = func(s *session.Session) (bool, error) {
		mu.Lock()
		var step func(*session.Session) (bool, error)
		if index < len(steps) {
			step = steps[index]
		}
		index++
		mu.Unlock()
		if step != nil {
			return step(s)
		}
		return h.sessions.Flush(context.Background(), s)
	}
}

func xferTask(tree Tree, id string) *Task {
	for index := range tree.Tasks {
		if tree.Tasks[index].ID == id {
			return &tree.Tasks[index]
		}
	}
	return nil
}

func TestXferRejectsImportConflictsAndConfiguredLimits(t *testing.T) {
	f := xferFixture(t, map[string]any{"maxTrees": float64(1)})
	xferMustImport(f, "checkpoint-one", false, false)
	_, err := xferImport(f, "checkpoint-one", true, false)
	xferRejects(t, err, "identity was already used")
	_, err = xferImport(f, "new-copy", true, false)
	xferRejects(t, err, "At most 1 task trees")
	bounded := xferFixture(t, map[string]any{"maxTasks": float64(1)})
	_, err = xferImport(bounded, "checkpoint-one", false, false)
	xferRejects(t, err, "At most 1 tasks")
	if len(bounded.view().Trees) != 0 {
		t.Fatal("a bounded import published a tree")
	}
}

func TestXferCancelsADraftImportAndRefusesStaleDraftCancellation(t *testing.T) {
	f := xferFixture(t, nil)
	first := xferMustImport(f, "checkpoint-one", false, false)
	raw, err := f.edit(UserEdit{Action: "remove", SessionID: persSessionID, Tree: first.Tree, Draft: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if removed := raw.(*RemoveResult); !removed.Removed || removed.Notified || !removed.Draft {
		t.Fatalf("remove = %+v", removed)
	}
	if len(f.pa.mains()) != 0 || len(f.agent.Inbox().NextTurn()) != 0 || len(f.view().Trees) != 0 {
		t.Fatal("draft removal disturbed the conversation")
	}
	restored := xferMustImport(f, "restored", true, false)
	// DSH freezes Date.now during the turn to assert an empty activity range;
	// Session event times come from the session clock here, so that one
	// assertion is not reproduced.
	f.start()
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 1 })
	f.idle()
	_, err = f.edit(UserEdit{Action: "remove", SessionID: persSessionID, Tree: restored.Tree, Draft: ptr(true)})
	xferRejects(t, err, "conversation has started")
	if len(f.view().Trees) != 1 {
		t.Fatal("stale draft cancellation removed the tree")
	}
}

func TestXferActivatesAColdConversationThroughItsControllerAndPreservesErrors(t *testing.T) {
	f := xferFixture(t, nil)
	storage := f.storage()
	var mu sync.Mutex
	denied := false
	resolved := []string{}
	storage.controllerHook = func(id string) (coreagent.Agent, error) {
		mu.Lock()
		defer mu.Unlock()
		resolved = append(resolved, id)
		if denied {
			return nil, errors.New("Session writer is held elsewhere")
		}
		return f.agent, nil
	}
	cold := func() {
		once := true
		storage.liveAgentHook = func(id string) (coreagent.Agent, bool) {
			if once {
				once = false
				return nil, false
			}
			registry, _ := cordis.Get(f.ctx, coreagent.Key)
			return registry.Get(session.SessionID(id))
		}
	}
	cold()
	xferMustImport(f, "checkpoint-one", false, false)
	if !reflect.DeepEqual(resolved, []string{persSessionID}) || len(f.pa.mains()) != 0 {
		t.Fatalf("resolved = %v", resolved)
	}
	denied = true
	cold()
	_, err := xferImport(f, "denied", true, false)
	xferRejects(t, err, "Session writer is held elsewhere")
	if len(f.view().Trees) != 1 {
		t.Fatal("denied activation changed the plan")
	}
}

func TestXferCopiesAPlanAtomicallyAndReusesAModifiedCopy(t *testing.T) {
	f := xferFixture(t, nil)
	first := xferMustImport(f, "checkpoint-one", false, false)
	view := f.view()
	if len(view.Trees) != 1 || len(view.Annotations) != 1 {
		t.Fatalf("view = %s", stringify(view))
	}
	verify := xferTask(view.Trees[0], "verify")
	if verify == nil || verify.Status != "paused" || verify.Done != [2]float64{2, 5} || verify.TimeShare != 1.75 || verify.Priority != "P0" {
		t.Fatalf("verify = %+v", verify)
	}
	if len(f.pa.mains()) != 0 {
		t.Fatal("import queried the model")
	}
	if _, err := f.callWith("new-checkpoint", ToolTasks, map[string]any{"tasks": []any{map[string]any{
		"id": "verify", "done": []any{4, 5}, "note": "Interrupted-write recovery now passes; final checks remain.",
	}}}); err != nil {
		t.Fatal(err)
	}
	repeated := xferMustImport(f, "checkpoint-two", false, false)
	if repeated.Tree != first.Tree || !repeated.Reused {
		t.Fatalf("repeated = %+v", repeated)
	}
	if xferTask(f.view().Trees[0], "verify").Done != [2]float64{4, 5} {
		t.Fatal("reuse reverted the modified copy")
	}
	if copied := xferMustImport(f, "another-copy", true, false); copied.Reused {
		t.Fatalf("copy = %+v", copied)
	}
	view = f.view()
	if len(view.Trees) != 2 || len(view.Annotations) != 2 || view.Annotations[0].ID == view.Annotations[1].ID {
		t.Fatalf("view = %s", stringify(view))
	}
	xferMustImport(f, "another-copy", true, false)
	if len(f.view().Trees) != 2 {
		t.Fatal("a retried copy added a tree")
	}
}

func TestXferRemovesOnlyTheSelectedTreeAndNotifiesTheConversation(t *testing.T) {
	f := xferFixture(t, nil)
	f.start()
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 1 })
	f.idle()
	base := len(f.pa.mains())
	first := xferMustImport(f, "checkpoint-one", false, false)
	xferMustImport(f, "copy", true, false)
	if _, err := f.edit(UserEdit{Action: "remove", SessionID: persSessionID, Tree: first.Tree}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == base+1 })
	f.idle()
	messages, _ := f.agent.Session().DeriveMessages()
	if !strings.Contains(stringify(messages), "User removed task tree") {
		t.Fatal("missing removal notice")
	}
	state := f.state()
	if len(state.View.Trees) != 1 || len(state.View.Annotations) != 1 || state.View.Trees[0].ID == first.Tree {
		t.Fatalf("view = %s", stringify(state.View))
	}
	called := false
	for _, call := range state.Calls {
		called = called || call.Tree == first.Tree
	}
	if !called {
		t.Fatal("the removed import call was forgotten")
	}
	removedOnDisk := false
	for _, record := range f.diskRecords() {
		removedOnDisk = removedOnDisk || record.Type == RecordRemove
	}
	if !removedOnDisk {
		t.Fatal("removal is not durable")
	}
	_, err := xferImport(f, "checkpoint-one", false, false)
	xferRejects(t, err, "removed")
	raw, err := f.edit(UserEdit{Action: "remove", SessionID: persSessionID, Tree: first.Tree})
	if err != nil {
		t.Fatal(err)
	}
	if result := raw.(*RemoveResult); result.Removed || result.Notified {
		t.Fatalf("remove = %+v", result)
	}
	if len(f.pa.mains()) != base+1 {
		t.Fatal("a repeated removal notified the conversation")
	}
}

func TestXferRejectsDamagedImportsAndUncertainSaves(t *testing.T) {
	f := xferFixture(t, nil)
	if _, err := xferImportContent(f, "bad", xferCheckpoint(t, map[string]any{"version": 2}), false, false); err == nil {
		t.Fatal("damaged import accepted")
	}
	if len(f.view().Trees) != 0 {
		t.Fatal("damaged import published a tree")
	}
	xferFlushes(f, func(*session.Session) (bool, error) { return false, errors.New("Interrupted save") })
	_, err := xferImport(f, "failed", false, true)
	xferRejects(t, err, "Interrupted save")
	if len(f.view().Trees) != 0 || len(f.pa.mains()) != 0 {
		t.Fatal("an uncertain save published work")
	}
}

func TestXferRecoversAPreparedImportAfterAFailedFlushAndContinuesOnce(t *testing.T) {
	f := xferFixture(t, nil)
	xferFlushes(f, nil, func(*session.Session) (bool, error) {
		return false, errors.New("Interrupted after appending the import")
	})
	_, err := xferImport(f, "retry-save", false, true)
	xferRejects(t, err, "could not save")
	if len(f.view().Trees) != 0 || len(f.pa.mains()) != 0 {
		t.Fatal("a prepared import was published")
	}
	adapter := &persAdapter{}
	recovered := f.restart(adapter)
	if len(recovered.view().Trees) != 0 {
		t.Fatal("restart published the prepared import")
	}
	_, err = xferImport(recovered, "retry-save", true, true)
	xferRejects(t, err, "identity was already used")
	result := xferMustImport(recovered, "retry-save", false, true)
	if !result.Reused || !result.Notified {
		t.Fatalf("result = %+v", result)
	}
	waitFor(t, 20*stdtime.Second, func() bool { return len(adapter.mains()) == 1 })
	recovered.idle()
	if again := xferMustImport(recovered, "retry-save", false, true); *again != *result {
		t.Fatalf("again = %+v", again)
	}
	if len(adapter.mains()) != 1 {
		t.Fatalf("continuations = %d", len(adapter.mains()))
	}
	verify := xferTask(recovered.view().Trees[0], "verify")
	paused := 0
	for _, revision := range verify.History {
		if revision.Status == "paused" {
			paused++
		}
	}
	last := verify.History[len(verify.History)-1]
	if paused != 1 || last.Status != "paused" || last.Progress != 0.4 || last.PreviousProgress == nil || *last.PreviousProgress != 0.4 {
		t.Fatalf("history = %s", stringify(verify.History))
	}
}

func TestXferAcknowledgesABufferedContinuationOnceWhenTheInboxFlushRecovers(t *testing.T) {
	f := xferFixture(t, nil)
	xferFlushes(f, nil, nil, nil, func(*session.Session) (bool, error) { return false, nil })
	if result := xferMustImport(f, "retry-notice", false, true); result.Notified {
		t.Fatalf("result = %+v", result)
	}
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 1 })
	f.idle()
	if result := xferMustImport(f, "retry-notice", false, true); !result.Reused || !result.Notified {
		t.Fatalf("result = %+v", result)
	}
	if len(f.pa.mains()) != 1 {
		t.Fatalf("continuations = %d", len(f.pa.mains()))
	}
}

func TestXferRecoversAnUnacknowledgedReadyMarker(t *testing.T) {
	f := xferFixture(t, nil)
	xferFlushes(f, nil, nil, func(*session.Session) (bool, error) {
		return false, errors.New("Interrupted while saving the ready marker")
	})
	_, err := xferImport(f, "retry-ready", false, true)
	xferRejects(t, err, "could not save")
	if len(f.pa.mains()) != 0 {
		t.Fatal("an unsaved import continued")
	}
	if result := xferMustImport(f, "retry-ready", false, true); !result.Reused || !result.Notified {
		t.Fatalf("result = %+v", result)
	}
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 1 })
	f.idle()
	if len(f.view().Trees) != 1 || len(f.pa.mains()) != 1 {
		t.Fatalf("trees = %d mains = %d", len(f.view().Trees), len(f.pa.mains()))
	}
}

func TestXferKeepsAParkedContinuationAcrossRestartAndNeverQueuesItTwice(t *testing.T) {
	f := xferFixture(t, nil)
	// Model a restart after the inbox record commits and before the driver claims the message.
	wrapper := &xferAgent{Agent: f.agent}
	wrapper.followup = func(message llm.Message) error { return f.agent.Send(message, coreagent.NextTurn, false) }
	f.storage().liveAgentHook = func(string) (coreagent.Agent, bool) { return wrapper, true }
	if result := xferMustImport(f, "parked-notice", false, true); !result.Notified {
		t.Fatalf("result = %+v", result)
	}
	queued := f.agent.Inbox().NextTurn()
	if len(queued) != 1 || queued[0].ID == "" {
		t.Fatal("missing parked continuation")
	}
	id := queued[0].ID
	crashStore := t.TempDir()
	if err := os.CopyFS(crashStore, os.DirFS(f.root)); err != nil {
		t.Fatal(err)
	}
	adapter := &persAdapter{}
	recovered := persSetup(t, crashStore, nil, adapter, persSessionID, true)
	if result := xferMustImport(recovered, "parked-notice", false, true); !result.Reused || result.Notified {
		t.Fatalf("result = %+v", result)
	}
	if pending := recovered.agent.Inbox().NextTurn(); len(pending) != 1 || pending[0].ID != id {
		t.Fatalf("pending = %v", pending)
	}
	recovered.start()
	waitFor(t, 20*stdtime.Second, func() bool { return len(adapter.mains()) >= 1 })
	recovered.idle()
	if len(recovered.agent.Inbox().NextTurn()) != 0 {
		t.Fatal("the continuation stayed queued")
	}
	recovered.flush()
	persistence, _ := cordis.Get(recovered.ctx, sessionpersistence.Key)
	handle, err := persistence.Open(context.Background(), persSessionID, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	log, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range log.Events {
		if event.Type != "user/message" {
			continue
		}
		if object, _ := sf.AsObject(event.Data); object != nil && object.At("id") == string(id) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("continuation recorded %d times", count)
	}
	if !strings.Contains(stringify(adapter.mains()[0].Messages), "Continue task tree") {
		t.Fatal("the first turn missed the continuation")
	}
}

func TestXferRejectsExcessiveUnitsEvenWhenTheCheckpointDeclaresTheTaskComplete(t *testing.T) {
	f := xferFixture(t, nil)
	content := xferCheckpoint(t, map[string]any{"discussions": nil, "tasks": []any{
		map[string]any{"id": "verify", "title": "Verify recovery", "status": "done", "done": []any{5, 4}},
	}})
	_, err := xferImportContent(f, "excess-units", content, false, false)
	xferRejects(t, err, "Completed units cannot exceed total units")
	if len(f.view().Trees) != 0 {
		t.Fatal("an invalid checkpoint published a tree")
	}
}

func TestXferReservesIdleMaintenanceWhileASaveIsPending(t *testing.T) {
	f := xferFixture(t, nil)
	admitted, release := make(chan struct{}), make(chan struct{})
	xferFlushes(f, nil, func(s *session.Session) (bool, error) {
		close(admitted)
		<-release
		return f.sessions.Flush(context.Background(), s)
	})
	saving := make(chan error, 1)
	go func() {
		_, err := xferImport(f, "checkpoint-one", false, false)
		saving <- err
	}()
	<-admitted
	f.start()
	stdtime.Sleep(50 * stdtime.Millisecond)
	if len(f.pa.mains()) != 0 {
		t.Fatal("a turn ran during the pending save")
	}
	close(release)
	if err := <-saving; err != nil {
		t.Fatal(err)
	}
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 1 })
	f.idle()
	if !strings.Contains(stringify(f.pa.mains()[0].Messages), "Restore saved plans") {
		t.Fatal("the released turn missed the imported plan")
	}
	hold := make(chan struct{})
	f.pa.setHold(hold)
	f.start()
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 2 })
	if _, err := xferImport(f, "while-running", false, false); err == nil {
		t.Fatal("import ran during a turn")
	}
	close(hold)
	f.idle()
}

// --- human Timeline command ---

func xferCommands(t *testing.T, h *persHost, withFs bool) *commands.CommandRuntime {
	t.Helper()
	if _, err := h.ctx.Plugin(&commands.Plugin{}, nil); err != nil {
		t.Fatalf("commands: %v", err)
	}
	if withFs {
		xferMountFs(t, h)
	}
	runtime, ok := cordis.Get(h.ctx, commands.Key)
	if !ok || runtime == nil {
		t.Fatal("missing commands service")
	}
	return runtime
}

func xferMountFs(t *testing.T, h *persHost) {
	t.Helper()
	if _, err := h.ctx.Plugin(fslocal.Plugin{}, map[string]any{"cwd": h.root}); err != nil {
		t.Fatalf("fs: %v", err)
	}
}

func xferRun(t *testing.T, runtime *commands.CommandRuntime, agent coreagent.Agent, line string) commands.CommandResult {
	t.Helper()
	execution, err := runtime.Execute(context.Background(), agent, line, nil)
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	if execution == nil {
		t.Fatalf("%s: not a command", line)
	}
	return execution.Result
}

func xferText(result commands.CommandResult) string {
	if result.Text == nil {
		return ""
	}
	return *result.Text
}

func TestXferCommandImportsWithoutAWorkingDirectoryAndReportsResultFailures(t *testing.T) {
	f := xferFixture(t, nil)
	runtime := xferCommands(t, f, true)
	registry, _ := cordis.Get(f.ctx, coreagent.Key)
	handle, err := registry.Create(f.ctx, coreagent.CreateAgentOptions{
		SessionID: "no-working-directory", AgentOptions: &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent := handle.Agent
	file := filepath.Join(f.root, "plan.timeline.json")
	if err := os.WriteFile(file, []byte(xferContent(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	line := `/timeline @"` + file + `" --copy`
	if result := xferRun(t, runtime, agent, line); result.Kind != commands.KindSuccess {
		t.Fatalf("result = %s", xferText(result))
	}
	// DSH also rejects readBytes with a non-Error value to reach the generic
	// 'Timeline import failed' text; a Go error always carries its message.
	f.storage().editHook = func(UserEdit) (any, error) {
		return &RemoveResult{Action: "remove"}, nil
	}
	if result := xferRun(t, runtime, agent, line); result.Kind != commands.KindError || xferText(result) != "Invalid Timeline import response" {
		t.Fatalf("result = %+v %s", result, xferText(result))
	}
}

func TestXferCommandExplainsDuplicateFlagsUnavailableFilesystemsAndFailedReads(t *testing.T) {
	f := xferFixture(t, nil)
	runtime := xferCommands(t, f, false)
	if result := xferRun(t, runtime, f.agent, "/timeline plan.timeline.json"); result.Kind != commands.KindError {
		t.Fatal("a reference without @ was accepted")
	}
	duplicate := xferRun(t, runtime, f.agent, "/timeline @plan.timeline.json --copy --copy")
	if duplicate.Kind != commands.KindError || !strings.Contains(xferText(duplicate), "Use /timeline @plan.timeline.json") {
		t.Fatalf("duplicate = %s", xferText(duplicate))
	}
	unavailable := xferRun(t, runtime, f.agent, "/timeline @plan.timeline.json")
	if unavailable.Kind != commands.KindError || !strings.Contains(xferText(unavailable), "filesystem is unavailable") {
		t.Fatalf("unavailable = %s", xferText(unavailable))
	}
	xferMountFs(t, f)
	if result := xferRun(t, runtime, f.agent, "/timeline @"+filepath.Join(f.root, "absent.timeline.json")); result.Kind != commands.KindError {
		t.Fatal("a missing file imported")
	}
	if len(f.view().Trees) != 0 {
		t.Fatal("a failed command published a tree")
	}
}

func TestXferCommandReportsASavedContinuationWhenAdmissionCannotBeConfirmed(t *testing.T) {
	f := xferFixture(t, nil)
	runtime := xferCommands(t, f, true)
	checkpoint, err := CheckpointFromString(xferCheckpoint(t, map[string]any{"tasks": []any{}, "discussions": []any{}}))
	if err != nil {
		t.Fatal(err)
	}
	text, err := checkpoint.String()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.root, "plan.timeline.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	line := `/timeline @"` + path + `" --continue`
	hold := make(chan struct{})
	f.pa.setHold(hold)
	f.start()
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 1 })
	busy := xferRun(t, runtime, f.agent, line)
	close(hold)
	f.idle()
	if busy.Kind != commands.KindError || !strings.Contains(xferText(busy), "finish") {
		t.Fatalf("busy = %s", xferText(busy))
	}
	var captured []llm.Message
	wrapper := &xferAgent{Agent: f.agent}
	wrapper.followup = func(message llm.Message) error {
		captured = append(captured, message)
		return errors.New("Admission unavailable")
	}
	f.storage().liveAgentHook = func(string) (coreagent.Agent, bool) { return wrapper, true }
	saved := xferRun(t, runtime, f.agent, line)
	if saved.Kind != commands.KindSuccess || !strings.Contains(xferText(saved), "Check the conversation") {
		t.Fatalf("saved = %s", xferText(saved))
	}
	if len(captured) != 1 || !strings.Contains(captured[0].Content[0].Text, "checkpoint: none") {
		t.Fatalf("followup = %v", captured)
	}
	if len(f.view().Trees) != 1 {
		t.Fatal("the saved import is missing")
	}
}

func TestXferCommandImportsAQuotedFileIntoABlankSessionThenContinues(t *testing.T) {
	f := xferFixture(t, nil)
	runtime := xferCommands(t, f, true)
	checkpoint, err := CheckpointFromString(xferContent(t))
	if err != nil {
		t.Fatal(err)
	}
	text, err := checkpoint.String()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.root, "my plan.timeline.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if usage := xferRun(t, runtime, f.agent, "/timeline"); usage.Kind != commands.KindSuccess {
		t.Fatal("usage failed")
	}
	if result := xferRun(t, runtime, f.agent, `/timeline @"`+path+`"`); result.Kind != commands.KindSuccess {
		t.Fatalf("result = %s", xferText(result))
	}
	if len(f.view().Trees) != 1 || len(f.pa.mains()) != 0 {
		t.Fatal("import ran a model request")
	}
	if continued := xferRun(t, runtime, f.agent, `/timeline @"`+path+`" --continue`); continued.Kind != commands.KindSuccess {
		t.Fatalf("continued = %s", xferText(continued))
	}
	waitFor(t, 20*stdtime.Second, func() bool { return len(f.pa.mains()) == 1 })
	f.idle()
	if !strings.Contains(stringify(f.pa.mains()[0].Messages), "Continue task tree") || len(f.view().Trees) != 1 {
		t.Fatal("missing continuation")
	}
	if invalid := xferRun(t, runtime, f.agent, `/timeline @"`+path+`" --unknown`); invalid.Kind != commands.KindError {
		t.Fatal("an unknown flag was accepted")
	}
}
