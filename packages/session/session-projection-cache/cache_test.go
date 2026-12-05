// Port of DSH packages/session/session-projection-cache/tests/{cache,
// fixtures}.spec.ts (selected cases; see PARITY.md).

package sessionprojectioncache

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
)

type titleData struct {
	Title string `json:"title"`
}

// titleUnit mirrors the shipped title unit's storage face.
var titleUnit = sp.ProjectionDefinition[*string]{
	Key:  "title",
	Init: func(session.SessionHeader, session.SessionLogOffset) *string { return nil },
	Apply: func(state *string, event session.SessionEvent) *string {
		if event.Type != "fixtures-test/set-title" {
			return state
		}
		data, err := session.DecodeData[titleData](event)
		if err != nil {
			return state
		}
		return &data.Title
	},
	Wire:         &sp.Wire[*string]{View: func(state *string) any { return state }},
	StateVersion: 1,
}

var countUnit = sp.ProjectionDefinition[int]{
	Key:          "count",
	Init:         func(session.SessionHeader, session.SessionLogOffset) int { return 0 },
	Apply:        func(state int, _ session.SessionEvent) int { return state + 1 },
	StateVersion: 1,
}

type h struct {
	t     *testing.T
	root  string
	ctx   cordis.Context
	cache *SessionProjectionCache
	store *session.SessionStore
	reg   *sp.SessionProjectionRegistry
	fiber *cordis.Fiber
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func harness(t *testing.T, root string, config map[string]any) *h {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	must := func(_ *cordis.Fiber, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(ctx.Plugin(storage.Plugin{}, nil))
	must(ctx.Plugin(storagejson.Plugin{}, map[string]any{"root": root}))
	must(ctx.Plugin(storagedomain.Plugin{}, map[string]any{"backend": "json"}))
	must(ctx.Plugin(session.Plugin{}, nil))
	must(ctx.Plugin(sp.Plugin{}, nil))
	if _, err := sp.Register(ctx, titleUnit); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Register(ctx, countUnit); err != nil {
		t.Fatal(err)
	}
	if config == nil {
		config = map[string]any{"writeEveryEvents": 200, "writeIntervalMs": 60000}
	}
	fiber, err := ctx.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, ok := ctx.Get(Key); return ok })
	cache, _ := ctx.Get(Key)
	store, _ := ctx.Get(session.Key)
	reg, _ := ctx.Get(sp.Key)
	return &h{t: t, root: root, ctx: ctx, cache: cache, store: store, reg: reg, fiber: fiber}
}

func (h *h) docPath(id string) string {
	return filepath.Join(h.root, "session_projcache", "sessions", id+".json")
}

type fixtureDoc struct {
	Version int              `json:"version"`
	Record  CheckpointRecord `json:"record"`
}

func (h *h) readDoc(id string) (fixtureDoc, bool) {
	data, err := os.ReadFile(h.docPath(id))
	if err != nil {
		return fixtureDoc{}, false
	}
	var doc fixtureDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		h.t.Fatal(err)
	}
	return doc, true
}

