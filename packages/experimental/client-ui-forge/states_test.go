// Port of the change request state machine that DSH tests in
// tests/states.host.spec.ts and tests/states-remote.host.spec.ts.

package clientuiforge

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

func TestWorktreeProjectionRecordsRequestAndCreation(t *testing.T) {
	state := ForgeWorktreeState{}
	cwd := "/repo"
	state.Cwd = &cwd
	from := "refs/remotes/origin/main"
	name := "feature/x"
	state = applyWorktreeEvent(state, pluginRecordEvent(t, map[string]any{"action": "request", "from": from, "name": name}))
	if state.Request == nil || state.Request.From == nil || *state.Request.From != from || state.Request.Name == nil || *state.Request.Name != name {
		t.Fatalf("request = %+v", state.Request)
	}
	state = applyWorktreeEvent(state, pluginRecordEvent(t, map[string]any{
		"action": "created", "worktree": map[string]any{
			"path": "/repo/wt", "branch": name, "from": from, "baseCommit": "abcdef", "repositoryRoot": "/repo",
		},
	}))
	state = applyWorktreeEvent(state, session.SessionEvent{Type: "step/start"})
	if !state.Stepped {
		t.Fatal("step/start must set stepped")
	}
	if state.Created == nil || state.Created.Path != "/repo/wt" || state.Created.BaseCommit != "abcdef" {
		t.Fatalf("created = %+v", state.Created)
	}
	state = applyWorktreeEvent(state, session.SessionEvent{Type: "turn/start"})
	if !state.Locked {
		t.Fatal("turn/start must lock")
	}
	// A locked Session ignores a later request or cancel.
	state = applyWorktreeEvent(state, pluginRecordEvent(t, map[string]any{"action": "cancel"}))
	if state.Created == nil {
		t.Fatal("cancel must not clear a created worktree")
	}
	state = applyWorktreeEvent(state, pluginRecordEvent(t, map[string]any{"action": "restoring"}))
	if !state.Restoring {
		t.Fatal("restoring must be recorded")
	}
	state = applyWorktreeEvent(state, pluginRecordEvent(t, map[string]any{"action": "restored"}))
	if state.Restoring {
		t.Fatal("restored must clear restoring")
	}
}

func TestWorktreeProjectionCancelBeforeCreation(t *testing.T) {
	state := applyWorktreeEvent(ForgeWorktreeState{}, pluginRecordEvent(t, map[string]any{"action": "request", "from": nil}))
	if state.Request == nil || state.Request.From != nil {
		t.Fatalf("request = %+v", state.Request)
	}
	state = applyWorktreeEvent(state, pluginRecordEvent(t, map[string]any{"action": "cancel"}))
	if state.Request != nil {
		t.Fatal("cancel must clear an open request")
	}
	state = applyWorktreeEvent(state, pluginRecordEvent(t, map[string]any{"action": "cancel"}))
	if state.Request != nil {
		t.Fatal("cancel without a request is a no-op")
	}
}

func TestWorktreeProjectionIgnoresRecordOutsideItsPeriod(t *testing.T) {
	state := applyWorktreeEvent(ForgeWorktreeState{Locked: true}, pluginRecordEvent(t, map[string]any{"action": "request", "from": nil}))
	if state.Request != nil {
		t.Fatal("a request after the first step is ignored")
	}
	state = applyWorktreeEvent(ForgeWorktreeState{}, pluginRecordEvent(t, map[string]any{"action": "created", "worktree": map[string]any{}}))
	if state.Created != nil {
		t.Fatal("a creation without a request is ignored")
	}
	state = applyWorktreeEvent(ForgeWorktreeState{}, pluginRecordEvent(t, map[string]any{"action": "unknown"}))
	if state != (ForgeWorktreeState{}) {
		t.Fatalf("an unknown action leaves the state unchanged: %+v", state)
	}
}

func TestWorktreeProjectionFollowsWorkingDirectory(t *testing.T) {
	state := applyWorktreeEvent(ForgeWorktreeState{}, session.SessionEvent{Type: "workspace-root/change", Data: map[string]any{"cwd": "/next"}})
	if state.Cwd == nil || *state.Cwd != "/next" {
		t.Fatalf("cwd = %v", state.Cwd)
	}
	published := ForgeWorktreeProjection().Wire.View(ForgeWorktreeState{
		Created: &ForgeSessionWorktree{Path: "/repo/wt"}, Cwd: stringPtr("/repo/wt/sub"),
	})
	if published == nil {
		t.Fatal("a Session inside its worktree shows it")
	}
	elsewhere := ForgeWorktreeProjection().Wire.View(ForgeWorktreeState{
		Created: &ForgeSessionWorktree{Path: "/repo/wt"}, Cwd: stringPtr("/repo"),
	})
	if elsewhere != nil {
		t.Fatal("a Session back in the source checkout shows no worktree")
	}
}

func stringPtr(value string) *string { return &value }

func pluginRecordEvent(t *testing.T, data map[string]any) session.SessionEvent {
	t.Helper()
	return session.SessionEvent{Type: WORKTREE_RECORD, Ignorable: true, Data: data}
}

// --- change request states ---

