// Port of tests/session-search.host.spec.ts (27 cases): list-equivalent
// visibility, fixed message filters and result bound, cancellation mapping,
// and unavailable/failure behaviour of `session/search`.
//
// The DSH spec subclasses `SessionQueryEngine` to install a programmable
// `searchSessions` provider. The Go equivalent is the real engine over a
// scripted `sessionquery.SearchBackend`, so `ApiSessionList.Search` (the code
// under test) runs unchanged while the full-text half is scripted.

package sessioncontroller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// scriptedSearchBackend is DSH's programmable `searchSessions` provider: each
// call is recorded and answered by the scripted function.
type scriptedSearchBackend struct {
	search  func(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error)
	calls   []sessionquery.SessionSearchRequest
	signals []context.Context
}

func (b *scriptedSearchBackend) SearchSessions(
	signal context.Context, request sessionquery.SessionSearchRequest,
) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	b.calls = append(b.calls, request)
	b.signals = append(b.signals, signal)
	return b.search(signal, request)
}

func (b *scriptedSearchBackend) SearchEvents(
	context.Context, sessionquery.SessionEventSearchRequest,
) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, errors.New("event search is not configured in this test")
}

// stubSearchPersistence is a header-only persistence service: List returns the
// scripted snapshots, every body-bearing operation fails.
type stubSearchPersistence struct {
	list   func(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error)
	stat   func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error)
	opens  int
	statNs int
}

func (p *stubSearchPersistence) Create(
	context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions,
) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("stub persistence cannot create")
}

func (p *stubSearchPersistence) Open(
	context.Context, session.SessionID, sessionpersistence.SessionAccess,
) (sessionpersistence.SessionHandle, error) {
	p.opens++
	return nil, errors.New("stub persistence cannot open")
}

func (p *stubSearchPersistence) Flush(context.Context) error { return nil }

func (p *stubSearchPersistence) Stat(
	ctx context.Context, id session.SessionID,
) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.statNs++
	if p.stat != nil {
		return p.stat(ctx, id)
	}
	return nil, nil
}

func (p *stubSearchPersistence) List(
	ctx context.Context,
) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	if p.list == nil {
		return nil, nil
	}
	return p.list(ctx)
}

// searchTestHeader is the spec's `header(id, cwd)` fixture.
func searchTestHeader(id string, cwd string) session.SessionHeader {
	return session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 100, Cwd: cwd,
	}
}

// searchTestHit is the spec's `hit(id, index)` fixture.
func searchTestHit(id string, index int) sessionquery.SessionSearchHit {
	return sessionquery.SessionSearchHit{
		SessionRecord: sessionquery.SessionRecord{Header: searchTestHeader(id, "/project"), Live: true},
		BestMatch: sessionquery.SessionEventSearchHit{
			SessionEventRecord: sessionquery.SessionEventRecord{
				SessionID: session.SessionID(id), Seq: session.SessionSeq(index), Type: session.EventUserMessage,
				Time: int64(200 + index), Surface: "current",
			},
			Snippet: fmt.Sprintf("match %d", index),
		},
	}
}

// searchHost composes the fixture with a scripted full-text backend and an
// optional header-only persistence service.
func searchHost(t *testing.T, backend *scriptedSearchBackend, persistence sessionpersistence.SessionPersistence) *testHost {
	t.Helper()
	return newTestHostConfigured(t, Options{}, defaultSelection, testImageLimits, backend, persistence)
}

// createVisibleSession creates one ordinary list-visible Session.
func createVisibleSession(t *testing.T, h *testHost, id string) {
	t.Helper()
	h.createSession(t, id, &session.SessionHeaderMeta{Cwd: "/project"})
}

