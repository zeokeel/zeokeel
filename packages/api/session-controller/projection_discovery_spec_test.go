// Port of tests/projection-discovery.host.spec.ts: projection reads
// distinguish ordinary cold history from history that still needs migration,
// and migration hints come from the projection cache only.
//
// Ported cases: "defers V3 migration without reading child bodies or
// publishing a successor", "serves a valid child/empty catalog cache when
// migration is required", "serves other cached hints without inventing a
// missing catalog", "returns no hints from an unrelated cache identity",
// "returns null for an absent Session", "reads a current-format cold catalog
// from disk when its cache is absent", "reports unsupported current-format
// events instead of deferring migration", "returns the observation not-found
// result without a second live lookup", "serves the live registry cut instead
// of a conflicting cached hint", "uses migration preflight before observing a
// Session attached during stat", "reports target metadata I/O failures",
// "honors cancellation while waiting for target metadata", "rejects an
// already-cancelled read before metadata access", "preserves Remote failures
// while reading the migration cache metadata", and "rejects an empty identity
// without querying metadata".
//
// The last three cases — "reports read-prepared historical files as
// migration-required until a successor is published", "reads sequenced
// projections after write publication replaces the disk format status" and
// "reports unavailable projections from an otherwise readable observation" —
// drive the real JSONL generation files plus the `observeSession` seam.

package sessioncontroller

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	"github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// discoveryFixture is one Host over a real JSONL log root with the catalog and
// title units registered; the cache stack is mounted only by seedDiscoveryCache.
type discoveryFixture struct {
	host *testHost
	root string
}

// newDiscoveryFixture composes the fixture; withPersistence mounts the real
// JSONL backend under <root>/logs.
func newDiscoveryFixture(t *testing.T, withPersistence bool) *discoveryFixture {
	t.Helper()
	root := t.TempDir()
	f := &discoveryFixture{root: root}
	var backend sessionpersistence.SessionPersistence
	if withPersistence {
		real, err := jsonl.NewJsonlSessionPersistence(
			jsonl.Config{Root: filepath.Join(root, "logs"), Compression: jsonl.CompressionNone}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		backend = real
	}
	f.host = newTestHostConfigured(t, Options{}, defaultSelection, testImageLimits, nil, backend)
	if _, err := sp.Register(f.host.root, subagent.SubagentCatalogProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Register(f.host.root, sessiontitle.TitleProjectionDefinition); err != nil {
		t.Fatal(err)
	}
	return f
}

// discoveryStoredHeader is the spec's `header` fixture.
type discoveryStoredHeader struct {
	ID            string
	CreatedAt     int64
	Cwd           string
	ParentSession string
	Origin        session.SessionOrigin
	IsSeeded      bool
	Version       int
}

// stored writes one generation file under the real log root and returns its
// path and exact bytes.
func (f *discoveryFixture) stored(t *testing.T, id string, header discoveryStoredHeader) (path, contents string) {
	t.Helper()
	if header.Version == 0 {
		header.Version = session.SessionFormatVersion
	}
	if header.CreatedAt == 0 {
		header.CreatedAt = 10
	}
	line := map[string]any{
		"type": "session", "version": header.Version, "id": id,
		"createdAt": header.CreatedAt, "delegationDepth": 0, "isSeeded": header.IsSeeded,
	}
	if header.Cwd != "" {
		line["cwd"] = header.Cwd
	}
	if header.ParentSession != "" {
		line["parentSession"] = header.ParentSession
	}
	if header.Origin != "" {
		line["origin"] = string(header.Origin)
	}
	data, err := sc2JSONLine(line)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := jsonl.SessionDir(filepath.Join(f.root, "logs"), header.Cwd, session.SessionID(id))
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, jsonl.GenerationLogFilename(header.Version, jsonl.CompressionNone))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, data
}

// projections reads one projection result, failing on an error.
func (f *discoveryFixture) projections(t *testing.T, id string) any {
	t.Helper()
	value, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: session.SessionID(id)})
	if err != nil {
		t.Fatalf("projections(%q) = %v", id, err)
	}
	return value
}