type fakeStatesTable struct {
	mu     sync.Mutex
	values map[string]ForgeChangeRequestListState
}

func (f *fakeStatesTable) Get(key string) (ForgeChangeRequestListState, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, ok := f.values[key]
	return value, ok
}

func (f *fakeStatesTable) Entries() map[string]ForgeChangeRequestListState {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := map[string]ForgeChangeRequestListState{}
	for key, value := range f.values {
		copied[key] = value
	}
	return copied
}

func (f *fakeStatesTable) Put(key string, value ForgeChangeRequestListState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[key] = value
	return nil
}

func (f *fakeStatesTable) Delete(key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, held := f.values[key]
	delete(f.values, key)
	return held, nil
}

type fakeStatesSources struct {
	table    *fakeStatesTable
	listed   []ListedSession
	ref      forge.ChangeRequestRef
	watchers []forge.ChangeRequestBriefListener
	mu       sync.Mutex
}

func (f *fakeStatesSources) Sessions(context.Context) ([]ListedSession, error) { return f.listed, nil }

func (f *fakeStatesSources) OnBindings(func(sessionID, []string)) (func(), error) {
	return func() {}, nil
}

func (f *fakeStatesSources) RefOf(url string) (forge.ChangeRequestRef, bool) {
	if url == "https://example.invalid/o/r/pull/1" {
		return f.ref, true
	}
	return forge.ChangeRequestRef{}, false
}

func (f *fakeStatesSources) Watch(_ forge.ChangeRequestRef, listener forge.ChangeRequestBriefListener, _ *forge.ChangeRequestKnownState) (func(), error) {
	f.mu.Lock()
	f.watchers = append(f.watchers, listener)
	f.mu.Unlock()
	return func() {}, nil
}

func (f *fakeStatesSources) Open() (OpenedStates, error) {
	return &fakeOpenedStates{table: f.table}, nil
}

func (f *fakeStatesSources) Report(error) {}

type fakeOpenedStates struct{ table *fakeStatesTable }

func (o *fakeOpenedStates) Table() StoredStates { return o.table }
func (o *fakeOpenedStates) Close() error        { return nil }

func TestChangeRequestStatesBaselineAndChange(t *testing.T) {
	url := "https://example.invalid/o/r/pull/1"
	stored := ForgeChangeRequestListState{URL: url, Number: 1, Title: "old", State: forge.StateOpen,
		ChecksRollup: forge.RollupNone, ReviewDecision: forge.DecisionNone, Mergeability: forge.Unknown}
	table := &fakeStatesTable{values: map[string]ForgeChangeRequestListState{StoredKey(url): stored}}
	urls := []string{url}
	sources := &fakeStatesSources{
		table: table, listed: []ListedSession{{ID: "s1", URLs: &urls}},
		ref: forge.ChangeRequestRef{Repository: forge.ForgeRepository{Forge: "github", Host: "example.invalid", Owner: "o", Name: "r"}, Number: 1},
	}
	hub := NewChangeRequestStates(sources)
	defer hub.Dispose()
	signal, stop := context.WithCancel(context.Background())
	defer stop()

	frames := make(chan ForgeChangeRequestStatesFrame, 4)
	done := make(chan error, 1)
	go func() {
		done <- hub.Stream(signal, func(id sessionID) bool { return id == "s1" }, func(frame ForgeChangeRequestStatesFrame) error {
			frames <- frame
			return nil
		})
	}()
	baseline := <-frames
	if baseline.Type != "baseline" || len(baseline.States) != 1 || baseline.States[0].Title != "old" {
		t.Fatalf("baseline = %+v", baseline)
	}
	sources.mu.Lock()
	watch := sources.watchers[0]
	sources.mu.Unlock()
	brief := forge.ChangeRequestBrief{Ref: sources.ref, URL: url, Title: "new", State: forge.StateMerged,
		ChecksRollup: forge.RollupSuccess, ReviewDecision: forge.DecisionApproved, Mergeability: forge.Mergeable}
	watch(forge.ChangeRequestBriefUpdate{FetchedAt: 1_000, Brief: &brief})
	var changed ForgeChangeRequestStatesFrame
	for index := 0; index < 4; index++ {
		frame := <-frames
		if frame.Type == "changed" && len(frame.States) == 1 && frame.States[0].Title == "new" {
			changed = frame
			break
		}
	}
	if changed.Type != "changed" || changed.States[0].State != forge.StateMerged {
		t.Fatalf("changed = %+v", changed)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if stored, ok := table.Get(StoredKey(url)); ok && stored.Title == "new" {
			break
		}
		if time.Now().After(deadline) {
			stored, _ := table.Get(StoredKey(url))
			t.Fatalf("stored = %+v", stored)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// A reader that may not read the Session sees no states.
	other := make(chan ForgeChangeRequestStatesFrame, 1)
	go func() {
		_ = hub.Stream(signal, func(id sessionID) bool { return false }, func(frame ForgeChangeRequestStatesFrame) error {
			other <- frame
			if frame.Type == "baseline" && len(frame.States) > 0 {
				t.Error("an unauthorized reader must see no states")
			}
			return context.Canceled
		})
	}()
	<-other
	stop()
	<-done
}