// remoteCode asserts the Remote error code of a failed search.
func remoteCode(t *testing.T, err error, code string) *gateway.RemoteError {
	t.Helper()
	if err == nil {
		t.Fatalf("search succeeded, want %s", code)
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != code {
		t.Fatalf("search error = %v, want code %s", err, code)
	}
	return remote
}

func TestSearchRejectsMissingQueryService(t *testing.T) {
	// session-search.host.spec.ts "rejects search when the query service is
	// absent".
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	list := NewApiSessionList(root, 8)
	_, err := list.Search("query", context.Background())
	remote := remoteCode(t, err, "gateway/internal")
	if !strings.Contains(remote.Message, "session search is unavailable") {
		t.Fatalf("message = %q", remote.Message)
	}
}

func TestSearchFiltersVisibilityAndMessageShape(t *testing.T) {
	// session-search.host.spec.ts "searches only list-visible ids and current
	// conversation-message events".
	legacy := searchTestHeader("legacy", "")
	cold := searchTestHeader("cold", "/cold")
	persistence := &stubSearchPersistence{list: func(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
		return []sessionpersistence.SessionPersistenceSnapshot{{Header: cold}, {Header: legacy}}, nil
	}}
	hidden := searchTestHit("legacy", 3)
	hidden.BestMatch.Snippet = "must remain hidden"
	answer := searchTestHit("cold", 4)
	answer.BestMatch.Type = session.EventAssistantMessage
	answer.BestMatch.Snippet = "the matching answer"
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: []sessionquery.SessionSearchHit{hidden, answer}}, nil
	}}
	h := searchHost(t, backend, persistence)
	h.createSession(t, "live", &session.SessionHeaderMeta{Cwd: "/live"})

	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	value, err := h.controller.listState.Search("  matching answer  ", signal)
	if err != nil {
		t.Fatal(err)
	}
	want := SessionSearchValue{Items: []SessionSearchItem{{SessionID: "cold", Snippet: "the matching answer"}}}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("search = %#v, want %#v", value, want)
	}
	if len(backend.calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(backend.calls))
	}
	twenty := 20
	wantRequest := sessionquery.SessionSearchRequest{
		Query: "matching answer",
		EventFilters: []sessionquery.SessionEventMetadataFilter{
			{Kind: "type", Values: []string{session.EventUserMessage, session.EventAssistantMessage}},
			{Kind: "surface", Values: []string{"current"}},
		},
		Limit: &twenty,
	}
	if !reflect.DeepEqual(backend.calls[0], wantRequest) {
		t.Fatalf("provider request = %#v, want %#v", backend.calls[0], wantRequest)
	}
	if backend.signals[0] != signal {
		t.Fatal("the provider did not receive the caller signal")
	}
}

func TestSearchRejectsInvalidQueriesBeforeTheProvider(t *testing.T) {
	// session-search.host.spec.ts "rejects invalid wire queries before invoking
	// the search provider".
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		t.Fatal("the provider was invoked for an invalid query")
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	for _, query := range []string{"", "   ", "contains\x00nul", strings.Repeat("x", 501)} {
		_, err := h.controller.listState.Search(query, context.Background())
		remoteCode(t, err, "gateway/bad-request")
	}
	if len(backend.calls) != 0 {
		t.Fatalf("provider calls = %d, want 0", len(backend.calls))
	}
}

func TestSearchWithoutVisibleSessionsSkipsTheIndex(t *testing.T) {
	// session-search.host.spec.ts "returns an empty page without invoking the
	// index when no session is visible".
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		t.Fatal("the provider was invoked without a visible Session")
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
	}}
	h := searchHost(t, backend, nil)
	value, err := h.controller.listState.Search("anything", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 0 || value.HasMore {
		t.Fatalf("search = %#v", value)
	}
}

func TestSearchRejectsSnippetsViolatingHostFilters(t *testing.T) {
	// session-search.host.spec.ts "rejects snippets whose recorded provider
	// violates the Host filters".
	withBestMatch := func(index int, mutate func(*sessionquery.SessionEventSearchHit)) sessionquery.SessionSearchHit {
		hit := searchTestHit("visible", index)
		mutate(&hit.BestMatch)
		return hit
	}
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: []sessionquery.SessionSearchHit{
			withBestMatch(0, func(hit *sessionquery.SessionEventSearchHit) { hit.SessionID = "hidden" }),
			withBestMatch(1, func(hit *sessionquery.SessionEventSearchHit) { hit.Surface = "shadowed" }),
			withBestMatch(2, func(hit *sessionquery.SessionEventSearchHit) { hit.Type = "tool/result" }),
			withBestMatch(3, func(hit *sessionquery.SessionEventSearchHit) { hit.Snippet = "allowed snippet" }),
		}}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	value, err := h.controller.listState.Search("match", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := SessionSearchValue{Items: []SessionSearchItem{{SessionID: "visible", Snippet: "allowed snippet"}}}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("search = %#v, want %#v", value, want)
	}
}

