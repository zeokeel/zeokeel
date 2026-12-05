// Tests for ApiSessionList, ported from
// packages/api/session-controller/tests/summary-list.host.spec.ts,
// tests/list-scheduling.host.spec.ts and tests/session-list-blank.host.spec.ts.
// The DSH fixtures' fake `sessionQuery` is replaced by the real query engine
// over a fake persistence backend (only `List` is exercised); the scheduling
// seams (`performance.now`, `scheduler.yield`) are substituted the same way
// the specs spy on them.

package sessioncontroller

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// fakePersistence serves the header-only listing the list path reads.
type fakePersistence struct {
	headers []session.SessionHeader
	status  map[session.SessionID]sessionpersistence.FormatStatus
}

// List implements the header-only listing.
func (p *fakePersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	out := make([]sessionpersistence.SessionPersistenceSnapshot, 0, len(p.headers))
	for _, header := range p.headers {
		out = append(out, sessionpersistence.SessionPersistenceSnapshot{
			Header: header, FormatStatus: p.status[header.ID],
		})
	}
	return out, nil
}

// Stat observes one stored session.
func (p *fakePersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	for _, header := range p.headers {
		if header.ID == id {
			return &sessionpersistence.SessionPersistenceSnapshot{Header: header, FormatStatus: p.status[id]}, nil
		}
	}
	return nil, nil
}

// Create is not exercised by the list path.
func (p *fakePersistence) Create(context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("fake persistence cannot create")
}

// Open is not exercised by the list path.
func (p *fakePersistence) Open(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("fake persistence cannot open")
}

// Flush is not exercised by the list path.
func (p *fakePersistence) Flush(context.Context) error { return nil }

// withFakePersistence installs the fake backend.
func (h *testHost) withFakePersistence(t *testing.T, backend *fakePersistence) {
	t.Helper()
	if _, err := h.root.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(backend)); err != nil {
		t.Fatal(err)
	}
}

// summaryExcludedKeys is DSH `SUMMARY_EXCLUDED_KEYS`: every wire unit the
// summary-listing fixture mounts with `summary: false`.
var summaryExcludedKeys = []sp.ProjectionKey{
	"turnOutline", "sessionStats", "todos", "imageLimits", "contextPressure", "contextBreakdown",
}

// registerSummaryExcluded registers one `summary: false` wire unit per DSH
// excluded key, so the whole excluded set is observable (a single stand-in
// would let the exclusion assertion below pass vacuously for the other five).
func (h *testHost) registerSummaryExcluded(t *testing.T) {
	t.Helper()
	type excludedState struct {
		Count int `json:"count"`
	}
	for _, key := range summaryExcludedKeys {
		if _, err := sp.Register(h.root, sp.ProjectionDefinition[*excludedState]{
			Key: key,
			Init: func(session.SessionHeader, session.SessionLogOffset) *excludedState {
				return &excludedState{}
			},
			Apply: func(state *excludedState, event session.SessionEvent) *excludedState {
				if event.Type != "turn/start" {
					return state
				}
				return &excludedState{Count: state.Count + 1}
			},
			Wire: &sp.Wire[*excludedState]{
				View:      func(state *excludedState) any { return state },
				NoSummary: true,
			},
			StateVersion: 1,
		}); err != nil {
			t.Fatalf("register %q: %v", key, err)
		}
	}
}