// TestProjectionDiscoveryDefersV3Migration ports "defers V3 migration without
// reading child bodies or publishing a successor": a historical parent read
// reports migration-required with no hints, no Session is published, and every
// generation file stays byte-identical.
func TestProjectionDiscoveryDefersV3Migration(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	parentPath, parentBytes := f.stored(t, "parent", discoveryStoredHeader{Version: 3})
	f.stored(t, "child", discoveryStoredHeader{
		Version: 3, CreatedAt: 20, ParentSession: "parent", Origin: session.OriginSubagent,
	})
	f.stored(t, "grandchild", discoveryStoredHeader{
		Version: 3, CreatedAt: 30, ParentSession: "child", Origin: session.OriginSubagent,
	})
	f.stored(t, "ordinary-fork", discoveryStoredHeader{Version: 3, ParentSession: "parent", IsSeeded: true})
	f.stored(t, "unrelated", discoveryStoredHeader{
		Version: 3, ParentSession: "another-parent", Origin: session.OriginSubagent,
	})

	value := f.projections(t, "parent")
	migration, ok := value.(SessionProjectionsMigration)
	if !ok || migration.Kind != "migration-required" || migration.Values.Len() != 0 {
		t.Fatalf("projections = %#v, want migration-required with no hints", value)
	}
	if got := f.host.sessions.List(); len(got) != 0 {
		t.Fatalf("live Sessions = %d, want 0", len(got))
	}
	contents, err := os.ReadFile(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != parentBytes {
		t.Fatalf("the parent generation file changed: %q", contents)
	}
	entries, err := os.ReadDir(filepath.Dir(parentPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "session.v3.jsonl" {
		t.Fatalf("parent directory = %v, want only session.v3.jsonl", sc2NamesOf(entries))
	}
}

// sc2NamesOf lists directory entry names.
func sc2NamesOf(entries []os.DirEntry) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

// seedDiscoveryCache writes one projection-cache record for header and mounts
// the storage stack plus the cache plugin over <root>/cache.
func (f *discoveryFixture) seedDiscoveryCache(
	t *testing.T, id string, createdAt int64, catalog string, matchingIdentity bool,
) string {
	t.Helper()
	rows := map[string]any{
		"title": map[string]any{"ver": sessiontitle.TitleProjectionDefinition.StateVersion, "seq": 50, "val": "cached title"},
	}
	if catalog != "absent" {
		definition := subagent.SubagentCatalogProjectionDefinition()
		state := definition.Init(session.SessionHeader{ID: session.SessionID(id), CreatedAt: createdAt}, 0)
		if catalog != "empty" {
			state = definition.Apply(state, session.SessionEvent{
				Type: subagent.EventCatalog, Seq: 0, Time: 1,
				Data: subagent.CatalogEvent{
					Version: 1, ChildID: "cached-child", ChildCreatedAt: 2,
					Mode: subagent.CatalogContinuable, Label: "cached child",
				},
			})
		}
		encoded, err := sc2JSONLine(state)
		if err != nil {
			t.Fatal(err)
		}
		rows["subagentCatalog"] = map[string]any{
			"ver": definition.StateVersion, "seq": 50, "val": sc2RawJSON(encoded),
		}
	}
	identity := map[string]any{"createdAt": createdAt}
	if !matchingIdentity {
		identity["createdAt"] = createdAt + 1
	}
	record := map[string]any{
		"identity": map[string]any{
			"formatVersion": session.SessionFormatVersion, "createdAt": identity["createdAt"],
			"isSeeded": false, "inheritedEventCount": 0,
		},
		"rows": rows,
	}
	document, err := sc2JSONLine(map[string]any{
		"version": sessionprojectioncache.ProjectionCacheDomainSpec.Version, "record": record,
	})
	if err != nil {
		t.Fatal(err)
	}
	cacheRoot := filepath.Join(f.root, "cache")
	path := filepath.Join(cacheRoot, sessionprojectioncache.ProjectionCacheDomainSpec.Name,
		"sessions", id+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	mount(t, f.host.root, storage.Plugin{}, nil)
	mount(t, f.host.root, storagejson.Plugin{}, map[string]any{"root": cacheRoot})
	mount(t, f.host.root, storagedomain.Plugin{}, map[string]any{"backend": "json"})
	mount(t, f.host.root, &sessionprojectioncache.Plugin{}, map[string]any{
		"writeEveryEvents": 100, "writeIntervalMs": 60_000,
	})
	return path
}

// TestProjectionDiscoveryServesCachedCatalogUnderMigration ports "serves a
// valid child/empty catalog cache when migration is required": the cached
// title and catalog rows are the only hints, and the empty catalog is served
// as an empty list (never invented).
func TestProjectionDiscoveryServesCachedCatalogUnderMigration(t *testing.T) {
	for _, catalog := range []string{"child", "empty"} {
		t.Run(catalog, func(t *testing.T) {
			f := newDiscoveryFixture(t, true)
			f.stored(t, "cached-parent", discoveryStoredHeader{Version: 3})
			path := f.seedDiscoveryCache(t, "cached-parent", 10, catalog, true)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			value := f.projections(t, "cached-parent")
			migration, ok := value.(SessionProjectionsMigration)
			if !ok || migration.Kind != "migration-required" {
				t.Fatalf("projections = %#v, want migration-required", value)
			}
			if title, _ := migration.Values.Get("title"); sc2JSONValueOf(t, title) != `"cached title"` {
				t.Fatalf("title hint = %s", sc2JSONValueOf(t, title))
			}
			catalogValue, found := migration.Values.Get(subagent.CatalogProjectionKey)
			entries, _ := catalogValue.([]subagent.CatalogEntry)
			if !found {
				t.Fatalf("catalog hint is absent, want %s", catalog)
			}
			if catalog == "empty" {
				if len(entries) != 0 {
					t.Fatalf("the empty catalog invented entries: %#v", entries)
				}
			} else {
				if len(entries) != 1 {
					t.Fatalf("catalog hint = %#v, want one entry", entries)
				}
				if entries[0].ID != "cached-child" || entries[0].CreatedAt != 2 ||
					entries[0].Mode != subagent.CatalogContinuable || entries[0].Label != "cached child" {
					t.Fatalf("cached catalog entry = %#v", entries[0])
				}
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatal("the cache record changed during a migration read")
			}
		})
	}
}

// TestProjectionDiscoveryServesOtherCachedHints ports "serves other cached
// hints without inventing a missing catalog".
func TestProjectionDiscoveryServesOtherCachedHints(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	f.stored(t, "title-parent", discoveryStoredHeader{Version: 3})
	f.seedDiscoveryCache(t, "title-parent", 10, "absent", true)
	value := f.projections(t, "title-parent")
	migration, ok := value.(SessionProjectionsMigration)
	if !ok || migration.Kind != "migration-required" {
		t.Fatalf("projections = %#v", value)
	}
	keys := migration.Values.Keys()
	if len(keys) != 1 || keys[0] != "title" {
		t.Fatalf("hint keys = %v, want only title", keys)
	}
	if title, _ := migration.Values.Get("title"); sc2JSONValueOf(t, title) != `"cached title"` {
		t.Fatalf("title hint = %s", sc2JSONValueOf(t, title))
	}
}

// TestProjectionDiscoveryIgnoresUnrelatedCacheIdentity ports "returns no hints
// from an unrelated cache identity": a recreated Session (same id, different
// createdAt) must not inherit the previous checkpoint.
func TestProjectionDiscoveryIgnoresUnrelatedCacheIdentity(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	f.stored(t, "recreated-parent", discoveryStoredHeader{Version: 3})
	f.seedDiscoveryCache(t, "recreated-parent", 10, "child", false)
	value := f.projections(t, "recreated-parent")
	migration, ok := value.(SessionProjectionsMigration)
	if !ok || migration.Kind != "migration-required" || migration.Values.Len() != 0 {
		t.Fatalf("projections = %#v, want migration-required with no hints", value)
	}
}

// TestProjectionDiscoveryNullForAbsentSession ports "returns null for an absent
// Session (persistence mounted: <bool>)".
func TestProjectionDiscoveryNullForAbsentSession(t *testing.T) {
	for _, withPersistence := range []bool{true, false} {
		name := "without persistence"
		if withPersistence {
			name = "with persistence"
		}
		t.Run(name, func(t *testing.T) {
			f := newDiscoveryFixture(t, withPersistence)
			value := f.projections(t, "missing")
			if value != nil {
				t.Fatalf("projections = %#v, want nil", value)
			}
		})
	}
}

// TestProjectionDiscoveryReadsCurrentColdCatalog ports "reads a current-format
// cold catalog from disk when its cache is absent".
func TestProjectionDiscoveryReadsCurrentColdCatalog(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	path, bytes := f.stored(t, "current-cold", discoveryStoredHeader{})
	event := map[string]any{
		"type": "subagent/catalog", "seq": 0, "time": 1,
		"data": map[string]any{
			"version": 1, "childId": "current-child", "childCreatedAt": 2,
			"mode": "continuable", "label": "worker",
		},
	}
	line, err := sc2JSONLine(event)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(bytes+line), 0o644); err != nil {
		t.Fatal(err)
	}
	value := f.projections(t, "current-cold")
	sequenced, ok := value.(SessionProjectionsSequenced)
	if !ok || sequenced.Kind != "sequenced" || sequenced.AsOfSeq != 0 {
		t.Fatalf("projections = %#v, want sequenced at seq 0", value)
	}
	entries, _ := sequenced.Values.Get(subagent.CatalogProjectionKey)
	list, _ := entries.([]subagent.CatalogEntry)
	if len(list) != 1 || list[0].ID != "current-child" || list[0].Mode != subagent.CatalogContinuable ||
		list[0].Label != "worker" {
		t.Fatalf("catalog = %#v", entries)
	}
	if _, live := f.host.sessions.Get("current-cold"); live {
		t.Fatal("the cold read published the Session")
	}
	if _, live := f.host.agents.Get("current-cold"); live {
		t.Fatal("the cold read resumed an Agent")
	}
}

// TestProjectionDiscoveryReportsUnsupportedCurrentEvent ports "reports
// unsupported current-format events instead of deferring migration".
func TestProjectionDiscoveryReportsUnsupportedCurrentEvent(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	path, bytes := f.stored(t, "corrupt-current", discoveryStoredHeader{})
	line, err := sc2JSONLine(map[string]any{
		"type": "missing/plugin-event", "seq": 0, "time": 1, "data": map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(bytes+line), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: "corrupt-current"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" {
		t.Fatalf("projections error = %v, want gateway/internal", err)
	}
}

// sc2StatPersistence is a persistence seam whose Stat the migration cases
// script; body-bearing operations refuse, as in the spec's header-only fixture.
type sc2StatPersistence struct {
	stat     func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error)
	statNs   int
	openNs   int
	revision string
}

func (p *sc2StatPersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

func (p *sc2StatPersistence) Stat(
	ctx context.Context, id session.SessionID,
) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.statNs++
	return p.stat(ctx, id)
}

func (p *sc2StatPersistence) Create(
	context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions,
) (sessionpersistence.SessionHandle, error) {
	return nil, errSC2NoBody
}

func (p *sc2StatPersistence) Open(
	context.Context, session.SessionID, sessionpersistence.SessionAccess,
) (sessionpersistence.SessionHandle, error) {
	p.openNs++
	return nil, errSC2NoBody
}

func (p *sc2StatPersistence) Flush(context.Context) error { return nil }

// errSC2NoBody reports the header-only seam's refused body read.
var errSC2NoBody = &sc2NoBodyError{}

type sc2NoBodyError struct{}

func (*sc2NoBodyError) Error() string { return "the discovery fixture stores no body" }

// sc2ScriptedHost composes the controller over the scripted persistence seam.
func sc2ScriptedHost(t *testing.T, persistence *sc2StatPersistence) *testHost {
	t.Helper()
	return newTestHostConfigured(t, Options{}, defaultSelection, testImageLimits, nil, persistence)
}

// sc2SnapshotFor builds one stored snapshot for id.
func sc2SnapshotFor(id string, createdAt int64, status sessionpersistence.FormatStatus) *sessionpersistence.SessionPersistenceSnapshot {
	return &sessionpersistence.SessionPersistenceSnapshot{
		Header: session.SessionHeader{
			Version: session.SessionFormatVersion, ID: session.SessionID(id),
			CreatedAt: createdAt, Cwd: "/workspace",
		},
		FormatStatus: status,
	}
}

// TestProjectionDiscoveryObservationNotFoundWithoutSecondLookup ports "returns
// the observation not-found result without a second live lookup (attached:
// <bool>)": a Session that vanishes between stat and observation reads as null,
// and an attached one reads from the live registry.
func TestProjectionDiscoveryObservationNotFoundWithoutSecondLookup(t *testing.T) {
	for _, attached := range []bool{false, true} {
		name := "detached"
		if attached {
			name = "attached"
		}
		t.Run(name, func(t *testing.T) {
			h := sc2ScriptedHost(t, &sc2StatPersistence{})
			persistence, _ := sc2StatPersistenceOf(h)
			calls := 0
			persistence.stat = func(ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
				calls++
				if calls == 1 {
					// A Session that attaches while its metadata is being read
					// is served from the live registry afterwards.
					if attached {
						h.createSession(t, string(id), &session.SessionHeaderMeta{Cwd: "/workspace"})
					}
					return sc2SnapshotFor(string(id), 10, sessionpersistence.FormatCurrent), nil
				}
				return nil, nil
			}
			value, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: "late"})
			if err != nil {
				t.Fatalf("projections = %v", err)
			}
			if !attached {
				if value != nil {
					t.Fatalf("projections = %#v, want nil", value)
				}
				return
			}
			sequenced, ok := value.(SessionProjectionsSequenced)
			if !ok || sequenced.Kind != "sequenced" {
				t.Fatalf("projections = %#v, want the live cut", value)
			}
		})
	}
}

// sc2StatPersistenceOf reads the scripted seam back out of a composed host.
func sc2StatPersistenceOf(h *testHost) (*sc2StatPersistence, bool) {
	service, ok := h.root.Get(sessionpersistence.Key)
	if !ok {
		return nil, false
	}
	persistence, ok := service.(*sc2StatPersistence)
	return persistence, ok
}

// TestProjectionDiscoveryLiveCutBeatsCachedHint ports "serves the live registry
// cut instead of a conflicting cached hint": a live Session never stats.
func TestProjectionDiscoveryLiveCutBeatsCachedHint(t *testing.T) {
	h := sc2ScriptedHost(t, &sc2StatPersistence{
		stat: func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
			t.Fatal("a live read must not stat")
			return nil, nil
		},
	})
	live := h.createSession(t, "live", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := live.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	expected, err := h.projections.Snapshot(live, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: "live"})
	if err != nil {
		t.Fatal(err)
	}
	sequenced, ok := value.(SessionProjectionsSequenced)
	if !ok || sequenced.Kind != "sequenced" || sequenced.AsOfSeq != expected.AsOfSeq {
		t.Fatalf("projections = %#v, want the live cut at %d", value, expected.AsOfSeq)
	}
}