func TestSearchGivesNoSlotToSubagentsOrSideConversations(t *testing.T) {
	// session-search.host.spec.ts "gives no result slot to subagent children or
	// side conversations".
	hidden := make([]sessionquery.SessionSearchHit, 0, 20)
	for index := 0; index < 20; index++ {
		hit := searchTestHit(fmt.Sprintf("child-%d", index), index)
		origin := "side"
		if index%2 == 1 {
			origin = "subagent"
		}
		hit.Header.Origin = session.SessionOrigin(origin)
		hidden = append(hidden, hit)
	}
	ordinary := searchTestHit("ordinary", 20)
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls == 1 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: hidden, NextCursor: "page-2"}, nil
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: []sessionquery.SessionSearchHit{ordinary}}, nil
	}}
	h := searchHost(t, backend, nil)
	for _, hit := range hidden {
		h.createSession(t, string(hit.Header.ID), &session.SessionHeaderMeta{Cwd: "/project", Origin: hit.Header.Origin})
	}
	createVisibleSession(t, h, "ordinary")
	value, err := h.controller.listState.Search("match", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := SessionSearchValue{Items: []SessionSearchItem{{SessionID: "ordinary", Snippet: "match 20"}}}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("search = %#v, want %#v", value, want)
	}
	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestSearchPagesToTheTwentyItemBoundary(t *testing.T) {
	// session-search.host.spec.ts "pages the globally ranked stream until the
	// 20-item Host boundary is known".
	items := make([]sessionquery.SessionSearchHit, 0, 22)
	for index := 0; index < 22; index++ {
		items = append(items, searchTestHit(fmt.Sprintf("visible-%d", index), index))
	}
	first := append([]sessionquery.SessionSearchHit{searchTestHit("hidden-ranked-first", 0)}, items[:19]...)
	calls := 0
	backend := &scriptedSearchBackend{search: func(_ context.Context, request sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls == 1 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: first, NextCursor: "page-2"}, nil
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: items[19:]}, nil
	}}
	h := searchHost(t, backend, nil)
	for _, hit := range items {
		createVisibleSession(t, h, string(hit.Header.ID))
	}
	value, err := h.controller.listState.Search("match", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 20 || !value.HasMore {
		t.Fatalf("search = %d items hasMore=%v, want 20 and true", len(value.Items), value.HasMore)
	}
	if value.Items[19].SessionID != "visible-19" {
		t.Fatalf("last item = %q", value.Items[19].SessionID)
	}
	if calls != 2 || backend.calls[1].Cursor != "page-2" {
		t.Fatalf("provider calls = %d, second cursor = %q", calls, backend.calls[1].Cursor)
	}
}

func TestSearchLearnsTheProviderPageLimit(t *testing.T) {
	// session-search.host.spec.ts "learns a provider maxLimit of 10 and collects
	// the 20-item result plus lookahead".
	items := make([]sessionquery.SessionSearchHit, 0, 21)
	for index := 0; index < 21; index++ {
		items = append(items, searchTestHit(fmt.Sprintf("visible-%d", index), index))
	}
	invalidLimit := sessionquery.NewSessionQueryError("provider accepts at most 10 items", sessionquery.CodeInvalidLimit, nil)
	backend := &scriptedSearchBackend{search: func(_ context.Context, request sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		if request.Limit == nil {
			t.Fatal("the Host must request an explicit provider limit")
		}
		if *request.Limit > 10 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, invalidLimit
		}
		offset := 0
		if request.Cursor != "" {
			if _, err := fmt.Sscanf(string(request.Cursor), "offset-%d", &offset); err != nil {
				t.Fatalf("cursor = %q", request.Cursor)
			}
		}
		end := offset + *request.Limit
		if end > len(items) {
			end = len(items)
		}
		page := sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: items[offset:end]}
		if end < len(items) {
			page.NextCursor = sessionquery.SessionSearchCursor(fmt.Sprintf("offset-%d", end))
		}
		return page, nil
	}}
	h := searchHost(t, backend, nil)
	for _, hit := range items {
		createVisibleSession(t, h, string(hit.Header.ID))
	}
	value, err := h.controller.listState.Search("adaptive-page-limit", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 20 || !value.HasMore {
		t.Fatalf("search = %d items hasMore=%v", len(value.Items), value.HasMore)
	}
	for index, item := range value.Items {
		if item.SessionID != items[index].Header.ID {
			t.Fatalf("item %d = %q, want %q", index, item.SessionID, items[index].Header.ID)
		}
	}
	wantCalls := []struct {
		limit  int
		cursor sessionquery.SessionSearchCursor
	}{{20, ""}, {10, ""}, {10, "offset-10"}, {10, "offset-20"}}
	if len(backend.calls) != len(wantCalls) {
		t.Fatalf("provider calls = %d, want %d", len(backend.calls), len(wantCalls))
	}
	for index, want := range wantCalls {
		call := backend.calls[index]
		if call.Limit == nil || *call.Limit != want.limit || call.Cursor != want.cursor {
			t.Fatalf("call %d = limit %v cursor %q, want %d/%q", index, call.Limit, call.Cursor, want.limit, want.cursor)
		}
	}
}