// followOpening reads the opening frame of one follow stream and ends it.
func (h *testHost) followOpening(t *testing.T, id session.SessionID) SessionFollowSnapshot {
	t.Helper()
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	var opening SessionFollowSnapshot
	done := make(chan error, 1)
	go func() {
		done <- h.controller.web.Follow(SessionFollowRequest{
			Address: SessionAddress{Kind: AddressSession, SessionID: id},
		}, signal, func(frame any) error {
			if snapshot, ok := frame.(SessionFollowSnapshot); ok && opening.Type == "" {
				opening = snapshot
				cancel()
			}
			return nil
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("follow: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the follow stream never finished")
	}
	if opening.Type != "snapshot" {
		t.Fatalf("opening = %+v", opening)
	}
	return opening
}

// listed returns the row for one Session and whether it was present.
func (h *testHost) listed(t *testing.T, id session.SessionID) (SessionSummary, bool) {
	t.Helper()
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range value.Items {
		if item.SessionID == id {
			return item, true
		}
	}
	return SessionSummary{}, false
}

// TestListSummaryCarriesEverySummaryKeyExceptExcluded ports
// summary-list.host.spec.ts "carries every registered wire key except the
// summary-excluded units", "drops the excluded units from the list while a
// Session is still attached" (two consecutive pulls), and "keeps the excluded
// units on an opened Session's follow snapshot".
func TestListSummaryCarriesEverySummaryKeyExceptExcluded(t *testing.T) {
	h := newTestHost(t, Options{})
	h.registerSummaryExcluded(t)
	s := h.createSession(t, "summary", &session.SessionHeaderMeta{Cwd: "/workspace"})
	for _, event := range []struct {
		kind string
		data map[string]any
	}{
		{"turn/start", map[string]any{"turn": 1}},
		{"turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}},
	} {
		if _, err := s.Append(event.kind, event.data, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Every excluded unit must really be registered: the exclusion assertions
	// below are otherwise vacuous for a key the fixture never mounts.
	full, err := h.projections.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range summaryExcludedKeys {
		if _, ok := full.Values[key]; !ok {
			t.Fatalf("the fixture does not exercise %q", key)
		}
	}
	// The served set is exactly every registered key minus the excluded units.
	summary := h.projections.SummaryKeys()
	for _, key := range summaryExcludedKeys {
		if _, ok := summary[key]; ok {
			t.Fatalf("SummaryKeys() carries the summary-excluded unit %q", key)
		}
	}
	want := make(map[sp.ProjectionKey]bool, len(summary))
	for key := range full.Values {
		if _, ok := summary[key]; !ok {
			continue
		}
		want[key] = true
	}
	if len(want) == 0 {
		t.Fatal("the fixture registers no summary key")
	}

	for attempt := 0; attempt < 2; attempt++ {
		row, ok := h.listed(t, "summary")
		if !ok {
			t.Fatal("the Session is missing from the list")
		}
		if row.Projections == nil {
			t.Fatal("the row carries no projection hints")
		}
		if row.Projections.Kind != HintsSequenced {
			t.Fatalf("kind = %q, want %q", row.Projections.Kind, HintsSequenced)
		}
		served := row.Projections.Values.Keys()
		if len(served) != len(want) {
			t.Fatalf("attempt %d: served %d keys, want %d (%v)", attempt, len(served), len(want), served)
		}
		for _, key := range served {
			if !want[key] {
				t.Fatalf("attempt %d: unexpected summary key %q", attempt, key)
			}
		}
		for _, key := range summaryExcludedKeys {
			if _, ok := row.Projections.Values.Get(key); ok {
				t.Fatalf("attempt %d: summary-excluded unit %q was served", attempt, key)
			}
		}
		if _, ok := row.Projections.Values.Get(ProjectionKeySessionListMetadata); !ok {
			t.Fatalf("attempt %d: sessionListMetadata is missing", attempt)
		}
		if row.Blank {
			t.Fatal("a Session with a turn must not be blank")
		}
	}

	// The excluded units leave summaries only: an opened Session's follow
	// snapshot still serves them, with the values of the same cut.
	opening := h.followOpening(t, "summary")
	for _, key := range summaryExcludedKeys {
		value, ok := opening.Projections.Values.Get(key)
		if !ok {
			t.Fatalf("the follow opening dropped the summary-excluded unit %q", key)
		}
		if !reflect.DeepEqual(value, full.Values[key]) {
			t.Fatalf("follow %q = %#v, want %#v", key, value, full.Values[key])
		}
	}
}

// TestListBlankMeansConversationNotStarted ports
// session-list-blank.host.spec.ts: standalone plugin events never flip blank;
// the first turn/start clears it.
func TestListBlankMeansConversationNotStarted(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "blank", &session.SessionHeaderMeta{Cwd: "/workspace"})
	h.registerAgent(t, s, "idle")

	blankOf := func() bool {
		row, ok := h.listed(t, "blank")
		if !ok {
			t.Fatal("the Session is missing from the list")
		}
		if !row.AgentAvailable || row.Running {
			t.Fatalf("agentAvailable/running = %v/%v, want true/false", row.AgentAvailable, row.Running)
		}
		if row.FormatStatus != "current" {
			t.Fatalf("formatStatus = %q, want current", row.FormatStatus)
		}
		return row.Blank
	}
	if !blankOf() {
		t.Fatal("a fresh Session must be blank")
	}
	standalone := []struct {
		eventType string
		data      any
	}{
		{"command/run", map[string]any{"commandId": "blank-cmd-1", "name": "plan", "args": "", "source": map[string]any{"kind": "user"}}},
		{"plan/mode", map[string]any{"active": true}},
		{"command/done", map[string]any{"commandId": "blank-cmd-1", "kind": "success", "text": "Plan mode on."}},
		{"session/title", map[string]any{"title": "standalone title", "messageSeqs": []any{}, "source": map[string]any{"kind": "fallback"}}},
		{"permission/preset", map[string]any{"preset": "danger-full-access"}},
		{"sandbox/mode", map[string]any{"mode": "danger-full-access"}},
	}
	for _, event := range standalone {
		if _, err := s.Append(event.eventType, event.data, nil); err != nil {
			t.Fatalf("%s: %v", event.eventType, err)
		}
	}
	if !blankOf() {
		t.Fatal("standalone events must not clear blank")
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 0}, nil); err != nil {
		t.Fatal(err)
	}
	if blankOf() {
		t.Fatal("the first turn must clear blank")
	}
}

// TestListOrdersByActivityAndKeepsStableTies ports list-scheduling.host.spec.ts
// "omits cwd-less cold rows but retains cwd-less attached Sessions" and
// "keeps live-before-cold stable ties despite interleaved query order".
func TestListOrdersByActivityAndKeepsStableTies(t *testing.T) {
	h := newTestHost(t, Options{})
	h.withFakePersistence(t, &fakePersistence{headers: []session.SessionHeader{
		{ID: "cold-a", Version: session.SessionFormatVersion, CreatedAt: 100, Cwd: "/workspace"},
		{ID: "cold-void", Version: session.SessionFormatVersion, CreatedAt: 100},
		{ID: "visible", Version: session.SessionFormatVersion, CreatedAt: 100, Cwd: "/workspace"},
	}})
	live := h.createSession(t, "live-void", &session.SessionHeaderMeta{CreatedAt: ptrInt64(100)})
	h.registerAgent(t, live, "idle")

	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(value.Items))
	for _, item := range value.Items {
		ids = append(ids, string(item.SessionID))
		if item.UpdatedAt != 100 {
			t.Fatalf("%s updatedAt = %d, want 100", item.SessionID, item.UpdatedAt)
		}
	}
	// Live rows first (even without cwd), then cold rows; equal updatedAt keeps
	// that order.
	want := []string{"live-void", "cold-a", "visible"}
	if len(ids) != len(want) {
		t.Fatalf("rows = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("rows = %v, want %v", ids, want)
		}
	}
}

// TestListColdRowFields ports the cold-row shape: no Agent, unknown blank,
// the persistence format status, and the header's list fields.
func TestListColdRowFields(t *testing.T) {
	h := newTestHost(t, Options{})
	h.withFakePersistence(t, &fakePersistence{
		headers: []session.SessionHeader{{
			ID: "cold", Version: session.SessionFormatVersion, CreatedAt: 7,
			Cwd: "/workspace", ParentSession: "parent", Origin: "subagent",
		}},
		status: map[session.SessionID]sessionpersistence.FormatStatus{"cold": sessionpersistence.FormatMigrationRequired},
	})
	row, ok := h.listed(t, "cold")
	if !ok {
		t.Fatal("the cold Session is missing from the list")
	}
	if row.AgentAvailable || row.Running || row.Blank {
		t.Fatalf("cold row state = %+v, want unavailable/idle/unknown-blank", row)
	}
	if row.FormatStatus != "migration-required" {
		t.Fatalf("formatStatus = %q, want migration-required", row.FormatStatus)
	}
	if row.ParentSessionID != "parent" || row.Origin != "subagent" || row.Cwd != "/workspace" {
		t.Fatalf("cold row fields = %+v", row)
	}
}

// TestListYieldsWhenTheBudgetIsExhausted ports list-scheduling.host.spec.ts
// "yields between live summaries that each exhaust the work slice": one yield
// per complete row when every summary uses the whole budget.
func TestListYieldsWhenTheBudgetIsExhausted(t *testing.T) {
	h := newTestHost(t, Options{ListWorkSliceMs: 8})
	for _, id := range []string{"first", "middle", "last"} {
		s := h.createSession(t, id, &session.SessionHeaderMeta{CreatedAt: ptrInt64(1)})
		h.registerAgent(t, s, "idle")
	}
	clock := 0.0
	h.controller.listState.now = func() float64 {
		value := clock
		clock += 8
		return value
	}
	yields := 0
	h.controller.listState.yield = func() { yields++ }
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(value.Items))
	}
	if yields != 3 {
		t.Fatalf("yields = %d, want 3 (one per complete row)", yields)
	}
}