// TestProjectionDiscoveryMigrationPreflightDuringStat ports "uses migration
// preflight before observing a Session attached during stat (stored header
// present: <bool>)": the disk status decides even when a Session attaches
// while its metadata is being read.
func TestProjectionDiscoveryMigrationPreflightDuringStat(t *testing.T) {
	for _, present := range []bool{true, false} {
		name := "absent header"
		if present {
			name = "stored header"
		}
		t.Run(name, func(t *testing.T) {
			h := sc2ScriptedHost(t, &sc2StatPersistence{})
			persistence, _ := sc2StatPersistenceOf(h)
			entered := make(chan struct{})
			finish := make(chan *sessionpersistence.SessionPersistenceSnapshot, 1)
			persistence.stat = func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
				close(entered)
				return <-finish, nil
			}
			type result struct {
				value any
				err   error
			}
			done := make(chan result, 1)
			go func() {
				value, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: "stat-race"})
				done <- result{value, err}
			}()
			<-entered
			live := h.createSession(t, "stat-race", &session.SessionHeaderMeta{Cwd: "/workspace"})
			if _, err := live.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
				t.Fatal(err)
			}
			if present {
				finish <- sc2SnapshotFor("stat-race", 10, sessionpersistence.FormatMigrationRequired)
			} else {
				finish <- nil
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("projections = %v", got.err)
			}
			if present {
				migration, ok := got.value.(SessionProjectionsMigration)
				if !ok || migration.Kind != "migration-required" || migration.Values.Len() != 0 {
					t.Fatalf("projections = %#v, want migration-required", got.value)
				}
				return
			}
			sequenced, ok := got.value.(SessionProjectionsSequenced)
			if !ok || sequenced.Kind != "sequenced" {
				t.Fatalf("projections = %#v, want the live cut", got.value)
			}
		})
	}
}