func TestSearchCountsTheLimitProbeInsideTheBudget(t *testing.T) {
	// session-search.host.spec.ts "counts a page-limit probe inside the 100-call
	// budget".
	invalidLimit := sessionquery.NewSessionQueryError("provider accepts at most 10 items", sessionquery.CodeInvalidLimit, nil)
	calls := 0
	backend := &scriptedSearchBackend{search: func(_ context.Context, request sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls == 1 {
			if request.Limit == nil || *request.Limit != 20 {
				t.Fatalf("first limit = %v", request.Limit)
			}
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, invalidLimit
		}
		if request.Limit == nil || *request.Limit != 10 {
			t.Fatalf("adapted limit = %v", request.Limit)
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{
			NextCursor: sessionquery.SessionSearchCursor(fmt.Sprintf("page-%d", calls)),
		}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("endless-pages", context.Background())
	remote := remoteCode(t, err, "gateway/internal")
	if !strings.Contains(remote.Message, "100-call work budget") {
		t.Fatalf("message = %q", remote.Message)
	}
	if calls != 100 {
		t.Fatalf("provider calls = %d, want 100", calls)
	}
}

func TestSearchRestartsWithTheLearnedLimitAndVisibilitySnapshot(t *testing.T) {
	// session-search.host.spec.ts "restarts a stale continuation with its
	// learned limit and original visibility snapshot".
	oldOnly, shared := searchTestHit("old-only", 0), searchTestHit("shared", 1)
	freshFirst, freshLast := searchTestHit("fresh-first", 2), searchTestHit("fresh-last", 3)
	late := searchTestHit("late-visible", 4)
	for _, hit := range []sessionquery.SessionSearchHit{oldOnly, shared, freshFirst, freshLast} {
		_ = hit
	}
	stale := sessionquery.NewSessionQueryError("provider generation changed", sessionquery.CodeStaleCursor, nil)
	invalidLimit := sessionquery.NewSessionQueryError("provider accepts at most 10 items", sessionquery.CodeInvalidLimit, nil)
	calls := 0
	var h *testHost
	backend := &scriptedSearchBackend{}
	backend.search = func(_ context.Context, request sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		limit := 0
		if request.Limit != nil {
			limit = *request.Limit
		}
		switch calls {
		case 1:
			if limit != 20 || request.Cursor != "" {
				t.Fatalf("call 1 = limit %d cursor %q", limit, request.Cursor)
			}
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, invalidLimit
		case 2:
			if limit != 10 || request.Cursor != "" {
				t.Fatalf("call 2 = limit %d cursor %q", limit, request.Cursor)
			}
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{
				Items: []sessionquery.SessionSearchHit{oldOnly, shared}, NextCursor: "old-cursor",
			}, nil
		case 3:
			if limit != 10 || request.Cursor != "old-cursor" {
				t.Fatalf("call 3 = limit %d cursor %q", limit, request.Cursor)
			}
			// A Session that appears after the visibility snapshot is created
			// here but must stay out of the restarted stream.
			createVisibleSession(t, h, string(late.Header.ID))
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, stale
		case 4:
			if limit != 10 || request.Cursor != "" {
				t.Fatalf("call 4 = limit %d cursor %q", limit, request.Cursor)
			}
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{
				Items: []sessionquery.SessionSearchHit{freshFirst, shared}, NextCursor: "old-cursor",
			}, nil
		case 5:
			if limit != 10 || request.Cursor != "old-cursor" {
				t.Fatalf("call 5 = limit %d cursor %q", limit, request.Cursor)
			}
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{
				Items: []sessionquery.SessionSearchHit{freshLast, late},
			}, nil
		}
		t.Fatalf("unexpected provider call %d", calls)
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
	}
	h = searchHost(t, backend, nil)
	for _, id := range []string{"old-only", "shared", "fresh-first", "fresh-last"} {
		createVisibleSession(t, h, id)
	}
	value, err := h.controller.listState.Search("stale-restart", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := SessionSearchValue{Items: []SessionSearchItem{
		{SessionID: "fresh-first", Snippet: "match 2"},
		{SessionID: "shared", Snippet: "match 1"},
		{SessionID: "fresh-last", Snippet: "match 3"},
	}}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("search = %#v, want %#v", value, want)
	}
	if calls != 5 {
		t.Fatalf("provider calls = %d, want 5", calls)
	}
}

func TestSearchCountsStaleRestartsAgainstTheBudget(t *testing.T) {
	// session-search.host.spec.ts "counts continuous stale restarts against the
	// 100-call budget".
	partial := searchTestHit("partial", 0)
	stale := sessionquery.NewSessionQueryError("provider generation changed", sessionquery.CodeStaleCursor, nil)
	calls := 0
	backend := &scriptedSearchBackend{search: func(_ context.Context, request sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls > 100 {
			t.Fatal("the provider was called after the shared budget")
		}
		if request.Cursor != "" {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, stale
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{
			Items: []sessionquery.SessionSearchHit{partial}, NextCursor: sessionquery.SessionSearchCursor(fmt.Sprintf("cursor-%d", calls)),
		}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "partial")
	_, err := h.controller.listState.Search("stale-churn", context.Background())
	remote := remoteCode(t, err, "gateway/internal")
	if !strings.Contains(remote.Message, "100-call work budget") {
		t.Fatalf("message = %q", remote.Message)
	}
	if calls != 100 {
		t.Fatalf("provider calls = %d, want 100", calls)
	}
}

func TestSearchGivesAbortPriorityOverStaleContinuation(t *testing.T) {
	// session-search.host.spec.ts "gives abort priority over a coincident stale
	// continuation failure". DSH maps the abort to `gateway/cancelled`; Go
	// surfaces the caller's cancellation cause (PARITY 偏差 8), which the
	// Gateway turns into `gateway/cancelled`.
	stale := sessionquery.NewSessionQueryError("provider generation changed", sessionquery.CodeStaleCursor, nil)
	signal, cancel := context.WithCancel(context.Background())
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls == 1 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{NextCursor: "stale-cursor"}, nil
		}
		cancel()
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, stale
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("abort-stale", signal)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("search error = %v, want context.Canceled", err)
	}
	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestSearchDoesNotRetryAStaleFirstPage(t *testing.T) {
	// session-search.host.spec.ts "does not retry a stale first-page failure".
	stale := sessionquery.NewSessionQueryError("provider generation changed before paging", sessionquery.CodeStaleCursor, nil)
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, stale
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("first-page-stale", context.Background())
	remoteCode(t, err, "gateway/internal")
	if calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
}

func TestSearchDoesNotAdaptAnInvalidContinuationLimit(t *testing.T) {
	// session-search.host.spec.ts "does not adapt an invalid-limit continuation
	// failure".
	invalidLimit := sessionquery.NewSessionQueryError("continuation limit is invalid", sessionquery.CodeInvalidLimit, nil)
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls == 1 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{NextCursor: "page-2"}, nil
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, invalidLimit
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("continuation-invalid-limit", context.Background())
	remoteCode(t, err, "gateway/internal")
	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
	for index, call := range backend.calls {
		if call.Limit == nil || *call.Limit != 20 {
			t.Fatalf("call %d limit = %v, want 20", index, call.Limit)
		}
	}
}

func TestSearchStopsPageLimitAdaptationAtOne(t *testing.T) {
	// session-search.host.spec.ts "stops page-limit adaptation at one item".
	backend := &scriptedSearchBackend{search: func(_ context.Context, request sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		limit := 0
		if request.Limit != nil {
			limit = *request.Limit
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{},
			sessionquery.NewSessionQueryError(fmt.Sprintf("provider rejects %d", limit), sessionquery.CodeInvalidLimit, nil)
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("minimum-page-limit", context.Background())
	remoteCode(t, err, "gateway/internal")
	got := make([]int, 0, len(backend.calls))
	for _, call := range backend.calls {
		got = append(got, *call.Limit)
	}
	if !reflect.DeepEqual(got, []int{20, 10, 5, 2, 1}) {
		t.Fatalf("limits = %v, want [20 10 5 2 1]", got)
	}
}

func TestSearchGivesAbortPriorityOverAnInvalidFirstPageLimit(t *testing.T) {
	// session-search.host.spec.ts "gives abort priority over a coincident
	// invalid first-page limit".
	signal, cancel := context.WithCancel(context.Background())
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		cancel()
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{},
			sessionquery.NewSessionQueryError("provider rejects 20", sessionquery.CodeInvalidLimit, nil)
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("abort-invalid-limit", signal)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("search error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
}

func TestSearchRejectsAnOversizedProviderPage(t *testing.T) {
	// session-search.host.spec.ts "rejects an oversized provider page".
	oversized := make([]sessionquery.SessionSearchHit, 0, 21)
	for index := 0; index < 21; index++ {
		oversized = append(oversized, searchTestHit(fmt.Sprintf("oversized-%d", index), index))
	}
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: oversized}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("oversized-page", context.Background())
	remote := remoteCode(t, err, "gateway/internal")
	if !strings.Contains(remote.Message, "returned 21 items; maximum is 20") {
		t.Fatalf("message = %q", remote.Message)
	}
}

func TestSearchUsesTheLearnedLimitForTheOverproductionGuard(t *testing.T) {
	// session-search.host.spec.ts "uses the learned provider limit for the
	// overproduction guard".
	oversized := make([]sessionquery.SessionSearchHit, 0, 11)
	for index := 0; index < 11; index++ {
		oversized = append(oversized, searchTestHit(fmt.Sprintf("oversized-%d", index), index))
	}
	calls := 0
	backend := &scriptedSearchBackend{search: func(_ context.Context, request sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if request.Limit != nil && *request.Limit == 20 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{},
				sessionquery.NewSessionQueryError("provider accepts at most 10 items", sessionquery.CodeInvalidLimit, nil)
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: oversized}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("adapted-oversized-page", context.Background())
	remote := remoteCode(t, err, "gateway/internal")
	if !strings.Contains(remote.Message, "returned 11 items; maximum is 10") {
		t.Fatalf("message = %q", remote.Message)
	}
	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestSearchBoundsSnippetsWithoutSplittingAstralText(t *testing.T) {
	// session-search.host.spec.ts "bounds provider snippets to 240 Unicode code
	// points without splitting astral text".
	visible := searchTestHit("visible", 0)
	expected := strings.Repeat("x", 239) + "😀"
	visible.BestMatch.Snippet = expected + strings.Repeat("y", 10000)
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: []sessionquery.SessionSearchHit{visible}}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	value, err := h.controller.listState.Search("bounded-snippet", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := SessionSearchValue{Items: []SessionSearchItem{{SessionID: "visible", Snippet: expected}}}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("search = %#v, want %#v", value, want)
	}
}

func TestSearchFailsClosedOnARepeatedCursor(t *testing.T) {
	// session-search.host.spec.ts "fails closed when the provider repeats a
	// continuation cursor".
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{NextCursor: "repeated"}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("repeated-cursor", context.Background())
	remote := remoteCode(t, err, "gateway/internal")
	if !strings.Contains(remote.Message, "repeated a continuation cursor") {
		t.Fatalf("message = %q", remote.Message)
	}
	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestSearchValidatesARepeatedCursorBeforeTheLookahead(t *testing.T) {
	// session-search.host.spec.ts "validates a repeated cursor before accepting
	// the authorized lookahead".
	items := make([]sessionquery.SessionSearchHit, 0, 21)
	for index := 0; index < 21; index++ {
		items = append(items, searchTestHit(fmt.Sprintf("visible-%d", index), index))
	}
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls == 1 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: items[:20], NextCursor: "repeated"}, nil
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: items[20:], NextCursor: "repeated"}, nil
	}}
	h := searchHost(t, backend, nil)
	for _, hit := range items {
		createVisibleSession(t, h, string(hit.Header.ID))
	}
	_, err := h.controller.listState.Search("repeated-lookahead-cursor", context.Background())
	remote := remoteCode(t, err, "gateway/internal")
	if !strings.Contains(remote.Message, "repeated a continuation cursor") {
		t.Fatalf("message = %q", remote.Message)
	}
	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestSearchIgnoresDuplicateSessionIDsForTheBoundary(t *testing.T) {
	// session-search.host.spec.ts "does not count duplicate session ids toward
	// the result or lookahead boundary".
	items := make([]sessionquery.SessionSearchHit, 0, 21)
	for index := 0; index < 21; index++ {
		items = append(items, searchTestHit(fmt.Sprintf("visible-%d", index), index))
	}
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		switch calls {
		case 1:
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: items[:20], NextCursor: "page-2"}, nil
		case 2:
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: items[:20], NextCursor: "page-3"}, nil
		}
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: items[20:]}, nil
	}}
	h := searchHost(t, backend, nil)
	for _, hit := range items {
		createVisibleSession(t, h, string(hit.Header.ID))
	}
	value, err := h.controller.listState.Search("duplicate-pages", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 20 || !value.HasMore {
		t.Fatalf("search = %d items hasMore=%v", len(value.Items), value.HasMore)
	}
	for index, item := range value.Items {
		if item.SessionID != items[index].Header.ID {
			t.Fatalf("item %d = %q, want %q", index, item.SessionID, items[index].Header.ID)
		}
	}
	if calls != 3 {
		t.Fatalf("provider calls = %d, want 3", calls)
	}
}

func TestSearchCancelOnAContinuationPage(t *testing.T) {
	// session-search.host.spec.ts "cancels on a continuation page and passes the
	// carrier signal to both calls".
	signal, cancel := context.WithCancel(context.Background())
	calls := 0
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		calls++
		if calls == 1 {
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{NextCursor: "page-2"}, nil
		}
		cancel()
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
	}}
	h := searchHost(t, backend, nil)
	createVisibleSession(t, h, "visible")
	_, err := h.controller.listState.Search("cancel-continuation", signal)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("search error = %v, want context.Canceled", err)
	}
	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
	for index, got := range backend.signals {
		if got != signal {
			t.Fatalf("call %d signal differs from the carrier", index)
		}
	}
}

