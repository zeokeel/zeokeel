// Port of the two unported cases of DSH packages/core/agent-loop/tests/
// fork-source.spec.ts ("stores a prepared open-prefix seed without changing its
// marker or repair order" over sqlite/jsonl, and "flushes the selected prefix
// with initial durable count $persistedCount before later parent writes").
//
// DSH spies on `ctx.sessionPersistence.stat`/`open`/`create` and reads the
// sqlite Segment table through `.segment/sessions.sqlite`; the Go forms are
// the Go-only `sqlite.Spec` observers (nil = production behavior) and a direct
// read of the same database file (see PARITY.md).

package agentloop

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sqlitepersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence-sqlite"
)

// forkSourceEnv mounts one real persistence backend and the loop over it.
type forkSourceEnv struct {
	*harness
	persistence sessionpersistence.SessionPersistence
	spec        *sqlitepersistence.Spec
	dir         string
}

func newForkSourceEnv(t *testing.T, storage string) *forkSourceEnv {
	t.Helper()
	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := mountHarnessServices(t, root, nil)
	h.adapter = newMockAdapter()
	if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"root": dir, "compression": "none"}
	if storage == "sqlite" {
		spec := &sqlitepersistence.Spec{}
		mount(t, root, pluginEntry{sqlitepersistence.Plugin{}, config})
		persistence, _ := cordis.Get(root, sessionpersistence.Key)
		provider, ok := persistence.(*sqlitepersistence.SqliteSessionPersistence)
		if !ok {
			t.Fatalf("sqlite provider %T", persistence)
		}
		provider.Spec = spec
		h.loopForkLoop(t, root)
		return &forkSourceEnv{harness: h, persistence: persistence, spec: spec, dir: dir}
	}
	mount(t, root, pluginEntry{jsonl.Plugin{}, config})
	persistence, _ := cordis.Get(root, sessionpersistence.Key)
	h.loopForkLoop(t, root)
	return &forkSourceEnv{harness: h, persistence: persistence, dir: dir}
}

// loopForkLoop mounts the loop after the backend, so teardown unwinds the loop
// first.
func (h *harness) loopForkLoop(t *testing.T, root cordis.Context) {
	t.Helper()
	mount(t, root, pluginEntry{&Plugin{}, map[string]any{
		"agents": []any{}, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls),
	}})
	h.loop, _ = cordis.Get(root, Key)
	if h.loop == nil {
		t.Fatal("agentLoop service missing")
	}
}

