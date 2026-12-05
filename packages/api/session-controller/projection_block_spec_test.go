// Port of tests/session-projections.host.spec.ts: the follow opening's
// projection block (watermark + unit values), the listing's projection column,
// and the disposal of a unit registration.
//
// Ported cases: "serves the unit value on the tail page with asOfSeq = last
// event seq", "returns a complete current replacement cut on each follow
// generation", "projects an empty log at cursor -1", "drops a disposed
// registration from subsequent tail pages (empty block, key absent)", "serves
// every summary wire value from the live registry", "computes every summary
// key for a live row without computing summary-excluded units", "carries list
// metadata and unavailable retry eligibility through registered summary keys",
// and "a throwing column read degrades that row, never the listing".
//
// Not ported yet (13 blocks): "keeps the v0 numeric seed cut on the wire"
// (needs a v0/v3 seeded fixture), "tracks pending and used model selections
// across repeated request headers" (`modelSelection` is the agent package's
// unit and its Go wire names `pending` where DSH says `next`), "removes
// claimed steering from the pending Inbox projection", "publishes the
// attachments imageLimits as a constant unit" (the control-stream broadcast
// half; the opening half is ported), "serves no block when the composition has
// no projection registry", "never exposes a host-only unit through history,
// listing, or push frames", "lists the latest preset selected by a blank
// Session", and the three projection-cache listing cases (they need the
// storage stack, the cache plugin, or a `sessionProjections.snapshot` seam).

package sessioncontroller

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// sc2LastUserState is the spec's `test/last-user` unit state.
type sc2LastUserState struct {
	Text string `json:"text"`
}