func TestSearchKeepsLargeVisibilitySetsOutOfProviderBindings(t *testing.T) {
	// session-search.host.spec.ts "keeps visibility sets above SQLite variable
	// limits out of provider bindings".
	cold := make([]sessionpersistence.SessionPersistenceSnapshot, 0, 32751)
	for index := 0; index < 32751; index++ {
		cold = append(cold, sessionpersistence.SessionPersistenceSnapshot{
			Header: searchTestHeader(fmt.Sprintf("cold-%d", index), fmt.Sprintf("/cold-%d", index)),
		})
	}
	persistence := &stubSearchPersistence{list: func(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
		return cold, nil
	}}
	hit := searchTestHit("cold-32750", 0)
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{Items: []sessionquery.SessionSearchHit{hit}}, nil
	}}
	h := searchHost(t, backend, persistence)
	value, err := h.controller.listState.Search("large corpus", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := SessionSearchValue{Items: []SessionSearchItem{{SessionID: "cold-32750", Snippet: "match 0"}}}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("search = %#v, want %#v", value, want)
	}
	if len(backend.calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(backend.calls))
	}
	// The provider request carries only the query, the fixed filters, the
	// explicit limit and the cursor; no Session-id visibility binding.
	wantRequest := sessionquery.SessionSearchRequest{
		Query: "large corpus",
		EventFilters: []sessionquery.SessionEventMetadataFilter{
			{Kind: "type", Values: []string{session.EventUserMessage, session.EventAssistantMessage}},
			{Kind: "surface", Values: []string{"current"}},
		},
		Limit: backend.calls[0].Limit,
	}
	if !reflect.DeepEqual(backend.calls[0], wantRequest) {
		t.Fatalf("provider request = %#v", backend.calls[0])
	}
}

