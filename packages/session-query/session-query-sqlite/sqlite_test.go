// Port of DSH packages/session-query/session-query-sqlite/tests/sqlite.spec.ts
// (selected cases; see PARITY.md for the skipped list).

package sessionquerysqlite

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// ---- fake persistence (DSH TestPersistence) ----

type stored struct {
	header   session.SessionHeader
	events   []session.SessionEvent
	revision int
}

type testPersistence struct {
	mu      sync.Mutex
	entries map[session.SessionID]*stored
	order   []session.SessionID
	next    int
	reads   map[session.SessionID]int

	readSignals []context.Context
	listSignals []context.Context
	listCalls   int

	failure     error
	readFailure error
	onList      func()
	// listGate blocks every List until closed (nil = no gate).
	listGate <-chan struct{}
	// listStarted is closed once per List that is about to wait on the gate.
	listStarted func()
	// listHook runs after the snapshots are materialized (DSH listEffect).
	listHook func(context.Context) error
	// readHook runs before a read result is returned (DSH readEffect).
	readHook func(context.Context) error
	// readsByID counts reads per session.
	override func() []persistence.SessionPersistenceSnapshot
}

func newTestPersistence() *testPersistence {
	return &testPersistence{entries: map[session.SessionID]*stored{}, reads: map[session.SessionID]int{}}
}

func (p *testPersistence) set(h session.SessionHeader, events []session.SessionEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.entries[h.ID]; !ok {
		p.order = append(p.order, h.ID)
	}
	p.next++
	p.entries[h.ID] = &stored{header: h, events: events, revision: p.next}
}

func (p *testPersistence) remove(id session.SessionID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.entries, id)
}

func (p *testPersistence) readCount(id session.SessionID) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads[id]
}

func (p *testPersistence) snapshot(s *stored) persistence.SessionPersistenceSnapshot {
	return persistence.SessionPersistenceSnapshot{Header: s.header, FormatStatus: persistence.FormatCurrent, Revision: persistence.SessionPersistenceRevision(fmt.Sprintf("test:%d", s.revision))}
}

