// Backfilled cases of DSH
// packages/session-query/session-query-sqlite/tests/sqlite.spec.ts: real
// JSONL persistence integration and derived-index reconciliation across
// reopens.

package sessionquerysqlite

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestCombinesRealJSONLPersistenceWithTheSearchService(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, mount := range []struct {
		plugin cordis.Plugin
		config map[string]any
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{jsonl.Plugin{}, map[string]any{"root": filepath.Join(t.TempDir(), "sessions"), "compression": "none"}},
	} {
		if _, err := root.Plugin(mount.plugin, mount.config); err != nil {
			t.Fatal(err)
		}
	}
	engine := &Plugin{}
	fiber, err := root.Plugin(engine, map[string]any{"path": filepath.Join(t.TempDir(), "derived.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := fiber.Error(); err != nil {
		t.Fatal(err)
	}
	store, _ := root.Get(persistence.Key)
	meta := header("real", 10)
	writer, err := store.Create(context.Background(), meta, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Append(context.Background(), messageEvents(t, "real JSONL needle")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	page, err := engine.Engine.SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "JSONL needle"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Header.ID != "real" || !page.Items[0].Persisted || page.Items[0].Live {
		t.Fatalf("%+v %v", page, err)
	}
	events, err := engine.Engine.SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: "real", Query: "JSONL needle"})
	if err != nil || len(events.Items) != 1 || events.Items[0].Seq != 0 {
		t.Fatal(events, err)
	}
	_, err = engine.Engine.SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: "absent", Query: "needle"})
	mustCode(t, err, sq.CodeSessionNotFound)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	// The stored log is untouched by search: it still opens and reads.
	reader, err := store.Open(context.Background(), "real", persistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	if reader.Header().ID != "real" {
		t.Fatal(reader.Header())
	}
	result, err := reader.Read(context.Background(), 0, persistence.ReadAll)
	if err != nil || len(result.Events) != 1 || result.Events[0].Seq != 0 {
		t.Fatal(result, err)
	}
	_ = reader.Close()
}

// generationRows reads the persisted generation of every indexed session.
func generationRows(t *testing.T, path string) map[string]int64 {
	t.Helper()
	db, err := openConn(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.close() }()
	rows, err := db.all("SELECT id, generation FROM persisted_sessions ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, r := range rows {
		out[r.str("id")] = r.int("generation")
	}
	return out
}

func TestPreservesUnchangedGenerationsWhileReconciling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generations.db")
	p := newTestPersistence()
	p.set(header("unchanged", 1), messageEvents(t, "unchanged needle"))
	p.set(header("changed", 1), messageEvents(t, "old needle"))
	p.set(header("deleted", 1), messageEvents(t, "deleted needle"))
	first := mustEnv(t, map[string]any{"path": path})
	first.mount(t, p)
	eq(t, searchIDs(t, first, "needle"), []string{"changed", "deleted", "unchanged"})
	if p.readCount("unchanged") != 1 || p.readCount("changed") != 1 || p.readCount("deleted") != 1 {
		t.Fatal(p.reads)
	}
	eq(t, searchIDs(t, first, "needle"), []string{"changed", "deleted", "unchanged"})
	if p.readCount("unchanged") != 1 || p.readCount("changed") != 1 || p.readCount("deleted") != 1 {
		t.Fatal(p.reads)
	}
	before := generationRows(t, path)
	if err := first.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}

	p.remove("deleted")
	p.set(header("changed", 1), messageEvents(t, "changed needle"))
	p.set(header("added", 1), messageEvents(t, "added needle"))
	second := mustEnv(t, map[string]any{"path": path})
	second.mount(t, p)
	eq(t, searchIDs(t, second, "needle"), []string{"added", "changed", "unchanged"})
	if p.readCount("unchanged") != 1 || p.readCount("changed") != 2 || p.readCount("deleted") != 1 || p.readCount("added") != 1 {
		t.Fatal(p.reads)
	}
	after := generationRows(t, path)
	if after["unchanged"] != before["unchanged"] {
		t.Fatal(before, after)
	}
	if after["changed"] <= before["changed"] {
		t.Fatal(before, after)
	}
	if _, ok := after["deleted"]; ok {
		t.Fatal(after)
	}
	if _, ok := after["added"]; !ok {
		t.Fatal(after)
	}
}

// countingPersistence counts Open calls (DSH spies `sessionPersistence.open`).
type countingPersistence struct {
	persistence.SessionPersistence
	opens atomic.Int64
}

func (p *countingPersistence) Open(ctx context.Context, id session.SessionID, access persistence.SessionAccess) (persistence.SessionHandle, error) {
	p.opens.Add(1)
	return p.SessionPersistence.Open(ctx, id, access)
}

func TestReconcilesReopenedDerivedIndexRevisions(t *testing.T) {
	rootA := filepath.Join(t.TempDir(), "sessions-a")
	rootB := filepath.Join(t.TempDir(), "sessions-b")
	searchPath := filepath.Join(t.TempDir(), "derived-collision.db")
	meta := header("same-id", 10)

	mountReal := func(root string) (*Plugin, *countingPersistence) {
		t.Helper()
		cordisRoot := cordis.Root()
		t.Cleanup(func() { _ = cordisRoot.DisposeAll() })
		if _, err := cordisRoot.Plugin(session.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := cordisRoot.Plugin(sp.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
		backend, err := jsonl.NewJsonlSessionPersistence(jsonl.Config{Root: root, Compression: jsonl.CompressionNone}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		counting := &countingPersistence{SessionPersistence: backend}
		if _, err := cordisRoot.Provide(persistence.Key, persistence.SessionPersistence(counting)); err != nil {
			t.Fatal(err)
		}
		engine := &Plugin{}
		fiber, err := cordisRoot.Plugin(engine, map[string]any{"path": searchPath})
		if err != nil {
			t.Fatal(err)
		}
		if err := fiber.Error(); err != nil {
			t.Fatal(err)
		}
		return engine, counting
	}
	storeSession := func(store persistence.SessionPersistence, events []session.SessionEvent) {
		t.Helper()
		writer, err := store.Create(context.Background(), meta, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.Append(context.Background(), events); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	}

	first, opensA := mountReal(rootA)
	storeSession(opensA, messageEvents(t, "alpha source"))
	eq(t, searchIDsFromEngine(t, first, "alpha"), []string{"same-id"})
	if opensA.opens.Load() != 1 {
		t.Fatal(opensA.opens.Load())
	}

	reopened, opensAAgain := mountReal(rootA)
	eq(t, searchIDsFromEngine(t, reopened, "alpha"), []string{"same-id"})
	if opensAAgain.opens.Load() != 0 {
		t.Fatal("reopened index reread an unchanged revision", opensAAgain.opens.Load())
	}

	second, opensB := mountReal(rootB)
	storeSession(opensB, messageEvents(t, "bravo source"))
	eq(t, searchIDsFromEngine(t, second, "bravo"), []string{"same-id"})
	if opensB.opens.Load() != 1 {
		t.Fatal(opensB.opens.Load())
	}
	eq(t, searchIDsFromEngine(t, second, "alpha"), []string{})
}

func searchIDsFromEngine(t *testing.T, engine *Plugin, query string) []string {
	t.Helper()
	page, err := engine.Engine.SearchSessions(context.Background(), sq.SessionSearchRequest{Query: query})
	if err != nil {
		t.Fatal(err)
	}
	return ids(page)
}