func TestSearchCancelsThroughTheVisibilityListing(t *testing.T) {
	// session-search.host.spec.ts "propagates cancellation through the
	// lightweight visibility listing".
	signal, cancel := context.WithCancel(context.Background())
	cold := make([]sessionpersistence.SessionPersistenceSnapshot, 0, 32)
	for index := 0; index < 32; index++ {
		cold = append(cold, sessionpersistence.SessionPersistenceSnapshot{
			Header: searchTestHeader(fmt.Sprintf("cold-%d", index), fmt.Sprintf("/cold-%d", index)),
		})
	}
	listCalls := 0
	persistence := &stubSearchPersistence{list: func(ctx context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
		listCalls++
		if ctx != signal {
			t.Fatal("the visibility listing did not receive the caller signal")
		}
		cancel()
		return cold, nil
	}}
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		t.Fatal("the provider was invoked after cancellation")
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
	}}
	h := searchHost(t, backend, persistence)
	_, err := h.controller.listState.Search("cancel-during-visibility", signal)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("search error = %v, want context.Canceled", err)
	}
	if listCalls != 1 {
		t.Fatalf("visibility listings = %d, want 1", listCalls)
	}
	if persistence.statNs != 0 {
		t.Fatalf("stat calls = %d, want 0", persistence.statNs)
	}
}