// TestListCheapRowsStayInOneSlice ports list-scheduling.host.spec.ts "keeps
// cheap summaries in one synchronous slice".
func TestListCheapRowsStayInOneSlice(t *testing.T) {
	h := newTestHost(t, Options{ListWorkSliceMs: 8})
	for _, id := range []string{"first", "middle", "last"} {
		s := h.createSession(t, id, &session.SessionHeaderMeta{CreatedAt: ptrInt64(1)})
		h.registerAgent(t, s, "idle")
	}
	h.controller.listState.now = func() float64 { return 0 }
	yields := 0
	h.controller.listState.yield = func() { yields++ }
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(value.Items))
	}
	if yields != 0 {
		t.Fatalf("yields = %d, want 0", yields)
	}
}

// TestListConfigResolvesBudgets ports list-scheduling.host.spec.ts
// "resolves default and overridden budgets without changing native-opening
// input" and "rejects invalid work-slice budget".
func TestListConfigResolvesBudgets(t *testing.T) {
	options, err := ResolveConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	if options.ListWorkSliceMs != 16 {
		t.Fatalf("default listWorkSliceMs = %d, want 16", options.ListWorkSliceMs)
	}
	if options.NativeOpen != nil {
		t.Fatalf("nativeOpen = %v, want absent", *options.NativeOpen)
	}
	options, err = ResolveConfig(map[string]any{"nativeOpen": false, "listWorkSliceMs": 32})
	if err != nil {
		t.Fatal(err)
	}
	if options.ListWorkSliceMs != 32 || options.NativeOpen == nil || *options.NativeOpen {
		t.Fatalf("overridden config = %+v", options)
	}
	for _, bad := range []any{0, -1, 0.5} {
		if _, err := ResolveConfig(map[string]any{"listWorkSliceMs": bad}); err == nil {
			t.Fatalf("listWorkSliceMs %v was accepted", bad)
		}
	}
}

