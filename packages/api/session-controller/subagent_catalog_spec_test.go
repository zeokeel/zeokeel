// Port of tests/subagent-catalog.host.spec.ts: the parent-owned
// `subagentCatalog` unit read through `session/projections`, plus the Agent
// availability the listing reports independently of it.
//
// Ported cases: "pushes complete catalog values through the shared control
// stream", "reads an uncached parent catalog without loading an Agent
// (explicit current format: <bool>)", "uses disk migration status instead of
// the normalized header version to defer a cold catalog read", "serves a live
// parent from its maintained registry state without folding its log", "reports
// Agent availability through Session summaries independently of projections",
// "does not republish a Session when its Agent outlives the Session
// registration", "reads registered projections without a subagent provider or
// catalog key", and "validates the parent id and keeps not-found distinct from
// cancellation".
//
// The last case, "reports a live snapshot failure without falling back to
// stored metadata", drives a throwing projection unit (the Go shape of DSH's
// `vi.spyOn(sessionProjections, 'snapshot')` throw).

package sessioncontroller

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// catalogEvent is the spec's one parent catalog fact.
func catalogEvent(child string, createdAt int64, mode, label string) map[string]any {
	return map[string]any{
		"version": 1, "childId": child, "childCreatedAt": createdAt, "mode": mode, "label": label,
	}
}

// catalogFixture composes the host with the catalog unit registered and,
// optionally, the real JSONL backend holding one parent generation.
type catalogFixture struct {
	host *testHost
	root string
}

// newCatalogFixture mounts the store, registry, Agent registry, the catalog
// unit and the session-query engine; `stored` selects the JSONL backend.
func newCatalogFixture(t *testing.T, stored bool) *catalogFixture {
	t.Helper()
	root := t.TempDir()
	f := &catalogFixture{root: root}
	var backend sessionpersistence.SessionPersistence
	if stored {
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
	return f
}

// storeParent writes one stored parent generation carrying the catalog fact.
func (f *catalogFixture) storeParent(t *testing.T, id string, version int, event map[string]any) {
	t.Helper()
	header := map[string]any{
		"type": "session", "version": version, "id": id, "createdAt": 1,
		"delegationDepth": 0, "isSeeded": false,
	}
	line, err := sc2JSONLine(header)
	if err != nil {
		t.Fatal(err)
	}
	if event != nil {
		record := map[string]any{"type": "subagent/catalog", "seq": 0, "time": 1, "data": event}
		recorded, err := sc2JSONLine(record)
		if err != nil {
			t.Fatal(err)
		}
		line += recorded
	}
	dir, err := jsonl.SessionDir(filepath.Join(f.root, "logs"), "", session.SessionID(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, jsonl.GenerationLogFilename(version, jsonl.CompressionNone)),
		[]byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sc2Int64Ptr is the address of one literal int64 (the header's optional
// creation time).
func sc2Int64Ptr(value int64) *int64 { return &value }

// registerAgent publishes one idle Agent and returns its detach function.
func (f *catalogFixture) registerAgent(t *testing.T, s *session.Session) func() {
	t.Helper()
	stub := &stubAgent{id: s.ID(), session: s, status: agent.StatusIdle, ctx: f.host.root}
	detach, err := f.host.agents.Register(f.host.root, stub)
	if err != nil {
		t.Fatal(err)
	}
	return detach
}

// TestSubagentCatalogPushesCompleteValuesThroughControl ports "pushes complete
// catalog values through the shared control stream": the baseline starts empty
// and the appended fact arrives as one projection frame.
func TestSubagentCatalogPushesCompleteValuesThroughControl(t *testing.T) {
	f := newCatalogFixture(t, false)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan any, 8)
	done := make(chan error, 1)
	go func() {
		done <- f.host.controller.Control(&gateway.Invocation{Signal: signal}, func(frame SessionControlFrame) error {
			frames <- frame
			return nil
		})
	}()
	// The baseline arrives first, then the appended catalog frame.
	var baseline SessionControlBaselineFrame
	select {
	case frame := <-frames:
		value, ok := frame.(SessionControlBaselineFrame)
		if !ok {
			t.Fatalf("first frame = %#v, want the baseline", frame)
		}
		baseline = value
	case <-time.After(2 * time.Second):
		t.Fatal("no control baseline arrived")
	}
	if baseline.Value.Projections.Len() != 0 {
		t.Fatalf("baseline projections = %d, want none", baseline.Value.Projections.Len())
	}
	parent := f.host.createSession(t, "catalog-parent", &session.SessionHeaderMeta{CreatedAt: sc2Int64Ptr(7), Cwd: "/workspace"})
	if _, err := parent.Append("subagent/catalog", catalogEvent("catalog-child", 8, "continuable", "worker"), nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case frame := <-frames:
			push, ok := frame.(SessionControlProjectionFrame)
			if !ok {
				continue
			}
			if push.SessionID != "catalog-parent" {
				t.Fatalf("frame Session = %q", push.SessionID)
			}
			value, found := sc2ChangeOf(push.Changes, subagent.CatalogProjectionKey)
			if !found {
				continue
			}
			entries, _ := value.([]subagent.CatalogEntry)
			if len(entries) != 1 || entries[0].ID != "catalog-child" || entries[0].CreatedAt != 8 ||
				entries[0].Mode != subagent.CatalogContinuable || entries[0].Label != "worker" {
				t.Fatalf("catalog change = %#v", value)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("the control stream did not end")
			}
			return
		case <-deadline:
			t.Fatal("no subagentCatalog projection frame arrived")
		}
	}
}

// TestSubagentCatalogReadsUncachedParentWithoutAgent ports "reads an uncached
// parent catalog without loading an Agent (explicit current format: <bool>)":
// the cold read serves the catalog from disk and publishes neither a Session
// nor an Agent.
func TestSubagentCatalogReadsUncachedParentWithoutAgent(t *testing.T) {
	f := newCatalogFixture(t, true)
	f.storeParent(t, "catalog-parent", session.SessionFormatVersion, catalogEvent("catalog-child", 2, "continuable", "worker"))
	value, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: "catalog-parent"})
	if err != nil {
		t.Fatal(err)
	}
	sequenced, ok := value.(SessionProjectionsSequenced)
	if !ok || sequenced.Kind != "sequenced" {
		t.Fatalf("projections = %#v", value)
	}
	catalogValue, _ := sequenced.Values.Get(subagent.CatalogProjectionKey)
	entries, _ := catalogValue.([]subagent.CatalogEntry)
	if len(entries) != 1 || entries[0].ID != "catalog-child" || entries[0].Mode != subagent.CatalogContinuable ||
		entries[0].Label != "worker" {
		t.Fatalf("catalog = %#v", catalogValue)
	}
	if _, live := f.host.sessions.Get("catalog-parent"); live {
		t.Fatal("the cold read published the Session")
	}
	if _, live := f.host.agents.Get("catalog-parent"); live {
		t.Fatal("the cold read resumed an Agent")
	}
}