// parentWithTurn creates one live parent Session with a durable turn and
// returns it with its write handle.
func (e *forkSourceEnv) parentWithTurn(t *testing.T, events ...string) (*session.Session, sessionpersistence.SessionHandle) {
	t.Helper()
	parent, err := e.store.Create(e.root, "parent", nil)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := e.persistence.Create(context.Background(), parent.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	for _, literal := range events {
		event := persistenceTestEvents(t, literal)[0]
		if _, err := parent.Append(event.Type, event.Data, nil); err != nil {
			t.Fatal(err)
		}
	}
	return parent, writer
}

func eventSeqTypes(events []session.SessionEvent) []string {
	var out []string
	for _, event := range events {
		out = append(out, fmt.Sprintf("%s@%d", event.Type, event.Seq))
	}
	return out
}

// "stores a prepared open-prefix seed without changing its marker or repair
// order" (it.each sqlite/jsonl).
func TestForkSourceStoresThePreparedSeedUntouched(t *testing.T) {
	for _, storage := range []string{"sqlite", "jsonl"} {
		t.Run(storage, func(t *testing.T) {
			env := newForkSourceEnv(t, storage)
			parent, _ := env.parentWithTurn(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`)
			seed := session.BuildForkSeed(parent.SnapshotEvents(0, session.SessionLogOffset(parent.Seq()+1)), 0)
			if want := []string{"turn/start@0", "session/end-seed@1", "turn/end@2"}; !slices.Equal(eventSeqTypes(seed), want) {
				t.Fatalf("seed %v", eventSeqTypes(seed))
			}
			marker := seed[1]
			if marker.Type != session.EventEndSeed || string(mustJSON(t, marker.Data)) != `{"inherited":true}` {
				t.Fatalf("marker %s %s", marker.Type, mustJSON(t, marker.Data))
			}
			end := seed[2]
			if end.Type != session.EventTurnEnd || !strings.Contains(string(mustJSON(t, end.Data)), `"forked"`) {
				t.Fatalf("repair %s %s", end.Type, mustJSON(t, end.Data))
			}
			var stats, opens []session.SessionID
			var mu sync.Mutex
			if env.spec != nil {
				env.spec.Stat = func(id session.SessionID) { mu.Lock(); stats = append(stats, id); mu.Unlock() }
				env.spec.Open = func(id session.SessionID) { mu.Lock(); opens = append(opens, id); mu.Unlock() }
			}
			inherited := session.SessionLogOffset(1)
			handle, err := env.agents.Create(env.root, agent.CreateAgentOptions{
				SessionID: "child", Seed: seed, InheritedEventCount: &inherited,
				Meta:         &agent.CreateAgentMeta{IsSeeded: true},
				ParentSource: &agent.ParentSource{SessionID: parent.ID(), EndSeq: 1},
				AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := handle.Agent.Session().SnapshotEvents(0, session.SessionLogOffset(handle.Agent.Session().Seq()+1)); !slices.Equal(eventSeqTypes(got), eventSeqTypes(seed)) {
				t.Fatalf("child snapshot %v", eventSeqTypes(got))
			}
			mu.Lock()
			for _, id := range stats {
				if id == parent.ID() {
					t.Fatalf("the fork stat'ed its parent: %v", stats)
				}
			}
			for _, id := range opens {
				if id == parent.ID() {
					t.Fatalf("the fork opened its parent: %v", opens)
				}
			}
			mu.Unlock()
			if err := handle.Dispose(); err != nil {
				t.Fatal(err)
			}
			reader, err := env.persistence.Open(context.Background(), "child", sessionpersistence.AccessRead)
			if err != nil {
				t.Fatal(err)
			}
			read, err := reader.Read(context.Background(), 0, sessionpersistence.ReadAll)
			if err != nil {
				t.Fatal(err)
			}
			_ = reader.Close()
			if !slices.Equal(eventSeqTypes(read.Events), eventSeqTypes(seed)) {
				t.Fatalf("stored child %v", eventSeqTypes(read.Events))
			}
		})
	}
}

// mustJSON renders one event's data for assertions.
func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// headSegmentRow reads the child's head Segment row from the shared database.
func headSegmentRow(t *testing.T, path string, id session.SessionID) (shared bool, baseSeq int64) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRow(`SELECT parent_id IS NOT NULL AS shared, base_seq FROM segments WHERE segment_id =
		(SELECT head_segment_id FROM sessions WHERE session_id = ?)`, string(id)).Scan(&shared, &baseSeq); err != nil {
		t.Fatalf("head segment of %s: %v", id, err)
	}
	return shared, baseSeq
}

// "flushes the selected prefix with initial durable count $persistedCount
// before later parent writes" (it.each 0/1/2/4).
func TestForkSourceFlushesTheSelectedPrefixBeforeLaterParentWrites(t *testing.T) {
	for _, persistedCount := range []int{0, 1, 2, 4} {
		t.Run(fmt.Sprintf("durable-%d", persistedCount), func(t *testing.T) {
			env := newForkSourceEnv(t, "sqlite")
			parent, writer := env.parentWithTurn(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`)
			if persistedCount == 1 {
				if err := writer.Flush(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := parent.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
				t.Fatal(err)
			}
			if persistedCount == 2 {
				if err := writer.Flush(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			prefix := parent.SnapshotEvents(0, session.SessionLogOffset(parent.Seq()+1))
			if _, err := parent.Append(session.EventTurnStart, map[string]any{"turn": 2}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := parent.Append(session.EventTurnEnd, map[string]any{"turn": 2, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
				t.Fatal(err)
			}
			if persistedCount == 4 {
				if err := writer.Flush(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			seed := session.BuildForkSeed(prefix, 1)

			var mu sync.Mutex
			var createOptions *sessionpersistence.SessionPersistenceCreateOptions
			truth := true
			env.spec.Create = func(_ session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions) {
				mu.Lock()
				createOptions = options
				mu.Unlock()
				if options == nil || options.ParentSource == nil {
					t.Fatal("the sharing backend received no parent source")
				}
				if options.ParentSource.SessionID != parent.ID() || options.ParentSource.EndSeq != session.SessionLogOffset(len(prefix)) ||
					!slices.Equal(eventSeqTypes(options.ParentSource.Events), eventSeqTypes(seed)) {
					t.Fatalf("parent source %+v", options.ParentSource)
				}
				snapshot, err := env.persistence.Stat(context.Background(), parent.ID())
				if err != nil {
					t.Fatal(err)
				}
				durable := 0
				if snapshot != nil && snapshot.EventCount != nil {
					durable = *snapshot.EventCount
				}
				if durable != persistedCount {
					t.Fatalf("durable count %d, want %d", durable, persistedCount)
				}
				_ = truth
			}
			inherited := session.SessionLogOffset(2)
			handle, err := env.agents.Create(env.root, agent.CreateAgentOptions{
				SessionID: "child", Seed: seed, InheritedEventCount: &inherited,
				Meta:         &agent.CreateAgentMeta{IsSeeded: true},
				ParentSource: &agent.ParentSource{SessionID: parent.ID(), EndSeq: 2},
				AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
			})
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			got := createOptions
			mu.Unlock()
			if got == nil {
				t.Fatal("the backend was never asked to create the child")
			}
			if handle.Agent.Session().InheritedEventCount() != 2 {
				t.Fatalf("inherited %d", handle.Agent.Session().InheritedEventCount())
			}
			childPrefix := handle.Agent.Session().SnapshotEvents(0, 2)
			if !slices.Equal(eventSeqTypes(childPrefix), eventSeqTypes(prefix)) {
				t.Fatalf("child prefix %v", eventSeqTypes(childPrefix))
			}
			// The parent keeps writing after the child row was created.
			if _, err := parent.Append(session.EventTurnStart, map[string]any{"turn": 3}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := parent.Append(session.EventTurnEnd, map[string]any{"turn": 3, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
				t.Fatal(err)
			}
			if err := writer.Flush(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := handle.Dispose(); err != nil {
				t.Fatal(err)
			}

			shared, baseSeq := headSegmentRow(t, filepath.Join(env.dir, ".segments", "sessions.sqlite"), "child")
			if !shared || baseSeq != int64(len(prefix)) {
				t.Fatalf("child head segment shared=%v base_seq=%d, want shared, %d", shared, baseSeq, len(prefix))
			}
			snapshot, err := env.persistence.Stat(context.Background(), parent.ID())
			if err != nil {
				t.Fatal(err)
			}
			durable := 0
			if snapshot != nil && snapshot.EventCount != nil {
				durable = *snapshot.EventCount
			}
			if durable != 6 {
				t.Fatalf("parent durable count %d, want 6", durable)
			}
			reader, err := env.persistence.Open(context.Background(), "child", sessionpersistence.AccessRead)
			if err != nil {
				t.Fatal(err)
			}
			read, err := reader.Read(context.Background(), 0, sessionpersistence.ReadAll)
			if err != nil {
				t.Fatal(err)
			}
			_ = reader.Close()
			if !slices.Equal(eventSeqTypes(read.Events), eventSeqTypes(handle.Agent.Session().SnapshotEvents(0, session.SessionLogOffset(handle.Agent.Session().Seq()+1)))) {
				t.Fatalf("stored child %v", eventSeqTypes(read.Events))
			}
		})
	}
}