func (p *testPersistence) Create(context.Context, session.SessionHeader, *persistence.SessionPersistenceCreateOptions) (persistence.SessionHandle, error) {
	return nil, errors.New("unsupported")
}
func (p *testPersistence) Flush(context.Context) error { return nil }
func (p *testPersistence) Open(_ context.Context, id session.SessionID, _ persistence.SessionAccess) (persistence.SessionHandle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.entries[id]
	if !ok {
		return nil, &persistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return &testHandle{p: p, s: s}, nil
}
func (p *testPersistence) Stat(_ context.Context, id session.SessionID) (*persistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.entries[id]
	if !ok {
		return nil, nil
	}
	snapshot := p.snapshot(s)
	return &snapshot, nil
}
func (p *testPersistence) List(c context.Context) ([]persistence.SessionPersistenceSnapshot, error) {
	if p.onList != nil {
		p.onList()
	}
	p.mu.Lock()
	p.listCalls++
	p.listSignals = append(p.listSignals, c)
	gate, started, hook := p.listGate, p.listStarted, p.listHook
	failure, override := p.failure, p.override
	var out []persistence.SessionPersistenceSnapshot
	if override != nil {
		out = override()
	} else {
		out = []persistence.SessionPersistenceSnapshot{}
		for _, id := range p.order {
			if s, ok := p.entries[id]; ok {
				out = append(out, p.snapshot(s))
			}
		}
	}
	p.mu.Unlock()
	if started != nil {
		started()
	}
	if gate != nil {
		<-gate
	}
	if err := c.Err(); err != nil {
		return nil, context.Cause(c)
	}
	if failure != nil {
		return nil, failure
	}
	if hook != nil {
		if err := hook(c); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type testHandle struct {
	p *testPersistence
	s *stored
}

func (h *testHandle) ID() session.SessionID                         { return h.s.header.ID }
func (h *testHandle) Header() session.SessionHeader                 { return h.s.header }
func (h *testHandle) InheritedEventCount() session.SessionLogOffset { return 0 }
func (h *testHandle) Access() persistence.SessionAccess             { return persistence.AccessRead }
func (h *testHandle) Read(c context.Context, _ int, _ int) (persistence.SessionHandleReadResult, error) {
	h.p.mu.Lock()
	h.p.reads[h.s.header.ID]++
	h.p.readSignals = append(h.p.readSignals, c)
	hook := h.p.readHook
	failure := h.p.failure
	if h.p.readFailure != nil {
		failure = h.p.readFailure
	}
	h.p.mu.Unlock()
	if hook != nil {
		if err := hook(c); err != nil {
			return persistence.SessionHandleReadResult{}, err
		}
	}
	if failure != nil {
		return persistence.SessionHandleReadResult{}, failure
	}
	return persistence.SessionHandleReadResult{EventState: session.SeedDetached, Events: append([]session.SessionEvent{}, h.s.events...)}, nil
}
func (h *testHandle) Append(context.Context, []session.SessionEvent) error {
	return errors.New("read-only")
}
func (h *testHandle) Flush(context.Context) error { return nil }
func (h *testHandle) Close() error                { return nil }

// ---- fixtures ----

func header(id string, createdAt int64) session.SessionHeader {
	h := persistencetest.Meta(id, "/work")
	h.CreatedAt = createdAt
	return h
}

func messageEvents(t testing.TB, texts ...string) []session.SessionEvent {
	t.Helper()
	lines := make([]string, len(texts))
	for i, text := range texts {
		lines[i] = fmt.Sprintf(`{"type":"user/message","seq":%d,"time":%d,"data":{"id":"u%d","role":"user","content":[{"type":"text","text":%q}],"source":{"kind":"user"}},"surfaceOp":"append"}`, i, 10+i, i, text)
	}
	return persistencetest.Events(t, lines...)
}

type env struct {
	root   cordis.Context
	store  *session.SessionStore
	plugin *Plugin
	fiber  *cordis.Fiber
}

func newEnv(t *testing.T, config map[string]any) (*env, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(sp.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{root: root, plugin: &Plugin{}}
	e.store, _ = root.Get(session.Key)
	fiber, err := root.Plugin(e.plugin, config)
	e.fiber = fiber
	if err == nil && fiber != nil {
		err = fiber.Error()
	}
	return e, err
}

func mustEnv(t *testing.T, config map[string]any) *env {
	t.Helper()
	e, err := newEnv(t, config)
	if err != nil {
		t.Fatal(err)
	}
	if e.plugin.Engine == nil {
		t.Fatal("engine not mounted")
	}
	return e
}

func (e *env) engine() *SqliteSessionQueryEngine { return e.plugin.Engine }

func (e *env) live(t *testing.T, id string, createdAt int64, events []session.SessionEvent) *session.Session {
	t.Helper()
	s, err := e.store.Create(e.root, session.SessionID(id), &session.CreateSessionOptions{Seed: events, Meta: &session.SessionHeaderMeta{Cwd: "/work", CreatedAt: &createdAt}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *env) mount(t *testing.T, p *testPersistence) *cordis.Disposer {
	t.Helper()
	d, err := e.root.Provide(persistence.Key, persistence.SessionPersistence(p))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func ids(page sq.SessionSearchPage[sq.SessionSearchHit]) []string {
	out := []string{}
	for _, item := range page.Items {
		out = append(out, string(item.Header.ID))
	}
	return out
}

func searchIDs(t *testing.T, e *env, query string) []string {
	t.Helper()
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: query})
	if err != nil {
		t.Fatal(err)
	}
	return ids(page)
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func memory(extra ...any) map[string]any {
	config := map[string]any{"path": ":memory:"}
	for i := 0; i < len(extra); i += 2 {
		config[extra[i].(string)] = extra[i+1]
	}
	return config
}

// ---- SQLite session search ----

func TestConfigDefaultsAndValidation(t *testing.T) {
	e := mustEnv(t, memory())
	c := e.engine().Config
	if c.OpenAt != OpenAtStartup || c.JournalMode != "wal" || c.DefaultLimit != 20 || c.MaxLimit != 100 || c.SnippetChars != 240 || c.ReadWindowMax != 50 || c.PersistedReadConcurrency != 4 || c.PreparedSessionCacheSize != 5 {
		t.Fatalf("%+v", c)
	}
	for _, config := range []map[string]any{
		{"openAt": "later", "path": ":memory:"},
		{"persistedReadConcurrency": 0, "path": ":memory:"},
		{},
	} {
		if _, err := newEnv(t, config); err == nil {
			t.Fatalf("accepted %v", config)
		}
	}
	_, err := NewSqliteSessionQueryEngine(e.root, Config{Path: ":memory:", DefaultLimit: ptr(5), MaxLimit: ptr(4)})
	mustCode(t, err, sq.CodeInvalidConfig)
	_, err = NewSqliteSessionQueryEngine(e.root, Config{Path: "  "})
	mustCode(t, err, sq.CodeInvalidConfig)
}

func TestFirstSearchModeDoesNotOpenUntilSearch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unopened.db")
	e := mustEnv(t, map[string]any{"path": path, "openAt": "first-search"})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("database opened at mount", err)
	}
	if got := searchIDs(t, e, "first"); len(got) != 0 {
		t.Fatal(got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := e.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestFirstSearchModeDisposesWithoutOpening(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unopened.db")
	e := mustEnv(t, map[string]any{"path": path, "openAt": "first-search"})
	if err := e.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("database opened", err)
	}
}

func TestNeverModeRefusesSearchButReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "never-mode.db")
	e := mustEnv(t, map[string]any{"path": path, "openAt": "never"})
	parent := e.live(t, "never-parent", 10, messageEvents(t, "never opened needle"))
	child, err := e.store.Create(e.root, "never-child", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{ParentSession: parent.ID(), CreatedAt: ptr(int64(20))}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeSearchDisabled)
	_, err = e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: parent.ID(), Query: "needle"})
	mustCode(t, err, sq.CodeSearchDisabled)
	records, err := e.engine().ListSessions(context.Background())
	if err != nil || len(records) != 2 {
		t.Fatal(records, err)
	}
	lineage, err := e.engine().TraceSession(context.Background(), parent.ID())
	if err != nil || !lineage.Complete || len(lineage.Descendants) != 1 || lineage.Descendants[0].Session.Header.ID != child.ID() {
		t.Fatal(lineage, err)
	}
	_ = e.fiber.Dispose()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("never mode touched the filesystem")
	}
}

func TestSearchesTwoCharacterTokensInLiveSessions(t *testing.T) {
	e := mustEnv(t, memory("snippetChars", 20))
	s := e.live(t, "live", 10, messageEvents(t, "inherited context", "An AI helper"))
	page, err := e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: s.ID(), Query: "AI"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Session.ID != s.ID() || page.Session.CreatedAt != 10 || len(page.Items) != 1 || page.Items[0].Seq != 1 || page.Items[0].Snippet != "An AI helper" {
		t.Fatalf("%+v", page)
	}
	sessions, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "AI"})
	if err != nil || len(sessions.Items) != 1 || !sessions.Items[0].Live || sessions.Items[0].Persisted || sessions.Items[0].Header.ID != s.ID() {
		t.Fatalf("%+v %v", sessions, err)
	}
}

