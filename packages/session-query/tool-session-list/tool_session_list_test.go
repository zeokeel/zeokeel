// Port of DSH packages/session-query/tool-session-list/tests/tool-session-list.spec.ts.
//
// The real storage / Workspace registry / projection cache / session query
// composition over a header-only persistence that refuses to open logs.

package toolsessionlist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// headerPersistence lists header-only snapshots and refuses every log access.
type headerPersistence struct {
	mu      sync.Mutex
	headers []session.SessionHeader
	opens   int
	lists   int
	onList  func()
}

func (p *headerPersistence) Create(context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("listing must not create a stored Session")
}

func (p *headerPersistence) Open(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	p.mu.Lock()
	p.opens++
	p.mu.Unlock()
	return nil, errors.New("listing must not open an event log")
}

func (p *headerPersistence) Flush(context.Context) error { return nil }

func (p *headerPersistence) Stat(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, errors.New("listing must not stat each Session")
}

func (p *headerPersistence) List(c context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	hook := p.onList
	p.mu.Unlock()
	if hook != nil {
		hook()
		return []sessionpersistence.SessionPersistenceSnapshot{}, nil
	}
	if c != nil && c.Err() != nil {
		return nil, context.Cause(c)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lists++
	out := []sessionpersistence.SessionPersistenceSnapshot{}
	for _, h := range p.headers {
		out = append(out, sessionpersistence.SessionPersistenceSnapshot{Header: h, Revision: sessionpersistence.SessionPersistenceRevision("rev-" + string(h.ID)), FormatStatus: sessionpersistence.FormatCurrent})
	}
	return out, nil
}

func (p *headerPersistence) counts() (opens, lists int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opens, p.lists
}

type nullBackend struct{}

func (nullBackend) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, errors.New("listing must not search Session contents")
}

func (nullBackend) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, errors.New("listing must not search event contents")
}

type pluginFunc func(ctx cordis.Context) error

func (pluginFunc) Name() string                                        { return "test-plugin" }
func (f pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return f(ctx) }

func header(id string, createdAt int64) session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: createdAt}
}

func withCwd(h session.SessionHeader, cwd string) session.SessionHeader { h.Cwd = cwd; return h }

func subagent(h session.SessionHeader, parent string) session.SessionHeader {
	h.Origin = session.OriginSubagent
	h.ParentSession = session.SessionID(parent)
	return h
}