// sc2RegisterLastUser registers a whole-value unit folding the latest user/message
// text; nil before the first.
func sc2RegisterLastUser(t *testing.T, h *testHost) func() {
	t.Helper()
	handle, err := sp.Register(h.root, sp.ProjectionDefinition[*sc2LastUserState]{
		Key: "test/last-user",
		Init: func(session.SessionHeader, session.SessionLogOffset) *sc2LastUserState {
			var absent *sc2LastUserState
			return absent
		},
		Apply: func(state *sc2LastUserState, event session.SessionEvent) *sc2LastUserState {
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
			return &sc2LastUserState{Text: data.Content[0].Text}
		},
		StateVersion: 1,
		Wire: &sp.Wire[*sc2LastUserState]{
			View: func(state *sc2LastUserState) any { return state },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handle.Dispose
}

// sc2SeedUserMessages appends count user messages so the log has paginable
// message boundaries.
func sc2SeedUserMessages(t *testing.T, s *session.Session, first, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		text := fmt.Sprintf("m%d", first+i)
		if _, err := s.Append(session.EventUserMessage, map[string]any{
			"role": "user", "id": "msg-" + text,
			"content": []any{map[string]any{"type": "text", "text": text}},
			"source":  map[string]any{"kind": "user"},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			t.Fatal(err)
		}
	}
}

// sc2LastUserText reads the unit's value off one opening block.
func sc2LastUserText(t *testing.T, values SessionProjectionValues) (string, bool) {
	t.Helper()
	value, ok := values.Get("test/last-user")
	if !ok {
		return "", false
	}
	state, ok := value.(*sc2LastUserState)
	if !ok {
		t.Fatalf("test/last-user value = %#v", value)
	}
	if state == nil {
		return "", true
	}
	return state.Text, true
}

// TestProjectionTailBlockCarriesTheUnitWatermark ports "serves the unit value on
// the tail page with asOfSeq = last event seq": the block's watermark is the
// window tail, and the last served record carries it.
func TestProjectionTailBlockCarriesTheUnitWatermark(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2RegisterLastUser(t, h)
	s := h.createSession(t, "tail-block", &session.SessionHeaderMeta{Cwd: "/workspace"})
	sc2SeedUserMessages(t, s, 0, 3)
	opening := h.followOpening(t, "tail-block")
	if opening.Projections.AsOfSeq != int(s.Seq())-1 {
		t.Fatalf("asOfSeq = %d, want %d", opening.Projections.AsOfSeq, int(s.Seq())-1)
	}
	if text, found := sc2LastUserText(t, opening.Projections.Values); !found || text != "m2" {
		t.Fatalf("test/last-user = %q (found %v), want m2", text, found)
	}
	if len(opening.Records) == 0 {
		t.Fatal("the opening served no records")
	}
	if last := opening.Records[len(opening.Records)-1]; int(last.Event.Seq) != opening.Projections.AsOfSeq {
		t.Fatalf("last record seq = %d, want the block's asOfSeq %d", last.Event.Seq, opening.Projections.AsOfSeq)
	}
}

// TestProjectionFollowGenerationServesACompleteReplacement ports "returns a
// complete current replacement cut on each follow generation".
func TestProjectionFollowGenerationServesACompleteReplacement(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2RegisterLastUser(t, h)
	s := h.createSession(t, "generations", &session.SessionHeaderMeta{Cwd: "/workspace"})
	sc2SeedUserMessages(t, s, 0, 2)
	first := h.followOpening(t, "generations")
	if len(first.Records) != 2 || first.Projections.AsOfSeq != 1 {
		t.Fatalf("first opening = %d records at %d", len(first.Records), first.Projections.AsOfSeq)
	}
	if text, _ := sc2LastUserText(t, first.Projections.Values); text != "m1" {
		t.Fatalf("first block unit = %q, want m1", text)
	}
	sc2SeedUserMessages(t, s, 2, 1)
	second := h.followOpening(t, "generations")
	if len(second.Records) != 3 || second.Projections.AsOfSeq != 2 {
		t.Fatalf("second opening = %d records at %d", len(second.Records), second.Projections.AsOfSeq)
	}
	if text, _ := sc2LastUserText(t, second.Projections.Values); text != "m2" {
		t.Fatalf("second block unit = %q, want m2", text)
	}
}

// TestProjectionEmptyLogProjectsAtCursorMinusOne ports "projects an empty log at
// cursor -1".
func TestProjectionEmptyLogProjectsAtCursorMinusOne(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2RegisterLastUser(t, h)
	h.createSession(t, "empty-log", &session.SessionHeaderMeta{Cwd: "/workspace"})
	opening := h.followOpening(t, "empty-log")
	if len(opening.Records) != 0 {
		t.Fatalf("records = %d, want none", len(opening.Records))
	}
	if opening.Projections.AsOfSeq != -1 {
		t.Fatalf("asOfSeq = %d, want -1", opening.Projections.AsOfSeq)
	}
	if text, found := sc2LastUserText(t, opening.Projections.Values); !found || text != "" {
		t.Fatalf("test/last-user = %q (found %v), want the absent value", text, found)
	}
}

// TestProjectionDropsDisposedRegistration ports "drops a disposed registration
// from subsequent tail pages (empty block, key absent)": the registry stays
// mounted and its Session-list unit remains.
func TestProjectionDropsDisposedRegistration(t *testing.T) {
	h := newTestHost(t, Options{})
	dispose := sc2RegisterLastUser(t, h)
	s := h.createSession(t, "disposed-unit", &session.SessionHeaderMeta{Cwd: "/workspace"})
	sc2SeedUserMessages(t, s, 0, 1)
	before := h.followOpening(t, "disposed-unit")
	if text, _ := sc2LastUserText(t, before.Projections.Values); text != "m0" {
		t.Fatalf("before disposal = %q, want m0", text)
	}
	dispose()
	after := h.followOpening(t, "disposed-unit")
	if _, found := sc2LastUserText(t, after.Projections.Values); found {
		t.Fatal("the disposed key is still served")
	}
	if after.Projections.AsOfSeq != int(s.Seq())-1 {
		t.Fatalf("asOfSeq = %d, want %d", after.Projections.AsOfSeq, int(s.Seq())-1)
	}
	metadata, found := after.Projections.Values.Get(sc2SessionListMetadataKey)
	if !found {
		t.Fatalf("the gateway-owned Session-list unit left with the disposed key: %v", after.Projections.Values.Keys())
	}
	if !strings.Contains(sc2JSONOf(t, metadata), `"blank":true`) {
		t.Fatalf("Session-list unit = %s", sc2JSONOf(t, metadata))
	}
}

// TestProjectionListServesEverySummaryWireValue ports "serves every summary
// wire value from the live registry".
func TestProjectionListServesEverySummaryWireValue(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2RegisterLastUser(t, h)
	s := h.createSession(t, "listed", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	sc2SeedUserMessages(t, s, 0, 1)
	row, ok := h.listed(t, "listed")
	if !ok || row.Projections == nil {
		t.Fatalf("row = %#v", row)
	}
	if text, found := sc2LastUserText(t, row.Projections.Values); !found || text != "m0" {
		t.Fatalf("row unit = %q (found %v), want m0", text, found)
	}
	if row.Projections.AsOfSeq != int(s.Seq())-1 {
		t.Fatalf("row asOfSeq = %d, want %d", row.Projections.AsOfSeq, int(s.Seq())-1)
	}
	if _, found := row.Projections.Values.Get(sc2SessionListMetadataKey); !found {
		t.Fatalf("the Session-list unit is missing: %v", row.Projections.Values.Keys())
	}
}

// TestProjectionListSkipsSummaryExcludedUnits ports "computes every summary key
// for a live row without computing summary-excluded units".
func TestProjectionListSkipsSummaryExcludedUnits(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2SeedUserMessages(t, h.createSession(t, "summary-row", &session.SessionHeaderMeta{Cwd: "/workspace"}), 0, 1)
	sc2RegisterLastUser(t, h)
	applied := 0
	if _, err := sp.Register(h.root, sp.ProjectionDefinition[int]{
		Key: "test/summary-excluded",
		Init: func(session.SessionHeader, session.SessionLogOffset) int {
			return 0
		},
		Apply: func(state int, _ session.SessionEvent) int {
			applied++
			return state + 1
		},
		StateVersion: 1,
		Wire:         &sp.Wire[int]{View: func(state int) any { return state }, NoSummary: true},
	}); err != nil {
		t.Fatal(err)
	}
	row, ok := h.listed(t, "summary-row")
	if !ok || row.Projections == nil {
		t.Fatalf("row = %#v", row)
	}
	if text, _ := sc2LastUserText(t, row.Projections.Values); text != "m0" {
		t.Fatalf("row unit = %q, want m0", text)
	}
	if _, found := row.Projections.Values.Get("test/summary-excluded"); found {
		t.Fatal("the summary-excluded unit is served in the row")
	}
	if applied != 0 {
		t.Fatalf("the summary-excluded unit was folded %d times", applied)
	}
}

// TestProjectionListCarriesListMetadataAndContinuation ports "carries list
// metadata and unavailable retry eligibility through registered summary keys".
func TestProjectionListCarriesListMetadataAndContinuation(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2SeedUserMessages(t, h.createSession(t, "metadata-row", &session.SessionHeaderMeta{Cwd: "/workspace"}), 0, 1)
	row, ok := h.listed(t, "metadata-row")
	if !ok || row.Projections == nil {
		t.Fatalf("row = %#v", row)
	}
	if row.Projections.Kind != HintsSequenced {
		t.Fatalf("projections kind = %q", row.Projections.Kind)
	}
	got := make([]string, 0, row.Projections.Values.Len())
	for _, key := range row.Projections.Values.Keys() {
		got = append(got, string(key))
	}
	if strings.Join(got, ",") != string(sc2SessionListMetadataKey)+","+string(ProjectionKeyConversationContinuation) {
		t.Fatalf("row keys = %v", got)
	}
	continuation, found := row.Projections.Values.Get(ProjectionKeyConversationContinuation)
	if !found || string(sc2JSONBytes(t, continuation)) != "null" {
		t.Fatalf("conversationContinuation = %v", continuation)
	}
}

// TestProjectionListDegradesAThrowingUnit ports "a throwing column read
// degrades that row, never the listing": a unit whose view panics leaves the
// row without the column while the rest of the listing still serves.
func TestProjectionListDegradesAThrowingUnit(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2SeedUserMessages(t, h.createSession(t, "throwing-row", &session.SessionHeaderMeta{Cwd: "/workspace"}), 0, 1)
	h.createSession(t, "other-row", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := sp.Register(h.root, sp.ProjectionDefinition[int]{
		Key: "test/throwing",
		Init: func(session.SessionHeader, session.SessionLogOffset) int {
			return 0
		},
		Apply:        func(state int, _ session.SessionEvent) int { return state },
		StateVersion: 1,
		Wire: &sp.Wire[int]{View: func(int) any {
			panic("unit exploded")
		}},
	}); err != nil {
		t.Fatal(err)
	}
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatalf("list = %v", err)
	}
	row, ok := sc2FindSummary(value.Items, "throwing-row")
	if !ok || row.Projections != nil {
		t.Fatalf("throwing row = %#v, want the row without a projections column", row)
	}
	if _, ok := sc2FindSummary(value.Items, "other-row"); !ok {
		t.Fatal("the listing dropped an unrelated row")
	}
}

// sc2SessionListMetadataKey is the gateway-owned listing unit.
const sc2SessionListMetadataKey sp.ProjectionKey = "sessionListMetadata"

// sc2JSONOf renders one projection value as JSON.
func sc2JSONOf(t *testing.T, value any) string {
	t.Helper()
	return string(sc2JSONBytes(t, value))
}

// sc2JSONBytes renders one projection value as JSON bytes.
func sc2JSONBytes(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := sc2Marshal(value)
	if err != nil {
		t.Fatalf("encode %#v: %v", value, err)
	}
	return encoded
}

// sc2Marshal is encoding/json's Marshal, named for the fixtures below.
func sc2Marshal(value any) ([]byte, error) { return json.Marshal(value) }

// TestProjectionOpeningPublishesImageLimits ports "publishes image limits from
// the Controller's attachment dependency": the opening block carries the
// attachment store's own limits as one constant unit.
func TestProjectionOpeningPublishesImageLimits(t *testing.T) {
	limits := attachment.ImageAttachmentLimits{
		MaxImageBytes: 5 * 1024 * 1024, MaxImagesPerMessage: 20,
		MaxMessageImageBytes: 100 * 1024 * 1024, MaxImagePixels: 40_000_000,
		MaxImageDimension: 2000, MediaTypes: []attachment.ImageMediaType{"image/png"},
	}
	h := newTestHostWithLimits(t, Options{}, defaultSelection, limits)
	s := h.createSession(t, "image-limits", &session.SessionHeaderMeta{Cwd: "/workspace"})
	sc2SeedUserMessages(t, s, 0, 2)
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	snapshot := transportSnapshot(t, follow.next(t))
	value, ok := snapshot.Projections.Values.Get("imageLimits")
	if !ok {
		t.Fatalf("opening block = %#v", snapshot.Projections.Values)
	}
	if jsonOf(t, value) != jsonOf(t, h.attachments.ImageLimits()) {
		t.Fatalf("imageLimits = %s, want %s",
			jsonOf(t, value), jsonOf(t, h.attachments.ImageLimits()))
	}
}

// TestProjectionLoadOlderPagesCarryNoBlock ports "never carries the block on
// loadOlder pages (beforeSeq present)": only the tail read projects.
func TestProjectionLoadOlderPagesCarryNoBlock(t *testing.T) {
	h := newTestHost(t, Options{})
	sc2RegisterLastUser(t, h)
	s := h.createSession(t, "older-page", &session.SessionHeaderMeta{Cwd: "/workspace"})
	sc2SeedUserMessages(t, s, 0, 5)
	through := int(s.Seq()) - 1
	before := 3
	maxMessages := 2
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through, BeforeSeq: &before, MaxMessages: &maxMessages,
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded := jsonOf(t, page)
	if strings.Contains(encoded, "projections") {
		t.Fatalf("an older page carried a projection block: %s", encoded)
	}
}

// TestProjectionColdQueueIsReconstructedWithoutPublishing ports "reconstructs a
// cold persisted queue without publishing or resuming an Agent": the opening
// projects the durable Inbox splice from storage and leaves no live Session or
// Agent behind.
func TestProjectionColdQueueIsReconstructedWithoutPublishing(t *testing.T) {
	store := newSpecPersistence()
	h := newLoopHost(t, testImageLimits, store)
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("survive process restart")},
		llm.MessageSource{Kind: llm.SourceUser})
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	store.put(specHeader("cold-persisted-queue", 1, func(header *session.SessionHeader) {
		header.Cwd = "/tmp"
	}), coldEvents(t, `{"type":"agent/inbox/spliced","seq":0,"time":2,"data":{`+
		`"target":"next-turn","start":0,"inserted":[`+string(encoded)+`]}}`))
	follow := startFollow(h.controller, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "cold-persisted-queue"},
	})
	defer follow.close(t)
	snapshot := transportSnapshot(t, follow.next(t))
	value, ok := snapshot.Projections.Values.Get(coreagent.InboxProjectionKey)
	if !ok {
		t.Fatalf("opening block = %#v", snapshot.Projections.Values)
	}
	want := jsonOf(t, coreagent.InboxState{
		NextTurn: []llm.Message{message}, NextStep: []llm.Message{},
	})
	if got := jsonOf(t, value); got != want {
		t.Fatalf("inbox = %s, want %s", got, want)
	}
	if _, live := h.agents.Get("cold-persisted-queue"); live {
		t.Fatal("the cold read published an Agent")
	}
	if _, live := h.sessions.Get("cold-persisted-queue"); live {
		t.Fatal("the cold read published a Session")
	}
}