// TestProjectionDiscoveryReportsMetadataFailure ports "reports target metadata
// I/O failures instead of an empty result".
//
// Deviation: DSH rethrows the `stat` rejection, so the Remote error carries it
// as `cause`; Go's read ignores a failed stat and reaches `gateway/internal`
// through the following observation read instead, losing the cause.
func TestProjectionDiscoveryReportsMetadataFailure(t *testing.T) {
	h := sc2ScriptedHost(t, &sc2StatPersistence{
		stat: func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
			return nil, errSC2Metadata
		},
	})
	_, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: "failed-metadata"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" {
		t.Fatalf("projections error = %v, want gateway/internal", err)
	}
}

// errSC2Metadata is the scripted metadata failure.
var errSC2Metadata = &sc2MetadataError{}

type sc2MetadataError struct{}

func (*sc2MetadataError) Error() string { return "target metadata unavailable" }

// TestProjectionDiscoveryHonoursCancellationWhileStatting ports "honors
// cancellation while waiting for target metadata".
func TestProjectionDiscoveryHonoursCancellationWhileStatting(t *testing.T) {
	h := sc2ScriptedHost(t, &sc2StatPersistence{})
	persistence, _ := sc2StatPersistenceOf(h)
	entered := make(chan struct{})
	finish := make(chan struct{})
	persistence.stat = func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		close(entered)
		<-finish
		return sc2SnapshotFor("cancelled-metadata", 10, sessionpersistence.FormatCurrent), nil
	}
	signal, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.controller.Projections(&gateway.Invocation{Signal: signal},
			SessionProjectionsRequest{SessionID: "cancelled-metadata"})
		done <- err
	}()
	<-entered
	cancel()
	close(finish)
	err := <-done
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/cancelled" {
		t.Fatalf("projections error = %v, want gateway/cancelled", err)
	}
}