func setTitle(t *testing.T, s *session.Session, title string) {
	t.Helper()
	if _, err := s.Append("fixtures-test/set-title", titleData{Title: title}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMandatoryWritePointsAndListing(t *testing.T) {
	h := harness(t, t.TempDir(), nil)
	s, err := h.store.Create(h.ctx, "live", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Creation writes the seed-derived cut.
	waitFor(t, func() bool { _, ok := h.readDoc("live"); return ok })
	setTitle(t, s, "Hello")
	if _, err := s.Append(session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}}, nil); err != nil {
		t.Fatal(err)
	}
	// `KvTable.Put` commits durably before it refreshes the in-memory read face,
	// so a file-based wait can end while CachedSnapshot still serves the
	// create-time record. Wait on the read path under test instead.
	var snapshot sp.ProjectionSnapshot
	waitFor(t, func() bool {
		cached, ok, err := h.cache.CachedSnapshot(s.Header(), nil)
		if err != nil || !ok || cached.AsOfSeq != 1 {
			return false
		}
		snapshot = cached
		return true
	})
	doc, _ := h.readDoc("live")
	if doc.Version != 7 || string(doc.Record.Rows["title"].Val) != `"Hello"` || *doc.Record.Identity.FormatVersion != session.SessionFormatVersion {
		t.Fatalf("%+v", doc)
	}
	if *snapshot.Values["title"].(*string) != "Hello" || snapshot.AsOfSeq != 1 {
		t.Fatalf("%+v", snapshot)
	}
	// A different lifecycle under the same id is never served.
	other := s.Header()
	other.CreatedAt++
	if _, ok, _ := h.cache.CachedSnapshot(other, nil); ok {
		t.Fatal("unrelated lifecycle served")
	}
}

func TestCountThresholdWrites(t *testing.T) {
	h := harness(t, t.TempDir(), map[string]any{"writeEveryEvents": 2, "writeIntervalMs": 60000})
	s, _ := h.store.Create(h.ctx, "counted", nil)
	setTitle(t, s, "a")
	setTitle(t, s, "b")
	waitFor(t, func() bool {
		doc, ok := h.readDoc("counted")
		return ok && string(doc.Record.Rows["title"].Val) == `"b"`
	})
}

func TestColdSnapshotSeedsAndWritesBack(t *testing.T) {
	h := harness(t, t.TempDir(), nil)
	header := session.BuildSessionHeader("cold", nil)
	header.CreatedAt = 42
	value := func(js string) session.SessionEvent {
		var event session.SessionEvent
		if err := json.Unmarshal([]byte(js), &event); err != nil {
			t.Fatal(err)
		}
		return event
	}
	events := []session.SessionEvent{
		value(`{"type":"fixtures-test/set-title","seq":0,"time":0,"data":{"title":"Cold"}}`),
		value(`{"type":"turn/start","seq":1,"time":0,"data":{"turn":1}}`),
	}
	snapshot, err := h.cache.ColdSnapshot(header, 0, events)
	if err != nil {
		t.Fatal(err)
	}
	if *snapshot.Values["title"].(*string) != "Cold" || snapshot.AsOfSeq != 1 {
		t.Fatalf("%+v", snapshot)
	}
	waitFor(t, func() bool { _, ok := h.readDoc("cold"); return ok })
	doc, _ := h.readDoc("cold")
	if string(doc.Record.Rows["count"].Val) != "2" || doc.Record.Rows["count"].Seq != 1 {
		t.Fatalf("%+v", doc.Record.Rows)
	}
	if _, err := h.cache.ColdSnapshot(session.SessionHeader{ID: "x"}, 3, nil); err == nil || !strings.Contains(err.Error(), "inherited event count must be 0") {
		t.Fatal(err)
	}
}

func placeDoc(t *testing.T, root, id, fixture string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "session_projcache", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPublishedV5DocumentIsOnlyATitleHint(t *testing.T) {
	root := t.TempDir()
	placeDoc(t, root, "v5", "v5-session-doc.json")
	h := harness(t, root, nil)
	header := session.BuildSessionHeader("v5", &session.SessionHeaderMeta{Cwd: "/tmp"})
	header.CreatedAt = 1788286864454
	header.Cwd = "/tmp"
	if _, ok, _ := h.cache.CachedSnapshot(header, nil); ok {
		t.Fatal("format-less predecessor served as current")
	}
	title, ok, err := h.cache.CachedPredecessorTitle(header)
	if err != nil || !ok || *title.Values["title"].(*string) != "验收标题-rc2" || title.AsOfSeq != 71 {
		t.Fatalf("%+v %v %v", title, ok, err)
	}
}

func TestOpaqueV7DocumentRoundTrips(t *testing.T) {
	root := t.TempDir()
	placeDoc(t, root, "opaque", "v7-opaque-session-doc.json")
	h := harness(t, root, nil)
	value, ok, err := h.cache.table.Get("opaque")
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	record := value.(CheckpointRecord)
	original, _ := os.ReadFile(filepath.Join("testdata", "v7-opaque-session-doc.json"))
	var archived struct {
		Record struct {
			Rows map[string]struct {
				Val json.RawMessage `json:"val"`
			} `json:"rows"`
		} `json:"record"`
	}
	_ = json.Unmarshal(original, &archived)
	if !jsonEqual(t, record.Rows["opaque-values"].Val, archived.Record.Rows["opaque-values"].Val) {
		t.Fatal("opaque state not preserved")
	}
	if err := h.cache.table.Put("opaque", record); err != nil {
		t.Fatal(err)
	}
	doc, _ := h.readDoc("opaque")
	if !jsonEqual(t, doc.Record.Rows["opaque-values"].Val, archived.Record.Rows["opaque-values"].Val) {
		t.Fatal("rewrite lost opaque keys")
	}
}

func jsonEqual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}

func TestHydratePreparedFallsBackOnBadRows(t *testing.T) {
	h := harness(t, t.TempDir(), nil)
	header := session.BuildSessionHeader("prepared", nil)
	identity, _ := identityOf(header, 0)
	if err := h.cache.put("prepared", identity, sp.ProjectionCheckpoint{"count": {Ver: 1, Seq: 0, Val: json.RawMessage(`"bad"`)}}); err != nil {
		t.Fatal(err)
	}
	s, err := h.store.PrepareRestored("prepared", session.RestoredSessionOptions{Meta: header})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.cache.HydratePrepared(s, nil); err != nil {
		t.Fatal(err)
	}
}

// TestRowsKeepRegistrationOrderOnDisk pins the written document byte for
// byte: DSH builds `rows` by iterating registrations, so `title` (registered
// first) precedes `count` even though it sorts after it.
func TestRowsKeepRegistrationOrderOnDisk(t *testing.T) {
	h := harness(t, t.TempDir(), nil)
	s, err := h.store.Create(h.ctx, "ordered", nil)
	if err != nil {
		t.Fatal(err)
	}
	setTitle(t, s, "Hello")
	if err := h.cache.Write(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(h.docPath("ordered"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "v7-row-order-session-doc.json"))
	if err != nil {
		t.Fatal(err)
	}
	want = bytes.ReplaceAll(want, []byte(`"createdAt": 0`), []byte(`"createdAt": `+strconv.FormatInt(s.Header().CreatedAt, 10)))
	if !bytes.Equal(got, want) {
		t.Fatalf("on-disk document differs\ngot:\n%s\nwant:\n%s", got, want)
	}
	// Decoding and rewriting the record keeps the document's own order.
	value, ok, err := h.cache.table.Get("ordered")
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if err := h.cache.table.Put("ordered", value); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(h.docPath("ordered"))
	if !bytes.Equal(again, want) {
		t.Fatalf("rewrite changed row order\n%s", again)
	}
}