// TestProjectionGatewayUnitLeavesWithItsFiber ports "removes the
// gateway-owned Session-list unit when the gateway fiber unloads". PARITY
// 偏差: in DSH the unit is registered by the session-controller package; this
// port registers the same unit from the session-query engine, so the fiber
// that owns the registration is the engine's composition step. The observable
// claim is identical — the key appears with the owner and is withdrawn when
// the owner unloads.
func TestProjectionGatewayUnitLeavesWithItsFiber(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &coreagent.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, fslocal.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	mount(t, root, &agentdefaultmodel.Plugin{}, map[string]any{
		"provider": defaultSelection.Provider, "model": defaultSelection.Model,
	})
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(&testAttachmentStore{limits: testImageLimits})); err != nil {
		t.Fatal(err)
	}
	sessions, _ := cordis.Get(root, session.Key)
	registry, _ := cordis.Get(root, sp.Key)
	s := mustCreateSession(t, root, sessions, "gateway-unit")
	unitOf := func() (any, bool) {
		snapshot, err := registry.Snapshot(s, nil)
		if err != nil {
			t.Fatal(err)
		}
		value, present := snapshot.Values[ProjectionKeySessionListMetadata]
		return value, present
	}
	if _, present := unitOf(); present {
		t.Fatal("the unit existed before its owner was mounted")
	}
	fiber, err := root.Plugin(seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
		engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
		if err != nil {
			return err
		}
		return engine.Provide()
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("the owner fiber is %v", fiber.State())
	}
	value, present := unitOf()
	if !present {
		t.Fatal("the owner did not publish the Session-list unit")
	}
	if got := jsonOf(t, value); got != `{"blank":true,"lastPromptAt":null}` {
		t.Fatalf("unit = %s", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, present := unitOf(); present {
		t.Fatal("the unit outlived its owner")
	}
}

// mustCreateSession creates one live Session on an explicit store.
func mustCreateSession(t *testing.T, root cordis.Context, store *session.SessionStore, id string) *session.Session {
	t.Helper()
	created, err := store.Create(root, session.SessionID(id),
		&session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: "/tmp"}})
	if err != nil {
		t.Fatal(err)
	}
	return created
}