func TestSearchDoesNotOpenColdArtifactsForVisibility(t *testing.T) {
	// session-search.host.spec.ts "does not stat or open cold artifacts while
	// collecting search visibility".
	cold := make([]sessionpersistence.SessionPersistenceSnapshot, 0, 16)
	for index := 0; index < 16; index++ {
		cold = append(cold, sessionpersistence.SessionPersistenceSnapshot{
			Header: searchTestHeader(fmt.Sprintf("cold-%d", index), fmt.Sprintf("/cold-%d", index)),
		})
	}
	persistence := &stubSearchPersistence{list: func(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
		return cold, nil
	}}
	backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
		sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
	}}
	h := searchHost(t, backend, persistence)
	value, err := h.controller.listState.Search("header-only-visibility", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 0 || value.HasMore {
		t.Fatalf("search = %#v", value)
	}
	if persistence.statNs != 0 {
		t.Fatalf("stat calls = %d, want 0", persistence.statNs)
	}
	if persistence.opens != 0 {
		t.Fatalf("open calls = %d, want 0", persistence.opens)
	}
	if len(backend.calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(backend.calls))
	}
}

func TestSearchMapsPreflightQueryAndProviderFailures(t *testing.T) {
	// session-search.host.spec.ts "maps preflight cancellation, query
	// cancellation, and provider failure".
	t.Run("preflight cancellation", func(t *testing.T) {
		backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
			sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
			t.Fatal("the provider was invoked for a cancelled request")
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
		}}
		h := searchHost(t, backend, nil)
		createVisibleSession(t, h, "visible")
		signal, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := h.controller.listState.Search("cancel-before-lookup", signal)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("search error = %v, want context.Canceled", err)
		}
	})
	t.Run("query cancellation and provider failure", func(t *testing.T) {
		calls := 0
		backend := &scriptedSearchBackend{search: func(context.Context, sessionquery.SessionSearchRequest) (
			sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
			calls++
			if calls == 1 {
				return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{},
					sessionquery.NewSessionQueryError("provider stopped", sessionquery.CodeAborted, nil)
			}
			return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, errors.New("database unavailable")
		}}
		h := searchHost(t, backend, nil)
		createVisibleSession(t, h, "visible")
		_, err := h.controller.listState.Search("first", context.Background())
		remoteCode(t, err, "gateway/cancelled")
		_, err = h.controller.listState.Search("second", context.Background())
		remote := remoteCode(t, err, "gateway/internal")
		if !strings.Contains(remote.Message, "database unavailable") {
			t.Fatalf("message = %q", remote.Message)
		}
	})
}