func record(path string, title string, ids ...string) workspace.WorkspaceRecord {
	sessionIDs := []session.SessionID{}
	for _, id := range ids {
		sessionIDs = append(sessionIDs, session.SessionID(id))
	}
	return workspace.WorkspaceRecord{Path: path, Title: title, SessionIDs: sessionIDs, CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-02T00:00:00.000Z"}
}

// checkpoint is a projection-cache record matching meta's lifecycle.
func checkpoint(meta session.SessionHeader, title *string, lastPromptAt *int64) json.RawMessage {
	identity := map[string]any{"formatVersion": meta.Version, "createdAt": meta.CreatedAt, "isSeeded": false, "inheritedEventCount": 0}
	if meta.Cwd != "" {
		identity["cwd"] = meta.Cwd
	}
	raw, _ := json.Marshal(map[string]any{
		"identity": identity,
		"rows": map[string]any{
			"title":               map[string]any{"ver": 1, "seq": -1, "val": title},
			"sessionListMetadata": map[string]any{"ver": 1, "seq": -1, "val": map[string]any{"blank": false, "lastPromptAt": lastPromptAt}},
		},
	})
	return raw
}

func str(s string) *string { return &s }
func i64(n int64) *int64   { return &n }

type namedRecord struct {
	id     string
	record workspace.WorkspaceRecord
}

type cached struct {
	id     string
	record json.RawMessage
}

type options struct {
	headers    []session.SessionHeader
	workspaces []namedRecord
	archived   []string
	cached     []cached
	noCache    bool
}

type mounted struct {
	ctx   cordis.Context
	fiber *cordis.Fiber
	disk  *headerPersistence
	tools *tools.ToolsService
	calls int
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func plugin(t *testing.T, ctx cordis.Context, p cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(p, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", p.Name(), err)
	}
	return fiber
}

func directory(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return dir
}

func mount(t *testing.T, o options) *mounted {
	t.Helper()
	// The storage directory is created before the composition's cleanup is
	// registered: cleanups run last-in first-out, so the composition (whose
	// projection cache flushes on unload) is disposed before the directory is
	// removed.
	root := directory(t)
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	plugin(t, ctx, session.Plugin{}, nil)
	plugin(t, ctx, sp.Plugin{}, nil)
	plugin(t, ctx, &coreagent.Plugin{}, nil)
	plugin(t, ctx, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	plugin(t, ctx, &tools.Plugin{}, nil)
	plugin(t, ctx, toolregistrynative.Plugin{}, nil)
	plugin(t, ctx, storage.Plugin{}, nil)
	plugin(t, ctx, storagejson.Plugin{}, map[string]any{"root": root})
	plugin(t, ctx, storagedomain.Plugin{}, map[string]any{"backend": "json"})
	facility, _ := cordis.Get(ctx, storagedomain.Key)
	domain, err := facility.Open(workspace.WorkspaceDomainSpec)
	must(t, err)
	table, err := domain.Table("workspaces")
	must(t, err)
	ids := []string{}
	for _, w := range o.workspaces {
		must(t, table.Put(w.id, w.record))
		ids = append(ids, w.id)
	}
	archived := append([]string{}, o.archived...)
	global, err := domain.Global()
	must(t, err)
	must(t, global.Set(struct {
		Initialized        bool     `json:"initialized"`
		WorkspaceIDs       []string `json:"workspaceIds"`
		ArchivedSessionIDs []string `json:"archivedSessionIds"`
		PinnedSessionIDs   []string `json:"pinnedSessionIds"`
	}{true, ids, archived, []string{}}))
	must(t, domain.Close())
	cacheDomain, err := facility.Open(sessionprojectioncache.ProjectionCacheDomainSpec)
	must(t, err)
	sessions, err := cacheDomain.Table("sessions")
	must(t, err)
	for _, c := range o.cached {
		must(t, sessions.Put(c.id, c.record))
	}
	must(t, cacheDomain.Close())
	disk := &headerPersistence{headers: o.headers}
	_, err = ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(disk))
	must(t, err)
	plugin(t, ctx, workspace.Plugin{}, nil)
	if !o.noCache {
		plugin(t, ctx, &sessionprojectioncache.Plugin{}, map[string]any{"writeEveryEvents": 1000, "writeIntervalMs": 60_000})
	}
	_, err = sp.Register(ctx, sessiontitle.TitleProjectionDefinition)
	must(t, err)
	plugin(t, ctx, pluginFunc(func(c cordis.Context) error {
		engine, err := sessionquery.NewSessionQueryEngine(c, sessionquery.Config{}, nullBackend{})
		if err != nil {
			return err
		}
		return engine.Provide()
	}), nil)
	fiber := plugin(t, ctx, &Plugin{}, nil)
	service, _ := cordis.Get(ctx, tools.Key)
	return &mounted{ctx: ctx, fiber: fiber, disk: disk, tools: service}
}

// executeToolFixture is DSH tool-testkit `executeToolFixture`: the
// invocation stages over the entry `ctx.tools.get()` returns.
func executeToolFixture(ctx cordis.Context, input tools.ToolExecutionInput) tools.ToolExecutionResult {
	service, _ := cordis.Get(ctx, tools.Key)
	pipeline, err := tools.NewToolExecutionPipeline(ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing scope.ScopeKey, step *tools.ToolStep) (*tools.ToolDefinition, error) {
			definition, err := service.Get(name, viewing)
			if err != nil || definition == nil {
				return nil, err
			}
			if step != nil && !step.Declares(definition) {
				return nil, nil
			}
			return definition, nil
		},
	})
	if err != nil {
		panic(err)
	}
	prepared := pipeline.Prepare(input)
	outcome := tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result}
	if prepared.Kind == tools.StageDispatch {
		outcome = pipeline.Dispatch(prepared.Exec)
	}
	return pipeline.Complete(prepared.Exec, outcome)
}

func (m *mounted) call(name string, args any, signal context.Context) tools.ToolExecutionResult {
	m.calls++
	raw, _ := json.Marshal(args)
	if args == nil {
		raw = []byte("{}")
	}
	if signal == nil {
		signal = context.Background()
	}
	return executeToolFixture(m.ctx, tools.ToolExecutionInput{
		CallID: llm.ToolCallID(fmt.Sprintf("list-%d", m.calls)), Name: name, Arguments: raw, Signal: signal,
	})
}