// TestProjectionDiscoveryRejectsCancelledReadBeforeStat ports "rejects an
// already-cancelled read before metadata access".
func TestProjectionDiscoveryRejectsCancelledReadBeforeStat(t *testing.T) {
	h := sc2ScriptedHost(t, &sc2StatPersistence{
		stat: func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
			t.Fatal("a cancelled read must not stat")
			return nil, nil
		},
	})
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.controller.Projections(&gateway.Invocation{Signal: signal},
		SessionProjectionsRequest{SessionID: "cancelled"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/cancelled" {
		t.Fatalf("projections error = %v, want gateway/cancelled", err)
	}
}

// TestProjectionDiscoveryPreservesRemoteFailure ports "preserves Remote
// failures while reading the migration cache metadata".
func TestProjectionDiscoveryPreservesRemoteFailure(t *testing.T) {
	failure := gateway.NewRemoteError("gateway/internal", "metadata failure", map[string]any{})
	h := sc2ScriptedHost(t, &sc2StatPersistence{
		stat: func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
			return nil, failure
		},
	})
	_, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: "typed-failures"})
	if err == nil {
		t.Fatal("projections succeeded, want the preserved Remote failure")
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" || remote.Message != "metadata failure" {
		t.Fatalf("projections error = %v, want the original Remote failure", err)
	}
}