// TestSubagentCatalogDefersMigrationByDiskStatus ports "uses disk migration
// status instead of the normalized header version to defer a cold catalog
// read": a v3 generation reports migration-required without reading its body.
func TestSubagentCatalogDefersMigrationByDiskStatus(t *testing.T) {
	f := newCatalogFixture(t, true)
	f.storeParent(t, "catalog-parent", 3, catalogEvent("catalog-child", 2, "continuable", "worker"))
	value, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: "catalog-parent"})
	if err != nil {
		t.Fatal(err)
	}
	migration, ok := value.(SessionProjectionsMigration)
	if !ok || migration.Kind != "migration-required" || migration.Values.Len() != 0 {
		t.Fatalf("projections = %#v, want migration-required with no values", value)
	}
	if _, live := f.host.sessions.Get("catalog-parent"); live {
		t.Fatal("the deferred read published the Session")
	}
	if _, live := f.host.agents.Get("catalog-parent"); live {
		t.Fatal("the deferred read resumed an Agent")
	}
}

// TestSubagentCatalogServesLiveRegistryState ports "serves a live parent from
// its maintained registry state without folding its log": the live cut carries
// the catalog fact the store already maintains.
func TestSubagentCatalogServesLiveRegistryState(t *testing.T) {
	f := newCatalogFixture(t, false)
	parent := f.host.createSession(t, "catalog-parent", &session.SessionHeaderMeta{CreatedAt: sc2Int64Ptr(7), Cwd: "/workspace"})
	if _, err := parent.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Append(
		"subagent/catalog", catalogEvent("catalog-child", 8, "one-shot", "live worker"), nil); err != nil {
		t.Fatal(err)
	}
	value, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: "catalog-parent"})
	if err != nil {
		t.Fatal(err)
	}
	sequenced, ok := value.(SessionProjectionsSequenced)
	if !ok {
		t.Fatalf("projections = %#v", value)
	}
	catalogValue, _ := sequenced.Values.Get(subagent.CatalogProjectionKey)
	entries, _ := catalogValue.([]subagent.CatalogEntry)
	if len(entries) != 1 || entries[0].ID != "catalog-child" || entries[0].Mode != subagent.CatalogOneShot ||
		entries[0].Label != "live worker" {
		t.Fatalf("catalog = %#v", catalogValue)
	}
}