func TestPhraseTokensStableTiesAndSnippets(t *testing.T) {
	e := mustEnv(t, memory("defaultLimit", 10, "maxLimit", 10, "snippetChars", 5))
	for _, c := range [][2]string{
		{"a", "😀😀 alpha beta BRAID 😀😀"}, {"b", "alpha beta"}, {"c", "alpha middle beta"}, {"d", "alpha beta"},
		{"operator", "needle OR absent"}, {"only", "needle only"}, {"quote", `say "needle" exactly`},
	} {
		e.live(t, c[0], 1, messageEvents(t, c[1]))
	}
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "alpha beta"})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, ids(page), []string{"b", "d", "a"})
	for _, item := range page.Items {
		if len([]rune(item.BestMatch.Snippet)) > 5 {
			t.Fatal(item.BestMatch.Snippet)
		}
	}
	eq(t, searchIDs(t, e, "AI"), []string{})
	eq(t, searchIDs(t, e, "needle OR absent"), []string{"operator"})
	eq(t, searchIDs(t, e, `say "needle"`), []string{"quote"})
	eq(t, searchIDs(t, e, "*"), []string{})
}

func TestRanksLiveAndPersistedTogether(t *testing.T) {
	p := newTestPersistence()
	p.set(header("z-persisted", 1), messageEvents(t, "needle needle"))
	for i := range 12 {
		p.set(header(fmt.Sprintf("filler-%d", i), 1), messageEvents(t, "needle"))
	}
	e := mustEnv(t, memory())
	e.mount(t, p)
	e.live(t, "a-live", 1, messageEvents(t, "needle needle"))
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle", SessionFilters: []sq.SessionResultFilter{{Kind: "id", Values: strs("a-live", "z-persisted")}}})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, ids(page), []string{"a-live", "z-persisted"})
	if !page.Items[1].Persisted || page.Items[1].Live {
		t.Fatalf("%+v", page.Items[1])
	}
}

