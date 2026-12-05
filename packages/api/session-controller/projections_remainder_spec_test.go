// Port of the remaining cases of tests/session-projections.host.spec.ts (the
// first four live in projection_block_spec_test.go):
//
//	"keeps the v0 numeric seed cut on the wire while logical headers expose
//	 only lineage"
//	"tracks pending and used model selections across repeated request headers"
//	"removes claimed steering from the pending Inbox projection immediately"
//	"publishes the attachments imageLimits as a constant unit while both seams
//	 are composed" (the control-stream half)
//	(not ported: "serves no block when the composition has no projection
//	 registry" — the Go query engine and the controller both require the
//	 registry, so no such composition exists; PARITY)
//	"never exposes a host-only unit through history, listing, or push frames"
//	"lists the latest preset selected by a blank Session instead of its
//	 creation preset"
//	"serves the summary projection hints from the cache with zero log loads"
//	"keeps persisted host-only state out of a cold session.list response"
//	"lists a forked Session's cached title after a Host restart without
//	 opening its body"
//	"cold rows without a cache plugin (or without a stored row) just lack the
//	 column"
//	"broadcasts one frame per event listing changed views in registration
//	 order and skips same-reference applies"
//	"streams one observeProjections change per event for the observed Session
//	 only"

package sessioncontroller

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	aagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
)