// TestSubagentCatalogReportsAgentAvailability ports "reports Agent availability
// through Session summaries independently of projections": registration and
// disposal each republish the summary, and the catalog read is unaffected.
func TestSubagentCatalogReportsAgentAvailability(t *testing.T) {
	f := newCatalogFixture(t, false)
	parent := f.host.createSession(t, "catalog-parent", &session.SessionHeaderMeta{CreatedAt: sc2Int64Ptr(1), Cwd: "/workspace"})
	if _, err := parent.Append("subagent/catalog", catalogEvent("catalog-child", 8, "one-shot", ""), nil); err != nil {
		t.Fatal(err)
	}
	var availabilities []bool
	disposeListener, err := f.host.root.On(EventAPISessionAdded, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 {
			return cordis.EventResult{}
		}
		if summary, ok := args[0].(SessionSummary); ok {
			availabilities = append(availabilities, summary.AgentAvailable)
		}
		return cordis.EventResult{}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer disposeListener.Dispose()

	detach := f.registerAgent(t, parent)
	if len(availabilities) != 1 || !availabilities[0] {
		t.Fatalf("availability after registration = %v, want [true]", availabilities)
	}
	listed, err := f.host.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := sc2FindSummary(listed.Items, "catalog-parent"); !ok || !row.AgentAvailable {
		t.Fatalf("listed summary = %#v", row)
	}
	detach()
	if len(availabilities) != 2 || availabilities[1] {
		t.Fatalf("availability after disposal = %v, want [true false]", availabilities)
	}
	listed, err = f.host.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := sc2FindSummary(listed.Items, "catalog-parent"); !ok || row.AgentAvailable {
		t.Fatalf("listed summary = %#v", row)
	}
	value, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: "catalog-parent"})
	if err != nil {
		t.Fatal(err)
	}
	sequenced, ok := value.(SessionProjectionsSequenced)
	if !ok || sequenced.AsOfSeq != 0 {
		t.Fatalf("projections = %#v, want sequenced at seq 0", value)
	}
	catalogValue, _ := sequenced.Values.Get(subagent.CatalogProjectionKey)
	entries, _ := catalogValue.([]subagent.CatalogEntry)
	if len(entries) != 1 || entries[0].ID != "catalog-child" || entries[0].CreatedAt != 8 ||
		entries[0].Mode != subagent.CatalogOneShot {
		t.Fatalf("catalog = %#v", catalogValue)
	}
}

// sc2ChangeOf reads one key out of a projection frame's change list.
func sc2ChangeOf(changes []SessionProjectionUpdateChange, key sp.ProjectionKey) (any, bool) {
	for _, change := range changes {
		if change.Key == key {
			return change.Val, true
		}
	}
	return nil, false
}

// sc2FindSummary locates one listing row.
func sc2FindSummary(items []SessionSummary, id session.SessionID) (SessionSummary, bool) {
	for _, item := range items {
		if item.SessionID == id {
			return item, true
		}
	}
	return SessionSummary{}, false
}

