// Port of DSH session-persistence-sqlite/tests/persistence.spec.ts contract
// wiring and plugin cases: the shared handle contract runs against the
// mounted plugin, with a same-root reopen.

package sessionpersistencesqlite

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type mounted struct {
	root        cordis.Context
	persistence sessionpersistence.SessionPersistence
}

func mount(t testing.TB, root string, extra map[string]any) mounted {
	t.Helper()
	ctx := cordis.Root()
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"root": root}
	for key, value := range extra {
		config[key] = value
	}
	if _, err := ctx.Plugin(Plugin{}, config); err != nil {
		t.Fatal(err)
	}
	persistence, ok := ctx.Get(sessionpersistence.Key)
	if !ok {
		t.Fatal("sessionPersistence not provided")
	}
	return mounted{root: ctx, persistence: persistence}
}

func (m mounted) instance(t testing.TB) persistencetest.ContractBackendInstance {
	return persistencetest.ContractBackendInstance{Persistence: m.persistence, Dispose: func() {
		if err := m.root.DisposeAll(); err != nil {
			t.Errorf("dispose: %v", err)
		}
	}}
}

func TestPersistenceContract(t *testing.T) {
	persistencetest.RunPersistenceContract(t, "sqlite", func(t *testing.T) persistencetest.ContractBackend {
		root := t.TempDir()
		return persistencetest.ContractBackend{
			ContractBackendInstance: mount(t, root, nil).instance(t),
			Reopen:                  func() persistencetest.ContractBackendInstance { return mount(t, root, nil).instance(t) },
		}
	})
}

func TestPluginInitializesOnFirstCreate(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, nil)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	database := filepath.Join(root, ".segments", "sessions.sqlite")
	if _, err := os.Stat(database); !os.IsNotExist(err) {
		t.Fatalf("database created before first use: %v", err)
	}
	header := persistencetest.Meta("first", "/work")
	handle, err := m.persistence.Create(bg, header, nil)
	must(t, err)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	if _, err := os.Stat(database); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".segments", markerName("first"))); err != nil {
		t.Fatalf("routing record: %v", err)
	}
	snapshot, err := m.persistence.Stat(bg, "first")
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != len(persistencetest.OneTurnLog(t)) {
		t.Fatalf("snapshot %+v", snapshot)
	}
}

func TestLiveRoutingThroughSessionStore(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, nil)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	store, _ := m.root.Get(session.Key)
	header := session.BuildSessionHeader("live", nil)
	handle, err := m.persistence.Create(bg, header, nil)
	must(t, err)
	live, err := store.Create(m.root, "live", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &header.CreatedAt}})
	must(t, err)
	if _, err := live.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	participated, err := store.Flush(bg, live)
	must(t, err)
	if !participated {
		t.Fatal("flush did not reach the backend")
	}
	if n := countEvents(t, m.persistence, "live"); n != 1 {
		t.Fatalf("flushed %d", n)
	}
	if _, err := live.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for countEvents(t, m.persistence, "live") != 2 {
		if time.Now().After(deadline) {
			t.Fatal("batched live write never landed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	must(t, handle.Close())
}

func countEvents(t testing.TB, p sessionpersistence.SessionPersistence, id session.SessionID) int {
	t.Helper()
	snapshot, err := p.Stat(bg, id)
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil {
		return -1
	}
	return *snapshot.EventCount
}

func markerName(id session.SessionID) string {
	p := &SqliteSessionPersistence{directory: ""}
	return filepath.Base(p.markerPath(id))
}