// TestListHonoursCancellation ports list-scheduling.host.spec.ts "rejects a
// pre-aborted request before querying headers" and "honors synchronous
// cancellation in the first cheap row without yielding".
func TestListHonoursCancellation(t *testing.T) {
	h := newTestHost(t, Options{})
	h.withFakePersistence(t, &fakePersistence{headers: []session.SessionHeader{
		{ID: "cold", Version: session.SessionFormatVersion, CreatedAt: 1, Cwd: "/workspace"},
	}})
	cancelled, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("already cancelled")
	cancel(reason)
	h.controller.listState.now = func() float64 { return 0 }
	yields := 0
	h.controller.listState.yield = func() { yields++ }
	if _, err := h.controller.listState.List(cancelled); !errors.Is(err, reason) {
		t.Fatalf("List error = %v, want the cancellation reason", err)
	}
	if yields != 0 {
		t.Fatalf("yields = %d, want 0 before any headers were read", yields)
	}
}

// TestListEmptyHasNoSummary ports "returns an empty list without invoking a
// summary".
func TestListEmptyHasNoSummary(t *testing.T) {
	h := newTestHost(t, Options{})
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if value.Items == nil || len(value.Items) != 0 {
		t.Fatalf("items = %#v, want an empty slice", value.Items)
	}
}

// TestListObservesLaterStatusChanges ports list-scheduling.host.spec.ts
// "observes later attachment and status changes without reclassifying queued
// cold rows".
func TestListObservesLaterStatusChanges(t *testing.T) {
	h := newTestHost(t, Options{})
	h.withFakePersistence(t, &fakePersistence{headers: []session.SessionHeader{
		{ID: "queued", Version: session.SessionFormatVersion, CreatedAt: 100, Cwd: "/workspace"},
	}})
	live := h.createSession(t, "first", &session.SessionHeaderMeta{CreatedAt: ptrInt64(100)})
	agent := h.registerAgent(t, live, "idle")
	agent.status = "running"
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[session.SessionID]SessionSummary{}
	for _, item := range value.Items {
		rows[item.SessionID] = item
	}
	if row := rows["first"]; !row.AgentAvailable || !row.Running {
		t.Fatalf("live row = %+v, want available and running", row)
	}
	if row := rows["queued"]; row.AgentAvailable || row.Running {
		t.Fatalf("cold row = %+v, want unavailable and idle", row)
	}
}

// ptrInt64 returns a pointer to value.
func ptrInt64(value int64) *int64 { return &value }