// TestSubagentCatalogDoesNotRepublishDetachedSession ports "does not republish
// a Session when its Agent outlives the Session registration": detaching the
// Session's store registration is what gates the availability republication.
func TestSubagentCatalogDoesNotRepublishDetachedSession(t *testing.T) {
	f := newCatalogFixture(t, false)
	prepared, err := f.host.sessions.Prepare("detached", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: "/workspace"},
	})
	if err != nil {
		t.Fatal(err)
	}
	detachSession, err := f.host.sessions.Enter(prepared)
	if err != nil {
		t.Fatal(err)
	}
	detachAgent := f.registerAgent(t, prepared)
	added := 0
	disposeListener, err := f.host.root.On(EventAPISessionAdded, func([]cordis.Value) cordis.EventResult {
		added++
		return cordis.EventResult{}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer disposeListener.Dispose()
	detachSession()
	detachAgent()
	if added != 0 {
		t.Fatalf("api-session/added fired %d times, want 0", added)
	}
}

// TestSubagentCatalogReadsWithoutCatalogUnit ports "reads registered
// projections without a subagent provider or catalog key": a composition
// without the catalog unit serves exactly the registry's own snapshot.
func TestSubagentCatalogReadsWithoutCatalogUnit(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "catalog-parent", &session.SessionHeaderMeta{Cwd: "/workspace"})
	expected, err := h.projections.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := expected.Values[subagent.CatalogProjectionKey]; found {
		t.Fatal("the fixture registered a subagent catalog unit")
	}
	value, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: "catalog-parent"})
	if err != nil {
		t.Fatal(err)
	}
	sequenced, ok := value.(SessionProjectionsSequenced)
	if !ok || sequenced.AsOfSeq != expected.AsOfSeq || sequenced.Values.Len() != len(expected.Values) {
		t.Fatalf("projections = %#v, want %#v", value, expected)
	}
	if _, live := h.agents.Get("catalog-parent"); live {
		t.Fatal("the read resumed an Agent")
	}
}

// TestSubagentCatalogValidatesParentIdentity ports "validates the parent id and
// keeps not-found distinct from cancellation".
func TestSubagentCatalogValidatesParentIdentity(t *testing.T) {
	f := newCatalogFixture(t, true)
	f.storeParent(t, "catalog-parent", session.SessionFormatVersion, catalogEvent("catalog-child", 2, "continuable", "worker"))
	if _, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: ""}); err == nil ||
		gateway.RemoteErrorOf(err) == nil || gateway.RemoteErrorOf(err).Code != "gateway/bad-request" {
		t.Fatalf("empty identity error = %v, want gateway/bad-request", err)
	}
	value, err := f.host.controller.Projections(nil, SessionProjectionsRequest{SessionID: "missing"})
	if err != nil || value != nil {
		t.Fatalf("missing Session = %#v, %v; want nil, nil", value, err)
	}
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = f.host.controller.Projections(&gateway.Invocation{Signal: signal},
		SessionProjectionsRequest{SessionID: "catalog-parent"})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "gateway/cancelled" {
		t.Fatalf("cancelled read error = %v, want gateway/cancelled", err)
	}
}

// TestSubagentCatalogReportsALiveSnapshotFailure ports "reports a live
// snapshot failure without falling back to stored metadata": a throwing
// projection unit fails the read with the Gateway internal code and keeps the
// thrown cause, and the stored-metadata branch is never consulted.
func TestSubagentCatalogReportsALiveSnapshotFailure(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHostConfigured(t, Options{}, defaultSelection, testImageLimits, nil, store)
	failure := errors.New("projection snapshot failed")
	if _, err := sp.Register(h.root, sp.ProjectionDefinition[struct{}]{
		Key:         "hostile",
		StateSchema: func(json.RawMessage) (struct{}, error) { return struct{}{}, nil },
		Init:        func(session.SessionHeader, session.SessionLogOffset) struct{} { return struct{}{} },
		Apply:       func(state struct{}, _ session.SessionEvent) struct{} { return state },
		Wire: &sp.Wire[struct{}]{View: func(_ struct{}) any {
			panic(failure)
		}},
	}); err != nil {
		t.Fatal(err)
	}
	parent := h.createSession(t, "catalog-live-failure", &session.SessionHeaderMeta{Cwd: "/workspace"})
	_, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: parent.ID()})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" {
		t.Fatalf("error = %v, want gateway/internal", err)
	}
	if !errors.Is(remote.Cause, failure) {
		t.Fatalf("cause = %v, want the thrown projection failure", remote.Cause)
	}
	if listed, statNs, opens, _, _ := store.calls(); listed != 0 || statNs != 0 || opens != 0 {
		t.Fatalf("stored metadata was consulted: list %d stat %d open %d", listed, statNs, opens)
	}
}