// sc3Header is the seeded-child header the v0 wire case asserts: version, id,
// createdAt, cwd, parentSession and isSeeded, with no seed-length field.
func sc3SeededChild(t *testing.T, h *testHost) *session.Session {
	t.Helper()
	parent := h.createSession(t, "wire-seed-parent", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := parent.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	inherited := session.SessionLogOffset(parent.Seq())
	child, err := h.sessions.Create(h.root, "wire-seed-child", &session.CreateSessionOptions{
		Seed:                parent.SnapshotEvents(0, -1),
		InheritedEventCount: &inherited,
		Meta: &session.SessionHeaderMeta{
			Cwd: "/workspace", ParentSession: parent.ID(), IsSeeded: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return child
}

// TestProjectionSeededHeaderExposesOnlyLineage ports "keeps the v0 numeric seed
// cut on the wire while logical headers expose only lineage": the opening header
// carries the lineage fields and never the seed length.
func TestProjectionSeededHeaderExposesOnlyLineage(t *testing.T) {
	h := newTestHost(t, Options{})
	child := sc3SeededChild(t, h)
	opening := h.followOpening(t, child.ID())
	encoded := jsonOf(t, opening.Header)
	if strings.Contains(encoded, "seedLength") {
		t.Fatalf("header = %s, want no seedLength", encoded)
	}
	want := map[string]any{
		"version":       float64(session.SessionFormatVersion),
		"id":            "wire-seed-child",
		"createdAt":     float64(child.Header().CreatedAt),
		"cwd":           "/workspace",
		"parentSession": "wire-seed-parent",
		"isSeeded":      true,
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(encoded), &got); err != nil {
		t.Fatal(err)
	}
	for key, value := range want {
		if !reflect.DeepEqual(got[key], value) {
			t.Fatalf("header[%q] = %#v, want %#v (header %s)", key, got[key], value, encoded)
		}
	}
}

// sc3RegisterModelSelection registers the agent package's model-selection unit.
func sc3RegisterModelSelection(t *testing.T, h *testHost) *sp.ProjectionHandle[*aagent.ModelSelectionProjectionState] {
	t.Helper()
	handle, err := sp.Register(h.root, aagent.ModelSelectionProjectionDefinition())
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

// TestProjectionTracksPendingAndUsedModelSelections ports "tracks pending and
// used model selections across repeated request headers": a repeated
// `model/selection` keeps one pending choice, repeated headers retire it, and a
// header naming the pending selection makes it both last used and next.
//
// PARITY: the Go wire names the pending choice `pending` where DSH writes
// `next`; the state itself is the same three fields.
func TestProjectionTracksPendingAndUsedModelSelections(t *testing.T) {
	h := newTestHost(t, Options{})
	handle := sc3RegisterModelSelection(t, h)
	s := h.createSession(t, "model-selection", &session.SessionHeaderMeta{Cwd: "/workspace"})
	selected := map[string]any{"provider": "p", "model": "next"}
	for i := 0; i < 2; i++ {
		if _, err := s.Append(aagent.EventModelSelection, selected, nil); err != nil {
			t.Fatal(err)
		}
	}
	used := map[string]any{"header": map[string]any{"config": map[string]any{"provider": "p", "model": "used"}}, "reason": "initial"}
	for i := 0; i < 2; i++ {
		if _, err := s.Append(session.EventRequestHeader, used, nil); err != nil {
			t.Fatal(err)
		}
	}
	state := handle.StateOf(s)
	if state == nil || state.LastUsed == nil || state.LastUsed.Model != "used" {
		t.Fatalf("lastUsed = %#v", state)
	}
	if state.Pending == nil || state.Pending.Model != "next" {
		t.Fatalf("pending = %#v", state.Pending)
	}

	if _, err := s.Append(session.EventRequestHeader, map[string]any{
		"header": map[string]any{"config": selected}, "reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	settled := handle.StateOf(s)
	if settled == nil || settled.LastUsed == nil || settled.LastUsed.Model != "next" {
		t.Fatalf("settled lastUsed = %#v", settled)
	}
	// `next` is `pending ?? lastUsed`: the header retired the pending choice.
	if settled.Pending != nil && settled.Pending.Model != "next" {
		t.Fatalf("settled pending = %#v", settled.Pending)
	}
}

// TestProjectionClaimedSteeringLeavesTheInbox ports "removes claimed steering
// from the pending Inbox projection immediately": a claimed NextStep message
// leaves the projected Inbox before its `user/message` event lands, and a
// rejected pre-step never re-enters it.
func TestProjectionClaimedSteeringLeavesTheInbox(t *testing.T) {
	h := newLoopHost(t, testImageLimits, nil)
	created, err := h.loop.Create("session-projections-steering", nil, &session.SessionHeaderMeta{Cwd: "/workspace"})
	if err != nil {
		t.Fatal(err)
	}
	steering := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("apply this now")},
		llm.MessageSource{Kind: llm.SourceUser})
	if err := created.Inbox().Append(aagent.NextStep, steering); err != nil {
		t.Fatal(err)
	}
	if _, err := h.loop.Claim(created, aagent.NextStep, 1); err != nil {
		t.Fatal(err)
	}
	during := h.followOpening(t, created.ID())
	if !sc3InboxEmpty(t, during) {
		t.Fatalf("during = %s", sc3InboxJSON(t, during))
	}

	if _, err := created.Session().Append(session.EventUserMessage, steering, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	settled := h.followOpening(t, created.ID())
	if !sc3InboxEmpty(t, settled) {
		t.Fatalf("settled = %s", sc3InboxJSON(t, settled))
	}

	rejected := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("reject this pre-step")},
		llm.MessageSource{Kind: llm.SourceUser})
	if _, err := created.Session().Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if err := created.Inbox().Append(aagent.NextStep, rejected); err != nil {
		t.Fatal(err)
	}
	if _, err := h.loop.Claim(created, aagent.NextStep, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := created.Session().Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "blocked"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	closed := h.followOpening(t, created.ID())
	if !sc3InboxEmpty(t, closed) {
		t.Fatalf("closed = %s", sc3InboxJSON(t, closed))
	}
}

// sc3InboxEmpty reports whether the opening's Inbox unit holds two empty lists.
func sc3InboxEmpty(t *testing.T, opening SessionFollowSnapshot) bool {
	t.Helper()
	value, ok := opening.Projections.Values.Get(aagent.InboxProjectionKey)
	if !ok {
		return false
	}
	encoded := jsonOf(t, value)
	return strings.Contains(encoded, `"next-turn":[]`) && strings.Contains(encoded, `"next-step":[]`)
}

// sc3InboxJSON renders the opening's Inbox unit.
func sc3InboxJSON(t *testing.T, opening SessionFollowSnapshot) string {
	t.Helper()
	value, _ := opening.Projections.Values.Get(aagent.InboxProjectionKey)
	return jsonOf(t, value)
}

// TestProjectionImageLimitsNeverBroadcasts ports "publishes the attachments
// imageLimits as a constant unit while both seams are composed" (the
// control-stream half): the constant unit is never pushed, so one user message
// produces exactly the list-metadata replacement.
func TestProjectionImageLimitsNeverBroadcasts(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "constant-unit", &session.SessionHeaderMeta{Cwd: "/workspace"})
	reader := openControl(t, h.controller.control)
	if _, ok := reader.next(t).(SessionControlBaselineFrame); !ok {
		t.Fatal("the generation did not open with a baseline")
	}
	sc2SeedUserMessages(t, s, 0, 1)
	frame, ok := reader.next(t).(SessionControlProjectionFrame)
	if !ok {
		t.Fatal("the change was not a projection frame")
	}
	for _, change := range frame.Changes {
		if change.Key == ProjectionKeyImageLimits {
			t.Fatalf("the constant unit was pushed: %+v", frame.Changes)
		}
	}
	found := false
	for _, change := range frame.Changes {
		if change.Key == ProjectionKeySessionListMetadata {
			found = true
		}
	}
	if !found {
		t.Fatalf("changes = %+v, want the Session-list metadata", frame.Changes)
	}
	// Nothing else follows the one event.
	select {
	case extra := <-reader.frames:
		t.Fatalf("unexpected frame %#v", extra)
	case <-time.After(200 * time.Millisecond):
	}
}

// sc3RegisterHostOnly registers a unit with no wire face: it folds but never
// reaches a client surface.
func sc3RegisterHostOnly(t *testing.T, h *testHost) {
	t.Helper()
	if _, err := sp.Register(h.root, sp.ProjectionDefinition[int]{
		Key:          "test/internal-count",
		Init:         func(session.SessionHeader, session.SessionLogOffset) int { return 0 },
		Apply:        func(state int, _ session.SessionEvent) int { return state + 1 },
		StateVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestProjectionHostOnlyUnitStaysOutOfEverySurface ports "never exposes a
// host-only unit through history, listing, or push frames".
func TestProjectionHostOnlyUnitStaysOutOfEverySurface(t *testing.T) {
	h := newTestHost(t, Options{})
	sc3RegisterHostOnly(t, h)
	s := h.createSession(t, "host-only", &session.SessionHeaderMeta{Cwd: "/workspace"})
	reader := openControl(t, h.controller.control)
	baseline, ok := reader.next(t).(SessionControlBaselineFrame)
	if !ok {
		t.Fatal("the generation did not open with a baseline")
	}
	block, _ := baseline.Value.Projections.Get("host-only")
	if _, present := block.Values.Get("test/internal-count"); present {
		t.Fatalf("the baseline carried the host-only unit: %v", block.Values.Keys())
	}

	sc2SeedUserMessages(t, s, 0, 1)
	frame, ok := reader.next(t).(SessionControlProjectionFrame)
	if !ok {
		t.Fatal("the change was not a projection frame")
	}
	for _, change := range frame.Changes {
		if change.Key == "test/internal-count" {
			t.Fatalf("the push carried the host-only unit: %+v", frame.Changes)
		}
	}

	opening := h.followOpening(t, "host-only")
	if _, present := opening.Projections.Values.Get("test/internal-count"); present {
		t.Fatalf("the history carried the host-only unit: %v", opening.Projections.Values.Keys())
	}
	row, found := h.listed(t, "host-only")
	if !found {
		t.Fatal("the Session was not listed")
	}
	if row.Projections != nil {
		if _, present := row.Projections.Values.Get("test/internal-count"); present {
			t.Fatalf("the listing carried the host-only unit: %v", row.Projections.Values.Keys())
		}
	}
}

// TestProjectionListServesTheLatestPreset ports "lists the latest preset
// selected by a blank Session instead of its creation preset".
func TestProjectionListServesTheLatestPreset(t *testing.T) {
	h := newTestHost(t, Options{})
	if _, err := sp.Register(h.root, agentpresetregistry.AgentPresetProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	s := h.createSession(t, "preset-list", &session.SessionHeaderMeta{Cwd: "/workspace", AgentPreset: "standard"})
	if _, err := s.Append("agent-preset/selected", map[string]any{"agentPreset": "minimal"}, nil); err != nil {
		t.Fatal(err)
	}
	row, ok := h.listed(t, "preset-list")
	if !ok || row.Projections == nil {
		t.Fatalf("row = %#v", row)
	}
	value, found := row.Projections.Values.Get(agentpresetregistry.ProjectionKey)
	if !found || jsonOf(t, value) != `"minimal"` {
		t.Fatalf("agentPreset = %#v", value)
	}
}

// sc3KeyRecordingCache is the scripted projection cache that records the key
// selection the listing asks for.
type sc3KeyRecordingCache struct {
	keys   sp.ProjectionKeySelection
	answer func(session.SessionHeader) (sp.ProjectionSnapshot, bool)
}

func (c *sc3KeyRecordingCache) CachedSnapshot(
	header session.SessionHeader, keys sp.ProjectionKeySelection,
) (sp.ProjectionSnapshot, bool, error) {
	c.keys = keys
	if c.answer == nil {
		return sp.ProjectionSnapshot{}, false, nil
	}
	snapshot, found := c.answer(header)
	return snapshot, found, nil
}

func (c *sc3KeyRecordingCache) CachedPredecessorTitle(session.SessionHeader) (sp.ProjectionSnapshot, bool, error) {
	return sp.ProjectionSnapshot{}, false, nil
}

// TestProjectionListServesCachedHintsWithZeroLogLoads ports "serves the summary
// projection hints from the cache with zero log loads": the cold branch asks
// the registry for its own summary set and never opens the body.
func TestProjectionListServesCachedHintsWithZeroLogLoads(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-cold-listing", 5, func(header *session.SessionHeader) {
		header.Cwd = "/tmp"
	}), nil)
	cache := &sc3KeyRecordingCache{answer: func(header session.SessionHeader) (sp.ProjectionSnapshot, bool) {
		if header.ID != "session-cold-listing" || header.CreatedAt != 5 {
			return sp.ProjectionSnapshot{}, false
		}
		return sp.ProjectionSnapshot{AsOfSeq: 7, Values: sp.SessionProjectionValues{
			"test/last-user":      &sc2LastUserState{Text: "cached"},
			"sessionListMetadata": sessionquery.SessionListMetadata{Blank: false, LastPromptAt: int64Ptr(6)},
			"title":               "Cached title",
		}}, true
	}}
	h.controller.listState.projectionCache = cache
	row, ok := h.listed(t, "session-cold-listing")
	if !ok || row.Projections == nil {
		t.Fatalf("row = %#v", row)
	}
	if row.Projections.Kind != HintsCached || row.Projections.AsOfSeq != 7 {
		t.Fatalf("hints = %#v", row.Projections)
	}
	if _, found := row.Projections.Values.Get("title"); !found {
		t.Fatalf("cached values = %v", row.Projections.Values.Keys())
	}
	// The cold branch hands over the registry's own summary set.
	if cache.keys == nil || reflect.ValueOf(cache.keys).Pointer() !=
		reflect.ValueOf(h.projections.SummaryKeys()).Pointer() {
		t.Fatalf("the cache received a fresh selection %v", cache.keys)
	}
	if _, statNs, opens, _, _ := store.calls(); statNs != 0 || opens != 0 {
		t.Fatalf("extra storage reads = stat %d open %d", statNs, opens)
	}
}

// TestProjectionListKeepsCachedHostOnlyStateOutOfTheRow ports "keeps persisted
// host-only state out of a cold session.list response": the persisted cache
// folds the unit but the listing only serves summary keys.
func TestProjectionListKeepsCachedHostOnlyStateOutOfTheRow(t *testing.T) {
	root := t.TempDir()
	first, h := sc3CacheHost(t, root)
	secret := "private prompt text from the cache"
	id := session.SessionID("session-cold-host-state")
	owner, err := first.Plugin(seamPlugin{name: "cache-owner", provide: func(ctx cordis.Context) error {
		created, err := sessionsOf(ctx).Create(ctx, id, &session.CreateSessionOptions{
			Meta: &session.SessionHeaderMeta{Cwd: "/workspace", CreatedAt: int64Ptr(5)},
		})
		if err != nil {
			return err
		}
		s := created
		if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
			return err
		}
		_, err = s.Append(session.EventUserMessage, map[string]any{
			"id": "secret-message", "role": "user",
			"content": []any{map[string]any{"type": "text", "text": secret}},
			"source":  map[string]any{"kind": "user"},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		return err
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	live, _ := h.sessions.Get(id)
	if live == nil {
		t.Fatal("the Session was not created")
	}
	if err := h.cache.Write(context.Background(), live); err != nil {
		t.Fatal(err)
	}
	header := live.Header()
	document, err := os.ReadFile(filepath.Join(root, "session_projcache", "sessions", string(id)+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(document), secret) {
		t.Fatalf("the cache document does not hold the host-only unit: %s", document)
	}
	if err := owner.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, live := h.sessions.Get(id); live {
		t.Fatal("the owner disposal left the Session attached")
	}
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.put(header, nil)
	h.controller.listState.projectionCache = h.cache

	row, ok := h.listed(t, id)
	if !ok || row.Projections == nil {
		t.Fatalf("row = %#v", row)
	}
	if encoded := jsonOf(t, row); strings.Contains(encoded, secret) {
		t.Fatalf("the listing leaked the host-only state: %s", encoded)
	}
	if _, present := row.Projections.Values.Get("test/private-prompt"); present {
		t.Fatalf("values = %v", row.Projections.Values.Keys())
	}
	metadata, found := row.Projections.Values.Get(ProjectionKeySessionListMetadata)
	if !found || !strings.Contains(jsonOf(t, metadata), `"blank":false`) {
		t.Fatalf("metadata = %v", metadata)
	}
}

// cacheHost is the cache-backed fixture: the plain Host plus the persisted
// projection cache.
type cacheHost struct {
	*testHost
	cache *sessionprojectioncache.SessionProjectionCache
}

// sc3CacheHost composes one Host with the storage stack, the projection
// registry (plus a host-only unit) and the real projection cache.
func sc3CacheHost(t *testing.T, root string) (cordis.Context, *cacheHost) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, storage.Plugin{}, nil)
	mount(t, ctx, storagejson.Plugin{}, map[string]any{"root": root})
	mount(t, ctx, storagedomain.Plugin{}, map[string]any{"backend": "json"})
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sp.Plugin{}, nil)
	mount(t, ctx, &aagent.Plugin{}, nil)
	// The title unit only: the service would also schedule automatic titles,
	// whose extra event makes the fork prefix timing-dependent.
	if _, err := sp.Register(ctx, sessiontitle.TitleProjectionDefinition); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Register(ctx, sp.ProjectionDefinition[*string]{
		Key:  "test/private-prompt",
		Init: func(session.SessionHeader, session.SessionLogOffset) *string { return nil },
		Apply: func(state *string, event session.SessionEvent) *string {
			if event.Type != session.EventUserMessage {
				return state
			}
			data, err := session.DecodeData[struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}](event)
			if err != nil || len(data.Content) == 0 {
				return state
			}
			return &data.Content[0].Text
		},
		StateVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(&testAttachmentStore{limits: testImageLimits})); err != nil {
		t.Fatal(err)
	}
	engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Provide(); err != nil {
		t.Fatal(err)
	}
	mount(t, ctx, &sessionprojectioncache.Plugin{}, map[string]any{
		"writeEveryEvents": 100, "writeIntervalMs": 60_000,
	})
	controller, err := NewSessionController(ctx, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	if err != nil {
		t.Fatal(err)
	}
	h := &cacheHost{testHost: &testHost{root: ctx, controller: controller}}
	h.sessions, _ = cordis.Get(ctx, session.Key)
	h.projections, _ = cordis.Get(ctx, sp.Key)
	h.agents, _ = cordis.Get(ctx, aagent.Key)
	h.cache, _ = cordis.Get(ctx, sessionprojectioncache.Key)
	if h.sessions == nil || h.projections == nil || h.agents == nil || h.cache == nil {
		t.Fatal("the cache fixture services were not provided")
	}
	return ctx, h
}

// TestProjectionListServesAForkedCachedTitleAfterRestart ports "lists a forked
// Session's cached title after a Host restart without opening its body": the
// second process knows only the header and the cache record.
func TestProjectionListServesAForkedCachedTitleAfterRestart(t *testing.T) {
	root := t.TempDir()
	first, h := sc3CacheHost(t, root)
	id := session.SessionID("session-cold-fork")
	var promptTime int64
	owner, err := first.Plugin(seamPlugin{name: "fork-owner", provide: func(ctx cordis.Context) error {
		parent, err := sessionsOf(ctx).Create(ctx, "session-cold-fork-parent", &session.CreateSessionOptions{
			Meta: &session.SessionHeaderMeta{Cwd: "/workspace", CreatedAt: int64Ptr(5)},
		})
		if err != nil {
			return err
		}
		if _, err := parent.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
			return err
		}
		prompt, err := parent.Append(session.EventUserMessage, map[string]any{
			"id": "ancestor-prompt", "role": "user",
			"content": []any{map[string]any{"type": "text", "text": "ancestor prompt"}},
			"source":  map[string]any{"kind": "user"},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		if err != nil {
			return err
		}
		promptTime = prompt.Time
		if _, err := parent.Append("session/title", map[string]any{
			"title": "Forked title", "messageSeqs": []any{}, "source": map[string]any{"kind": "user"},
		}, nil); err != nil {
			return err
		}
		if _, err := parent.Append("turn/end", map[string]any{
			"turn": 1, "reason": map[string]any{"kind": "completed"},
		}, nil); err != nil {
			return err
		}
		_, err = sessionsOf(ctx).Fork(ctx, parent, nil, id)
		return err
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(id)
	if !ok || !child.Header().IsSeeded || child.InheritedEventCount() < 4 {
		t.Fatalf("child = %#v, want the seeded fork prefix", child)
	}
	if err := h.cache.Write(context.Background(), child); err != nil {
		t.Fatal(err)
	}
	header := child.Header()
	lastSeq := child.Seq() - 1
	if err := owner.Dispose(); err != nil {
		t.Fatal(err)
	}

	// The second process: persistence knows the header, the cache holds the
	// record, and nothing opens the log.
	_, second := sc3CacheHost(t, root)
	store := newSpecPersistence()
	provideScriptedPersistence(t, second.root, store)
	store.put(header, nil)
	second.controller.listState.projectionCache = second.cache
	row, found := second.listed(t, id)
	if !found {
		t.Fatal("the forked Session was not listed")
	}
	wantUpdated := header.CreatedAt
	if promptTime > wantUpdated {
		wantUpdated = promptTime
	}
	if row.Blank || row.UpdatedAt != wantUpdated {
		t.Fatalf("row = %#v, want updatedAt %d", row, wantUpdated)
	}
	if row.Projections == nil || row.Projections.Kind != HintsCached || row.Projections.AsOfSeq != int(lastSeq) {
		t.Fatalf("projections = %#v", row.Projections)
	}
	title, present := row.Projections.Values.Get("title")
	if !present || jsonOf(t, title) != `"Forked title"` {
		t.Fatalf("title = %v", title)
	}
	metadata, present := row.Projections.Values.Get(ProjectionKeySessionListMetadata)
	if !present || !strings.Contains(jsonOf(t, metadata), `"blank":false`) {
		t.Fatalf("metadata = %v", metadata)
	}
	if _, statNs, opens, _, _ := store.calls(); statNs != 0 || opens != 0 {
		t.Fatalf("the cold fork listing read the body: stat %d open %d", statNs, opens)
	}
}

// TestProjectionColdRowsWithoutACacheLackTheColumn ports "cold rows without a
// cache plugin (or without a stored row) just lack the column".
func TestProjectionColdRowsWithoutACacheLackTheColumn(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-cold-uncached", 5, func(header *session.SessionHeader) {
		header.Cwd = "/tmp"
	}), nil)
	row, ok := h.listed(t, "session-cold-uncached")
	if !ok {
		t.Fatal("the cold Session was not listed")
	}
	if row.Projections != nil {
		t.Fatalf("row = %#v, want no projections column", row)
	}
}

// TestProjectionControlBroadcastsOneFramePerEvent ports "broadcasts one frame
// per event listing changed views in registration order and skips
// same-reference applies": each event produces one frame, keys follow
// registration order, and a unit whose folded state identity did not change is
// absent.
func TestProjectionControlBroadcastsOneFramePerEvent(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2RegisterLastUser(t, h)
	s := h.createSession(t, "control-frames", &session.SessionHeaderMeta{Cwd: "/workspace"})
	reader := openControl(t, h.controller.control)
	reader.next(t)
	sc2SeedUserMessages(t, s, 0, 1)
	first, ok := reader.next(t).(SessionControlProjectionFrame)
	if !ok || first.Seq != 0 {
		t.Fatalf("first frame = %#v", first)
	}
	if len(first.Changes) < 2 {
		t.Fatalf("first frame changes = %+v", first.Changes)
	}
	sc3AssertRegistrationOrder(t, h, first.Changes)
	if got := jsonOf(t, sc3ChangeOf(t, first.Changes, "test/last-user")); got != `{"text":"m0"}` {
		t.Fatalf("last-user = %s", got)
	}
	if got := jsonOf(t, sc3ChangeOf(t, first.Changes, ProjectionKeySessionListMetadata)); !strings.Contains(got, `"blank":true`) {
		t.Fatalf("metadata = %s", got)
	}

	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	second, ok := reader.next(t).(SessionControlProjectionFrame)
	if !ok || second.Seq != 1 {
		t.Fatalf("second frame = %#v", second)
	}
	for _, change := range second.Changes {
		if change.Key == "test/last-user" {
			t.Fatalf("an unchanged unit was pushed: %+v", second.Changes)
		}
	}
	if _, present := sc3TryChange(second.Changes, ProjectionKeySessionListMetadata); !present {
		t.Fatalf("second frame changes = %+v", second.Changes)
	}
	if got := jsonOf(t, sc3ChangeOf(t, second.Changes, ProjectionKeySessionListMetadata)); !strings.Contains(got, `"blank":false`) {
		t.Fatalf("metadata = %s", got)
	}

	sc2SeedUserMessages(t, s, 1, 1)
	third, ok := reader.next(t).(SessionControlProjectionFrame)
	if !ok || third.Seq != 2 {
		t.Fatalf("third frame = %#v", third)
	}
	if len(third.Changes) < 1 {
		t.Fatalf("third frame changes = %+v", third.Changes)
	}
	if _, present := sc3TryChange(third.Changes, "test/last-user"); !present {
		t.Fatalf("third frame changes = %+v", third.Changes)
	}
	// The frame seq shares the tail block's vocabulary.
	tail := h.followOpening(t, "control-frames")
	if tail.Projections.AsOfSeq != third.Seq {
		t.Fatalf("asOfSeq = %d, want the last frame's seq %d", tail.Projections.AsOfSeq, third.Seq)
	}
}

// TestProjectionObserveStreamsOnlyTheObservedSession ports "streams one
// observeProjections change per event for the observed Session only".
func TestProjectionObserveStreamsOnlyTheObservedSession(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2RegisterLastUser(t, h)
	s := h.createSession(t, "observed", &session.SessionHeaderMeta{Cwd: "/workspace"})
	other := h.createSession(t, "unobserved", &session.SessionHeaderMeta{Cwd: "/workspace"})
	frames := make(chan SessionProjectionFrame, 8)
	signal, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- h.controller.history.ObserveProjections(SessionProjectionsRequest{SessionID: "observed"},
			signal, func(frame SessionProjectionFrame) error {
				frames <- frame
				return nil
			})
	}()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() { cancel(); <-done })
	}
	t.Cleanup(stop)
	ready := <-frames
	if ready.Type != "ready" {
		t.Fatalf("first frame = %#v, want ready", ready)
	}
	sc2SeedUserMessages(t, other, 0, 1)
	sc2SeedUserMessages(t, s, 0, 1)
	change := <-frames
	if change.Type != "projection" || change.Seq != 0 {
		t.Fatalf("change = %#v", change)
	}
	if len(change.Changes) < 2 {
		t.Fatalf("changes = %+v", change.Changes)
	}
	sc3AssertRegistrationOrder(t, h, change.Changes)
	stop()
}

// sc3TryChange reads one key's change from a frame.
func sc3TryChange(changes []SessionProjectionUpdateChange, key sp.ProjectionKey) (any, bool) {
	for _, change := range changes {
		if change.Key == key {
			return change.Val, true
		}
	}
	return nil, false
}

// sc3ChangeOf reads one key's change from a frame or fails.
func sc3ChangeOf(t *testing.T, changes []SessionProjectionUpdateChange, key sp.ProjectionKey) any {
	t.Helper()
	value, ok := sc3TryChange(changes, key)
	if !ok {
		t.Fatalf("changes = %+v, want a %q entry", changes, key)
	}
	return value
}

// sc3AssertRegistrationOrder asserts that the changed keys appear in the
// registry's registration order (DSH "listing changed views in registration
// order").
func sc3AssertRegistrationOrder(t *testing.T, h *testHost, changes []SessionProjectionUpdateChange) {
	t.Helper()
	order := h.projections.Keys()
	index := map[sp.ProjectionKey]int{}
	for i, key := range order {
		index[key] = i
	}
	previous := -1
	for _, change := range changes {
		position, known := index[change.Key]
		if !known {
			t.Fatalf("%q is not a registered unit (%v)", change.Key, order)
		}
		if position <= previous {
			t.Fatalf("changes = %+v are out of registration order %v", changes, order)
		}
		previous = position
	}
}