func TestSnippetsAcrossDiacritics(t *testing.T) {
	e := mustEnv(t, memory("snippetChars", 14))
	s := e.live(t, "snippet", 1, messageEvents(t, "long long long—café,\nnext value"))
	page, err := e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: s.ID(), Query: "CAFE"})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	snippet := page.Items[0].Snippet
	if !containsAll(snippet, "café", "—") || containsAll(snippet, "\n") || len([]rune(snippet)) > 14 {
		t.Fatalf("%q", snippet)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, part := range parts {
		if !contains(s, part) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool { return len(sub) == 0 || indexOf(s, sub) >= 0 }

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func replaceCursorOffset(t *testing.T, cursor sq.SessionSearchCursor, offset float64) sq.SessionSearchCursor {
	raw, err := base64.RawURLEncoding.DecodeString(string(cursor))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	payload["offset"] = offset
	encoded, _ := json.Marshal(payload)
	return sq.SessionSearchCursor(base64.RawURLEncoding.EncodeToString(encoded))
}

func TestCursorsBindToRequestsAndGenerations(t *testing.T) {
	e := mustEnv(t, memory("defaultLimit", 1, "maxLimit", 5))
	bg := context.Background()
	target := e.live(t, "target", 1, messageEvents(t, "needle one", "needle two", "needle three"))
	e.live(t, "other", 1, messageEvents(t, "needle other"))
	one := ptr(1)
	eventPage, err := e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: target.ID(), Query: "needle", Limit: one})
	if err != nil {
		t.Fatal(err)
	}
	sessionPage, err := e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", Limit: one})
	if err != nil || eventPage.NextCursor == "" || sessionPage.NextCursor == "" {
		t.Fatal("expected cursors", err)
	}
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: target.ID(), Query: "needle", Limit: one, Cursor: replaceCursorOffset(t, eventPage.NextCursor, 1e100)})
	mustCode(t, err, sq.CodeInvalidCursor)

	seen := map[session.SessionSeq]bool{eventPage.Items[0].Seq: true}
	for cursor := eventPage.NextCursor; cursor != ""; {
		next, err := e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: target.ID(), Query: "needle", Limit: one, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range next.Items {
			seen[item.Seq] = true
		}
		cursor = next.NextCursor
	}
	if len(seen) != 3 {
		t.Fatal(seen)
	}
	sessions := map[string]bool{ids(sessionPage)[0]: true}
	for cursor := sessionPage.NextCursor; cursor != ""; {
		next, err := e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", Limit: one, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids(next) {
			sessions[id] = true
		}
		cursor = next.NextCursor
	}
	if len(sessions) != 2 {
		t.Fatal(sessions)
	}

	e.live(t, "unrelated", 20, messageEvents(t, "needle unrelated"))
	next, err := e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: target.ID(), Query: "needle", Limit: one, Cursor: eventPage.NextCursor})
	if err != nil || len(next.Items) != 1 || next.Items[0].SessionID != target.ID() {
		t.Fatal(next, err)
	}
	_, err = e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", Limit: one, Cursor: sessionPage.NextCursor})
	mustCode(t, err, sq.CodeStaleCursor)
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: target.ID(), Query: "different", Limit: one, Cursor: eventPage.NextCursor})
	mustCode(t, err, sq.CodeInvalidCursor)

	appended := messageEvents(t, "needle four")[0]
	if _, err := target.Append(appended.Type, appended.Data, &session.SurfaceIntent{SurfaceOp: *appended.SurfaceOp}); err != nil {
		t.Fatal(err)
	}
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: target.ID(), Query: "needle", Limit: one, Cursor: eventPage.NextCursor})
	mustCode(t, err, sq.CodeStaleCursor)
}

func TestTopologyChangeInvalidatesSessionCursors(t *testing.T) {
	e := mustEnv(t, memory("defaultLimit", 1, "maxLimit", 5))
	e.live(t, "first", 1, messageEvents(t, "needle first"))
	e.live(t, "second", 1, messageEvents(t, "needle second"))
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle", Limit: ptr(1)})
	if err != nil || page.NextCursor == "" {
		t.Fatal(page, err)
	}
	e.mount(t, newTestPersistence()).Dispose()
	_, err = e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle", Limit: ptr(1), Cursor: page.NextCursor})
	mustCode(t, err, sq.CodeStaleCursor)
}