// TestProjectionDiscoveryRejectsEmptyIdentity ports "rejects an empty identity
// without querying metadata".
func TestProjectionDiscoveryRejectsEmptyIdentity(t *testing.T) {
	h := sc2ScriptedHost(t, &sc2StatPersistence{
		stat: func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
			t.Fatal("an empty identity must not stat")
			return nil, nil
		},
	})
	_, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: ""})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/bad-request" {
		t.Fatalf("projections error = %v, want gateway/bad-request", err)
	}
}

// sc2JSONLine renders one compact JSON document with a trailing newline.
func sc2JSONLine(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}

// sc2JSONValueOf renders one projection value the way the wire encodes it.
func sc2JSONValueOf(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode %#v: %v", value, err)
	}
	return string(data)
}

// sc2RawJSON marks one already-encoded document as the checkpoint row value.
func sc2RawJSON(document string) json.RawMessage { return json.RawMessage(document) }

// TestProjectionDiscoveryReadPreparedStaysMigrationRequired ports "reports
// read-prepared historical files as migration-required until a successor is
// published": observing the file does not publish it, so the disk status and
// the projection answer stay migration-required and the generation stays
// byte-identical.
func TestProjectionDiscoveryReadPreparedStaysMigrationRequired(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	parentPath, parentBytes := f.stored(t, "prepared-cold", discoveryStoredHeader{Version: 3})
	observation, err := f.host.query.ObserveSession("prepared-cold", sessionquery.SessionObservationOptions{
		Signal: context.Background(), ProjectionMode: sessionquery.ProjectionModeAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	observation.Dispose()

	backend, _ := cordis.Get(f.host.root, sessionpersistence.Key)
	stat, err := backend.Stat(context.Background(), "prepared-cold")
	if err != nil {
		t.Fatal(err)
	}
	if stat.FormatStatus != sessionpersistence.FormatMigrationRequired {
		t.Fatalf("format status = %q", stat.FormatStatus)
	}
	value := f.projections(t, "prepared-cold")
	migration, ok := value.(SessionProjectionsMigration)
	if !ok || migration.Kind != "migration-required" || migration.Values.Len() != 0 {
		t.Fatalf("projections = %#v", value)
	}
	if got := f.host.sessions.List(); len(got) != 0 {
		t.Fatalf("live Sessions = %d", len(got))
	}
	contents, err := os.ReadFile(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != parentBytes {
		t.Fatalf("the generation changed: %q", contents)
	}
	entries, err := os.ReadDir(filepath.Dir(parentPath))
	if err != nil {
		t.Fatal(err)
	}
	if names := sc2NamesOf(entries); len(names) != 1 || names[0] != "session.v3.jsonl" {
		t.Fatalf("directory = %v", names)
	}
}

// TestProjectionDiscoverySequencedAfterWritePublication ports "reads sequenced
// projections after write publication replaces the disk format status".
func TestProjectionDiscoverySequencedAfterWritePublication(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	parentPath, parentBytes := f.stored(t, "published-cold", discoveryStoredHeader{Version: 3})
	observation, err := f.host.query.ObserveSession("published-cold", sessionquery.SessionObservationOptions{
		Signal: context.Background(), ProjectionMode: sessionquery.ProjectionModeAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer observation.Dispose()
	if observation.Projections == nil {
		t.Fatal("the observation carried no baseline")
	}
	expected := SessionProjectionsSequenced{
		Kind: "sequenced", AsOfSeq: observation.Projections.AsOfSeq,
		Values: mapSessionProjectionValues(observation.Projections.Values, nil),
	}
	value := f.projections(t, "published-cold")
	if migration, ok := value.(SessionProjectionsMigration); !ok || migration.Kind != "migration-required" {
		t.Fatalf("first read = %#v", value)
	}

	backend, _ := cordis.Get(f.host.root, sessionpersistence.Key)
	writer, err := backend.Open(context.Background(), "published-cold", sessionpersistence.AccessWrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(context.Background()); err != nil {
		_ = writer.Close()
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	stat, err := backend.Stat(context.Background(), "published-cold")
	if err != nil {
		t.Fatal(err)
	}
	if stat.FormatStatus != sessionpersistence.FormatCurrent {
		t.Fatalf("format status = %q", stat.FormatStatus)
	}
	second := f.projections(t, "published-cold")
	sequenced, ok := second.(SessionProjectionsSequenced)
	if !ok || sequenced.Kind != "sequenced" || sequenced.AsOfSeq != expected.AsOfSeq {
		t.Fatalf("second read = %#v, want %#v", second, expected)
	}
	if got := f.host.sessions.List(); len(got) != 0 {
		t.Fatalf("live Sessions = %d", len(got))
	}
	contents, err := os.ReadFile(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != parentBytes {
		t.Fatalf("the historical generation changed: %q", contents)
	}
	entries, err := os.ReadDir(filepath.Dir(parentPath))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, name := range sc2NamesOf(entries) {
		if name != "session.lock" {
			names = append(names, name)
		}
	}
	if len(names) != 2 {
		t.Fatalf("generations = %v", names)
	}
}

// TestProjectionDiscoveryReportsUnavailableProjections ports "reports
// unavailable projections from an otherwise readable observation".
func TestProjectionDiscoveryReportsUnavailableProjections(t *testing.T) {
	f := newDiscoveryFixture(t, true)
	f.stored(t, "without-projections", discoveryStoredHeader{})
	original := f.host.controller.history.observeSession
	f.host.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		options.ProjectionMode = sessionquery.ProjectionModeNone
		return transportObserve(f.host, original, sessionID, options)
	}
	_, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: "without-projections"})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "session/projections-unavailable" {
		t.Fatalf("error = %v", err)
	}
}