type item struct {
	SessionID string  `json:"session_id"`
	Title     *string `json:"title"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

func iso(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

func row(id string, createdAt int64, rest ...any) item {
	updatedAt := createdAt
	var title *string
	if len(rest) > 0 {
		updatedAt = rest[0].(int64)
	}
	if len(rest) > 1 && rest[1] != nil {
		title = str(rest[1].(string))
	}
	return item{SessionID: id, Title: title, CreatedAt: iso(createdAt), UpdatedAt: iso(updatedAt)}
}

func value[T any](t *testing.T, result tools.ToolExecutionResult) T {
	t.Helper()
	if result.IsError {
		t.Fatalf("tool failed: %+v", result.Error)
	}
	var out T
	must(t, json.Unmarshal(result.Value, &out))
	return out
}

func sessions(t *testing.T, m *mounted, args any) []item {
	t.Helper()
	return value[[]item](t, m.call("list_session", args, nil))
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Fatalf("got  %s\nwant %s", g, w)
	}
}

func TestListsEmptyWorkspacesInRegistryOrderAndAppliesOffsetAfterThatOrder(t *testing.T) {
	path := directory(t)
	second := filepath.Join(path, "second")
	must(t, os.Mkdir(second, 0o755))
	first := record(path, "First")
	secondRecord := record(second, "Second")
	m := mount(t, options{workspaces: []namedRecord{{"z-workspace", first}, {"a-workspace", secondRecord}}})
	rows := []WorkspaceListItem{
		{WorkspaceID: "z-workspace", Title: "First", Path: path, CreatedAt: first.CreatedAt, UpdatedAt: first.UpdatedAt},
		{WorkspaceID: "a-workspace", Title: "Second", Path: second, CreatedAt: secondRecord.CreatedAt, UpdatedAt: secondRecord.UpdatedAt},
	}
	equal(t, value[[]WorkspaceListItem](t, m.call("list_workspace", nil, nil)), rows)
	equal(t, value[[]WorkspaceListItem](t, m.call("list_workspace", map[string]any{"limit": 1, "offset": 1}, nil)), rows[1:])
	equal(t, value[[]WorkspaceListItem](t, m.call("list_workspace", map[string]any{"offset": 2}, nil)), []WorkspaceListItem{})
	equal(t, sessions(t, m, nil), []item{})
}

func TestUsesLiveMetadataCachedColdMetadataAndCreationTimeWithoutOpeningLogs(t *testing.T) {
	cold, live, missing := header("cold", 10), header("live", 20), header("missing", 30)
	m := mount(t, options{
		headers: []session.SessionHeader{cold, live, missing},
		cached:  []cached{{"cold", checkpoint(cold, str("Cold title"), i64(100))}, {"live", checkpoint(live, str("Old title"), i64(90))}},
	})
	store, _ := cordis.Get(m.ctx, session.Key)
	createdAt := live.CreatedAt
	s, err := store.Create(m.ctx, live.ID, &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt}})
	must(t, err)
	equal(t, sessions(t, m, nil), []item{row("cold", 10, int64(100), "Cold title"), row("missing", 30), row("live", 20)})
	_, err = s.Append("turn/start", map[string]any{"turn": 1}, nil)
	must(t, err)
	human, err := s.Append("user/message", llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Human prompt")}, llm.MessageSource{Kind: "user"}), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	must(t, err)
	_, err = s.Append(sessiontitle.EventSessionTitle, map[string]any{"title": "Live title", "messageSeqs": []int{}, "source": map[string]any{"kind": "user"}}, nil)
	must(t, err)
	equal(t, sessions(t, m, nil), []item{row("live", 20, human.Time, "Live title"), row("cold", 10, int64(100), "Cold title"), row("missing", 30)})
	agents, _ := cordis.Get(m.ctx, coreagent.Key)
	if len(agents.List()) != 0 {
		t.Fatal("listing must not activate agents")
	}
	if list := store.List(); len(list) != 1 || list[0] != s {
		t.Fatalf("listing must not make Sessions live: %v", list)
	}
	if opens, _ := m.disk.counts(); opens != 0 {
		t.Fatalf("opened %d logs", opens)
	}
}

func TestUsesCreationTimeAndNullTitlesWithoutTheProjectionCache(t *testing.T) {
	m := mount(t, options{headers: []session.SessionHeader{header("cold", 10)}, noCache: true})
	equal(t, sessions(t, m, nil), []item{row("cold", 10)})
	if opens, _ := m.disk.counts(); opens != 0 {
		t.Fatal("opened a log")
	}
}

func TestKeepsThePredecessorTitleHintWithoutItsActivityMetadata(t *testing.T) {
	cold := header("predecessor", 10)
	old := cold
	old.Version = session.SessionFormatVersion - 1
	m := mount(t, options{headers: []session.SessionHeader{cold}, cached: []cached{{"predecessor", checkpoint(old, str("Prior title"), i64(100))}}})
	equal(t, sessions(t, m, nil), []item{row("predecessor", 10, int64(10), "Prior title")})
	if opens, _ := m.disk.counts(); opens != 0 {
		t.Fatal("opened a log")
	}
}

func TestFiltersArchiveStatusAndSubagentsBeforeSortingAndPagination(t *testing.T) {
	m := mount(t, options{
		headers:  []session.SessionHeader{header("z", 100), header("b", 100), header("a", 100), header("archived", 500), subagent(header("child", 200), "z")},
		archived: []string{"archived"},
	})
	registry, _ := cordis.Get(m.ctx, workspace.Key)
	must(t, registry.PinSession("z"))
	equal(t, sessions(t, m, map[string]any{"limit": 1, "offset": 1}), []item{row("b", 100)})
	equal(t, sessions(t, m, nil), []item{row("a", 100), row("b", 100), row("z", 100)})
	equal(t, sessions(t, m, map[string]any{"archived": true}), []item{row("archived", 500)})
	equal(t, sessions(t, m, map[string]any{"archived": true, "offset": 1}), []item{})
}

func TestBreaksCachedActivityTiesByID(t *testing.T) {
	headers := []session.SessionHeader{header("a", 10), header("b", 20), header("z", 30)}
	var records []cached
	for _, h := range headers {
		records = append(records, cached{string(h.ID), checkpoint(h, nil, i64(100))})
	}
	m := mount(t, options{headers: headers, cached: records})
	equal(t, sessions(t, m, nil), []item{row("a", 10, int64(100)), row("b", 20, int64(100)), row("z", 30, int64(100))})
}

func TestListsWorkspaceMembersFromIndexedHeadersWithoutEnumeratingTheCorpus(t *testing.T) {
	path := directory(t)
	other := filepath.Join(path, "other")
	must(t, os.Mkdir(other, 0o755))
	m := mount(t, options{
		headers: []session.SessionHeader{
			withCwd(header("parent", 10), path),
			withCwd(header("member", 20), path),
			withCwd(header("same-cwd", 30), path),
			subagent(withCwd(header("child", 40), path), "parent"),
			subagent(withCwd(header("assigned-child", 50), path), "parent"),
			withCwd(header("other-member", 60), other),
		},
		workspaces: []namedRecord{
			{"primary", record(path, "Workspace", "parent", "member", "assigned-child")},
			{"other", record(other, "Workspace", "other-member")},
		},
		archived: []string{"parent"},
	})
	_, before := m.disk.counts()
	equal(t, sessions(t, m, map[string]any{"workspace_id": "primary"}), []item{row("member", 20)})
	equal(t, sessions(t, m, map[string]any{"workspace_id": "primary", "archived": true}), []item{row("parent", 10)})
	equal(t, sessions(t, m, map[string]any{"workspace_id": "other"}), []item{row("other-member", 60)})
	if _, after := m.disk.counts(); after != before {
		t.Fatal("workspace selection must not enumerate stored headers")
	}
	equal(t, sessions(t, m, nil), []item{row("other-member", 60), row("same-cwd", 30), row("member", 20)})
	if _, after := m.disk.counts(); after != before+1 {
		t.Fatalf("unscoped listing enumerated the corpus %d times", after-before)
	}
}

func TestDefaultsToTwentyRowsAndAcceptsTheUpperPageLimit(t *testing.T) {
	var headers []session.SessionHeader
	for i := 0; i < 101; i++ {
		headers = append(headers, header(fmt.Sprintf("session-%03d", i), int64(i)))
	}
	m := mount(t, options{headers: headers})
	if got := sessions(t, m, nil); len(got) != 20 {
		t.Fatalf("default page has %d rows", len(got))
	}
	if got := sessions(t, m, map[string]any{"limit": 100}); len(got) != 100 {
		t.Fatalf("limit 100 page has %d rows", len(got))
	}
	equal(t, sessions(t, m, map[string]any{"limit": 100, "offset": 100}), []item{row("session-000", 0)})
}

func TestRejectsInvalidPaginationWithInvalidArgs(t *testing.T) {
	for _, name := range []string{"list_workspace", "list_session"} {
		m := mount(t, options{})
		invalid := []string{`{"limit":0}`, `{"limit":101}`, `{"limit":1.5}`, `{"offset":-1}`, `{"offset":1.5}`, `{"offset":9007199254740992}`}
		for _, args := range invalid {
			result := m.call(name, json.RawMessage(args), nil)
			if !result.IsError || result.Error.Info == nil || result.Error.Info.Name != "ToolArgsError" || result.Error.Info.Code != "INVALID_ARGS" {
				t.Fatalf("%s %s: %+v", name, args, result.Error)
			}
		}
	}
}

func TestRejectsAnUnknownWorkspaceWithATypedFailure(t *testing.T) {
	m := mount(t, options{})
	result := m.call("list_session", map[string]any{"workspace_id": "absent"}, nil)
	if !result.IsError || result.Error.Info.Name != "ToolArgsError" || result.Error.Info.Code != "INVALID_ARGS" {
		t.Fatalf("%+v", result.Error)
	}
	if opens, _ := m.disk.counts(); opens != 0 {
		t.Fatal("opened a log")
	}
}

func TestPropagatesCancellationDuringCorpusDiscovery(t *testing.T) {
	m := mount(t, options{headers: []session.SessionHeader{header("cold", 10)}})
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	listed := 0
	m.disk.mu.Lock()
	m.disk.onList = func() {
		listed++
		cancel(errors.New("list cancelled"))
	}
	m.disk.mu.Unlock()
	result := m.call("list_session", nil, signal)
	if !result.IsError || result.Error.Info == nil || result.Error.Info.Name != "AbortError" || result.Error.Info.Code != tools.ToolAborted {
		t.Fatalf("%+v", result.Error)
	}
	if listed != 1 {
		t.Fatalf("listed %d times", listed)
	}
	if opens, _ := m.disk.counts(); opens != 0 {
		t.Fatal("opened a log")
	}
	agents, _ := cordis.Get(m.ctx, coreagent.Key)
	if len(agents.List()) != 0 {
		t.Fatal("activated agents")
	}
}

func TestRegistersConcurrencySafeGenericPresentationAndReleasesBothToolsOnDisposal(t *testing.T) {
	m := mount(t, options{})
	for _, name := range []string{"list_workspace", "list_session"} {
		definition, err := m.tools.Get(name, nil)
		must(t, err)
		if definition == nil || !definition.IsConcurrencySafe(json.RawMessage(`{}`)) {
			t.Fatalf("%s is not concurrency safe", name)
		}
		view, ok := definition.PresentCall(json.RawMessage(`{}`)).(tools.GenericCallView)
		if !ok || view.Kind != tools.KindRead {
			t.Fatalf("%s presentCall: %#v", name, view)
		}
	}
	workspaceTool, _ := m.tools.Get("list_workspace", nil)
	view := workspaceTool.PresentCall(json.RawMessage(`{"limit":5,"offset":10}`)).(tools.GenericCallView)
	raw, _ := json.Marshal(view)
	if string(raw) != `{"card":"generic","title":"List workspaces","kind":"read","rawInput":{"limit":5,"offset":10}}` {
		t.Fatalf("%s", raw)
	}
	sessionTool, _ := m.tools.Get("list_session", nil)
	view = sessionTool.PresentCall(json.RawMessage(`{"workspace_id":"w1","archived":true,"limit":5,"offset":10}`)).(tools.GenericCallView)
	raw, _ = json.Marshal(view.RawInput)
	if string(raw) != `{"workspace_id":"w1","archived":true,"limit":5,"offset":10}` {
		t.Fatalf("%s", raw)
	}
	must(t, m.fiber.Dispose())
	for _, name := range []string{"list_workspace", "list_session"} {
		if definition, _ := m.tools.Get(name, nil); definition != nil {
			t.Fatalf("%s survived disposal", name)
		}
	}
}

func TestRendersRowsAsJSON(t *testing.T) {
	m := mount(t, options{headers: []session.SessionHeader{header("cold", 10)}})
	result := m.call("list_session", nil, nil)
	if len(result.Content) != 1 || result.Content[0].Text != `[{"session_id":"cold","title":null,"created_at":"1970-01-01T00:00:00.010Z","updated_at":"1970-01-01T00:00:00.010Z"}]` {
		t.Fatalf("%+v", result.Content)
	}
}