func TestRejectsInvalidRequestsAndCursors(t *testing.T) {
	e := mustEnv(t, memory("defaultLimit", 2, "maxLimit", 3))
	s := e.live(t, "valid", 1, messageEvents(t, "needle"))
	bg := context.Background()
	_, err := e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: " "})
	mustCode(t, err, sq.CodeInvalidQuery)
	_, err = e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", Limit: ptr(4)})
	mustCode(t, err, sq.CodeInvalidLimit)
	_, err = e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", Cursor: "not-a-cursor"})
	mustCode(t, err, sq.CodeInvalidCursor)
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: "missing", Query: "needle"})
	mustCode(t, err, sq.CodeSessionNotFound)
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: s.ID(), Query: "needle", Filters: []sq.SessionEventMetadataFilter{{Kind: "text", Text: ptr("x")}}})
	mustCode(t, err, sq.CodeInvalidFilter)
}

func TestPredicateBoundaryAndBindingLimit(t *testing.T) {
	e := mustEnv(t, memory())
	s := e.live(t, "boundary", 1, messageEvents(t, "needle"))
	bg := context.Background()
	filters := make([]sq.SessionResultFilter, SqliteFts5OuterPredicateLimit)
	for i := range filters {
		filters[i] = sq.SessionResultFilter{Kind: "id", Values: strs("boundary")}
	}
	page, err := e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", SessionFilters: filters})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	_, err = e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", SessionFilters: append(filters, filters[0])})
	mustCode(t, err, sq.CodeInvalidFilter)
	eventFilters := make([]sq.SessionEventMetadataFilter, SqliteFts5OuterPredicateLimit-1)
	for i := range eventFilters {
		eventFilters[i] = sq.SessionEventMetadataFilter{Kind: "type", Values: []string{"user/message"}}
	}
	events, err := e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: s.ID(), Query: "needle", Filters: eventFilters})
	if err != nil || len(events.Items) != 1 {
		t.Fatal(events, err)
	}
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: s.ID(), Query: "needle", Filters: append(eventFilters, eventFilters[0])})
	mustCode(t, err, sq.CodeInvalidFilter)
	many := make([]*string, SqlitePortableVariableLimit)
	for i := range many {
		many[i] = ptr(fmt.Sprintf("id-%d", i))
	}
	_, err = e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle", SessionFilters: []sq.SessionResultFilter{{Kind: "id", Values: many}}})
	mustCode(t, err, sq.CodeInvalidFilter)
}

// ---- reconciliation and source lifecycle ----

func TestPersistenceMountShadowRevealAndUnmount(t *testing.T) {
	p := newTestPersistence()
	p.set(header("durable", 1), messageEvents(t, "needle durable"))
	p.set(header("shadowed", 1), messageEvents(t, "needle stale"))
	e := mustEnv(t, memory())
	eq(t, searchIDs(t, e, "needle"), []string{})
	unmount := e.mount(t, p)
	eq(t, searchIDs(t, e, "durable"), []string{"durable"})
	live := e.live(t, "shadowed", 1, messageEvents(t, "needle fresh"))
	_ = live
	eq(t, searchIDs(t, e, "stale"), []string{})
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "fresh"})
	if err != nil || len(page.Items) != 1 || !page.Items[0].Live || !page.Items[0].Persisted {
		t.Fatalf("%+v %v", page, err)
	}
	unmount.Dispose()
	eq(t, searchIDs(t, e, "durable"), []string{})
	page, err = e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "fresh"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Persisted {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestDoesNotLoadPersistedLogWhileLive(t *testing.T) {
	p := newTestPersistence()
	p.set(header("same", 1), messageEvents(t, "needle durable"))
	e := mustEnv(t, memory())
	e.live(t, "same", 1, messageEvents(t, "needle live"))
	e.mount(t, p)
	eq(t, searchIDs(t, e, "needle"), []string{"same"})
	if n := p.readCount("same"); n != 0 {
		t.Fatalf("read %d times", n)
	}
}

func TestReconcilesNewChangedDeletedAndReusesRevisions(t *testing.T) {
	p := newTestPersistence()
	p.set(header("a", 1), messageEvents(t, "needle alpha"))
	p.set(header("b", 1), messageEvents(t, "needle bravo"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	eq(t, searchIDs(t, e, "needle"), []string{"a", "b"})
	eq(t, searchIDs(t, e, "needle"), []string{"a", "b"})
	if p.readCount("a") != 1 || p.readCount("b") != 1 {
		t.Fatal("unchanged revisions were reread", p.reads)
	}
	p.set(header("b", 1), messageEvents(t, "needle gamma"))
	p.set(header("c", 1), messageEvents(t, "needle gamma"))
	p.remove("a")
	eq(t, searchIDs(t, e, "needle"), []string{"b", "c"})
	eq(t, searchIDs(t, e, "gamma"), []string{"b", "c"})
	eq(t, searchIDs(t, e, "bravo"), []string{})
	if p.readCount("a") != 1 || p.readCount("b") != 2 || p.readCount("c") != 1 {
		t.Fatal(p.reads)
	}
}

func TestFailsAfterOneRetryWhenSnapshotsKeepChanging(t *testing.T) {
	p := newTestPersistence()
	p.set(header("churn", 1), messageEvents(t, "needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	p.onList = func() { p.set(header("churn", 1), messageEvents(t, "needle")) }
	_, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodePersistenceFailed)
	p.onList = nil
	eq(t, searchIDs(t, e, "needle"), []string{"churn"})
}

func TestRejectsMalformedSnapshotsAndTypedFailures(t *testing.T) {
	p := newTestPersistence()
	e := mustEnv(t, memory())
	e.mount(t, p)
	p.override = func() []persistence.SessionPersistenceSnapshot {
		s := persistence.SessionPersistenceSnapshot{Header: header("dup", 1), Revision: "r"}
		return []persistence.SessionPersistenceSnapshot{s, s}
	}
	_, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodePersistenceFailed)
	p.override = nil
	p.failure = &persistence.SessionPersistenceCorruptionError{Message: "bad"}
	_, err = e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodePersistenceFailed)
	p.failure = nil
	eq(t, searchIDs(t, e, "needle"), []string{})
}

func TestRejectsHeaderConflictsBetweenSources(t *testing.T) {
	p := newTestPersistence()
	p.set(header("conflict", 99), messageEvents(t, "needle"))
	e := mustEnv(t, memory())
	e.live(t, "conflict", 1, messageEvents(t, "needle"))
	e.mount(t, p)
	_, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeSourceConflict)
}

func TestReopenDropsLiveOverlayAndKeepsPersistentBase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search.db")
	p := newTestPersistence()
	p.set(header("durable", 1), messageEvents(t, "needle durable"))
	first := mustEnv(t, map[string]any{"path": path})
	first.mount(t, p)
	first.live(t, "volatile", 1, messageEvents(t, "needle volatile"))
	eq(t, searchIDs(t, first, "needle"), []string{"durable", "volatile"})
	if err := first.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	second := mustEnv(t, map[string]any{"path": path})
	second.mount(t, p)
	eq(t, searchIDs(t, second, "needle"), []string{"durable"})
	if p.readCount("durable") != 1 {
		t.Fatal("persistent base was not reused", p.reads)
	}
}

// ---- schema and cancellation ----

func TestCreatesDatabaseOwnerOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	path := filepath.Join(dir, "search.db")
	e := mustEnv(t, map[string]any{"path": path})
	eq(t, searchIDs(t, e, "needle"), []string{})
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v", name, info.Mode().Perm())
		}
	}
}

func TestRefusesForeignTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foreign.db")
	db, err := openConn(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("CREATE TABLE foreign_data (x)"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()
	if _, err := newEnv(t, map[string]any{"path": path}); err == nil {
		t.Fatal("foreign database accepted")
	}
	e := mustEnv(t, map[string]any{"path": path, "openAt": "first-search"})
	_, err = e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeIndexFailed)
}

func TestCancellationAndClose(t *testing.T) {
	e := mustEnv(t, memory())
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.engine().SearchSessions(cancelled, sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeAborted)
	if err := e.engine().Close(); err != nil {
		t.Fatal(err)
	}
	_, err = e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeIndexFailed)
}

func TestConcurrentSearchesSerialize(t *testing.T) {
	e := mustEnv(t, memory("openAt", "first-search"))
	e.live(t, "s", 1, messageEvents(t, "needle"))
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
			if err == nil && len(page.Items) != 1 {
				err = fmt.Errorf("items %d", len(page.Items))
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}
