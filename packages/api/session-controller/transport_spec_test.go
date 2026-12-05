// Port of tests/transport.host.spec.ts (22 cases): the Session history and
// Web-follow transport — the opening snapshot, gap-free durable increments,
// the projection baseline, the activation lease, address validation for
// ordinary and subagent sources, and message-aligned pagination.
//
// Two fixture differences are structural rather than behavioural (PARITY):
// DSH's `ctx.provide('sessionQuery', { observeSession })` synthetic
// observations can only be produced here through the real
// `HistoryController.observeSession` seam plus the scripted persistence, and
// DSH's `vi.fn()` promote is a callback in Go (`WebController.promote`).

package sessioncontroller

import (
	"context"
	"errors"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// transportObserve runs one observation through the substituted seam when the
// fixture replaced it, otherwise through the composed session-query service.
func transportObserve(
	h *testHost,
	seam func(session.SessionID, sessionquery.SessionObservationOptions) (*sessionquery.SessionObservation, error),
	sessionID session.SessionID,
	options sessionquery.SessionObservationOptions,
) (*sessionquery.SessionObservation, error) {
	if seam != nil {
		return seam(sessionID, options)
	}
	query, ok := cordis.Get(h.root, sessionquery.Key)
	if !ok || query == nil {
		return nil, gateway.NewRemoteError("gateway/internal", "sessionQuery is unavailable", map[string]any{})
	}
	return query.ObserveSession(sessionID, options)
}

// transportWeb builds DSH's `controllers(ctx)`: a HistoryController and a Web
// Controller over it, with an optional promote callback.
func transportWeb(h *testHost, promote func(*sessionquery.SessionObservation)) *WebController {
	if promote == nil {
		promote = func(observation *sessionquery.SessionObservation) { observation.Dispose() }
	}
	return NewWebController(h.root, h.controller.history, promote)
}

// transportSnapshot asserts one follow frame is the opening snapshot.
func transportSnapshot(t *testing.T, frame any) SessionFollowSnapshot {
	t.Helper()
	snapshot, ok := frame.(SessionFollowSnapshot)
	if !ok || snapshot.Type != "snapshot" {
		t.Fatalf("frame = %#v, want the opening snapshot", frame)
	}
	return snapshot
}

// transportSeqs lists the event sequences of one page.
func transportSeqs(page SessionEventsPage) []int {
	out := make([]int, len(page.Records))
	for i, record := range page.Records {
		out[i] = int(record.Event.Seq)
	}
	return out
}

// transportIntPtr boxes one int for a request field.
func transportIntPtr(value int) *int { return &value }

// transportQueryCode asserts one failure is a session-query error with code.
func transportQueryCode(t *testing.T, err error, code sessionquery.SessionQueryErrorCode) {
	t.Helper()
	var queryError *sessionquery.SessionQueryError
	if !errors.As(err, &queryError) || queryError.Code != code {
		t.Fatalf("error = %v, want session-query code %q", err, code)
	}
}

// TestTransportFollowOpensAtTheCursorAndStreamsLaterEvents ports "opens at the
// current cursor and follows later events from an ordinary Session".
func TestTransportFollowOpensAtTheCursorAndStreamsLaterEvents(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-ordinary", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	web := transportWeb(h, nil)
	follow := startWebFollow(web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	if snapshot := transportSnapshot(t, follow.next(t)); snapshot.Cursor != 0 {
		t.Fatalf("opening cursor = %d, want 0", snapshot.Cursor)
	}
	if _, err := s.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	entry := journalEventEntry(t, follow.next(t))
	if entry.Event.Type != "turn/end" || entry.Event.Seq != 1 {
		t.Fatalf("increment = %#v", entry.Event)
	}
	through := 1
	page, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, ThroughSeq: &through,
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := transportSeqs(page); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("page = %v", got)
	}
}

// TestTransportReconnectSnapshotPrecedesLaterLiveEvents ports "reconnects with
// a complete replacement snapshot before later live events".
func TestTransportReconnectSnapshotPrecedesLaterLiveEvents(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-resume", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 2}, nil); err != nil {
		t.Fatal(err)
	}
	web := transportWeb(h, nil)
	follow := startWebFollow(web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	snapshot := transportSnapshot(t, follow.next(t))
	if snapshot.Cursor != 2 || len(snapshot.Records) != 3 {
		t.Fatalf("opening = cursor %d records %d", snapshot.Cursor, len(snapshot.Records))
	}
	for index, record := range snapshot.Records {
		if int(record.Event.Seq) != index {
			t.Fatalf("record %d = seq %d", index, record.Event.Seq)
		}
	}
	if _, err := s.Append("turn/end", map[string]any{
		"turn": 2, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Seq != 3 {
		t.Fatalf("increment = seq %d", entry.Event.Seq)
	}
}

// TestTransportColdOpenIgnoresForeignAndCoveredEvents ports "subscribes before
// a cold read and ignores unrelated and replayed buffered events": the opening
// observation is held open while an unrelated Session appends, and the cold
// body the opening then reads covers the buffered history, so no duplicate
// frame follows the snapshot.
func TestTransportColdOpenIgnoresForeignAndCoveredEvents(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	events := coldEvents(t, `{"type":"fixture/start","seq":0,"time":1,"data":{}}`)
	store.put(specHeader("transport-cold-race", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), events)
	entered := make(chan struct{})
	release := make(chan struct{})
	store.openHook = func(
		ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess,
	) (sessionpersistence.SessionHandle, error) {
		close(entered)
		<-release
		return &specHandle{store: store, id: id, access: access}, nil
	}
	follow := startWebFollow(transportWeb(h, nil), SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-cold-race"},
	})
	defer follow.close(t)
	<-entered
	foreign := h.createSession(t, "transport-unrelated", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := foreign.Append("fixture/other", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	snapshot := transportSnapshot(t, follow.next(t))
	if snapshot.Cursor != 0 || len(snapshot.Records) != 1 || snapshot.Records[0].Event.Type != "fixture/start" {
		t.Fatalf("opening = cursor %d records %d", snapshot.Cursor, len(snapshot.Records))
	}
	// Nothing else may be replayed: the foreign event was filtered and the
	// covered history was the snapshot's own.
	select {
	case frame := <-follow.frames:
		t.Fatalf("unexpected replayed frame = %#v", frame)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestTransportBuffersCreationDuringTheOpeningObservation ports "buffers
// creation while the opening observation is unresolved".
func TestTransportBuffersCreationDuringTheOpeningObservation(t *testing.T) {
	h := newTestHost(t, Options{})
	original := h.controller.history.observeSession
	entered := make(chan struct{})
	release := make(chan struct{})
	h.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		close(entered)
		<-release
		if original != nil {
			return original(sessionID, options)
		}
		query, ok := cordis.Get(h.root, sessionquery.Key)
		if !ok || query == nil {
			t.Fatal("sessionQuery is unavailable")
		}
		return query.ObserveSession(sessionID, options)
	}
	follow := startWebFollow(transportWeb(h, nil), SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-created"},
	})
	defer follow.close(t)
	<-entered
	created, err := h.sessions.Create(h.root, "transport-created", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: "/workspace"},
		Seed: coldEvents(t, `{"type":"fixture/seed","seq":0,"time":1,"data":{}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	snapshot := transportSnapshot(t, follow.next(t))
	if snapshot.Cursor != 1 || len(snapshot.Records) != 2 {
		t.Fatalf("opening = cursor %d records %d", snapshot.Cursor, len(snapshot.Records))
	}
	if created.ID() != "transport-created" {
		t.Fatalf("created = %q", created.ID())
	}
}

// TestTransportBridgesTheEndSeedBoundaryOnColdAttach ports "bridges the
// unpublished end-seed boundary when a cold source attaches".
func TestTransportBridgesTheEndSeedBoundaryOnColdAttach(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("transport-cold-attach", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), coldEvents(t, `{"type":"fixture/start","seq":0,"time":1,"data":{}}`))
	follow := startWebFollow(transportWeb(h, nil), SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-cold-attach"},
	})
	defer follow.close(t)
	if snapshot := transportSnapshot(t, follow.next(t)); snapshot.Cursor != 0 {
		t.Fatalf("opening cursor = %d", snapshot.Cursor)
	}
	h.createSession(t, "transport-unrelated-created", &session.SessionHeaderMeta{Cwd: "/workspace"})
	attached, err := h.sessions.Prepare("transport-cold-attach", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: "/workspace"},
		Seed: coldEvents(t, `{"type":"fixture/start","seq":0,"time":1,"data":{}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.sessions.Enter(attached); err != nil {
		t.Fatal(err)
	}
	if err := h.sessions.Announce(attached); err != nil {
		t.Fatal(err)
	}
	// The end-seed boundary was appended before the attach, so the follow
	// bridges it as the first published frame after the snapshot.
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "session/end-seed" || int(entry.Event.Seq) != 1 {
		t.Fatalf("boundary frame = %s seq %d", entry.Event.Type, entry.Event.Seq)
	}
	for _, eventType := range []string{"fixture/setup-one", "fixture/setup-two", "fixture/live"} {
		if _, err := attached.Append(eventType, map[string]any{}, nil); err != nil {
			t.Fatal(err)
		}
		want := map[string]int{"fixture/setup-one": 2, "fixture/setup-two": 3, "fixture/live": 4}[eventType]
		if entry := journalEventEntry(t, follow.next(t)); int(entry.Event.Seq) != want {
			t.Fatalf("%s seq = %d, want %d", eventType, entry.Event.Seq, want)
		}
	}
}

// TestTransportRejectsEventSeqGaps ports "rejects gaps in replayed and live
// event sequences".
func TestTransportRejectsEventSeqGaps(t *testing.T) {
	store := newSpecPersistence()
	replay := newTestHost(t, Options{})
	provideScriptedPersistence(t, replay.root, store)
	store.put(specHeader("transport-replay-gap", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), coldEvents(t,
		`{"type":"fixture/start","seq":0,"time":1,"data":{}}`,
		`{"type":"fixture/gap","seq":2,"time":3,"data":{}}`,
	))
	_, err := replay.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-replay-gap"},
	}, context.Background())
	transportQueryCode(t, err, sessionquery.CodeCorruptSession)

	live := newTestHost(t, Options{})
	s := live.createSession(t, "transport-live-gap", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("fixture/start", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	follow := startWebFollow(transportWeb(live, nil), SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	if snapshot := transportSnapshot(t, follow.next(t)); snapshot.Cursor != 0 {
		t.Fatalf("opening cursor = %d", snapshot.Cursor)
	}
	// A live append of seq 2 with seq 1 missing cannot happen in this store;
	// emit the gap through the commit feed the listener reads.
	live.root.Emit(session.EventSessionEvent, s, session.SessionEvent{Type: "fixture/gap", Seq: 2, Time: 3})
	if _, err := follow.nextOrEnd(t); err == nil {
		t.Fatal("a live seq gap was accepted")
	} else if remote := remoteErrorOf(t, err); remote.Code != "gateway/internal" {
		t.Fatalf("gap error = %#v", remote)
	}
	follow.cancel()
}

// TestTransportOpensAnEmptySourceAtCursorMinusOne ports "opens an empty source
// at cursor -1".
func TestTransportOpensAnEmptySourceAtCursorMinusOne(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-empty", &session.SessionHeaderMeta{Cwd: "/workspace"})
	follow := startWebFollow(transportWeb(h, nil), SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	if snapshot := transportSnapshot(t, follow.next(t)); snapshot.Cursor != -1 {
		t.Fatalf("opening cursor = %d", snapshot.Cursor)
	}
	through := -1
	page, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, ThroughSeq: &through,
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 0 || page.HasMore {
		t.Fatalf("page = %#v", page)
	}
}

// TestTransportFailsWhenTheObservationOmitsItsBaseline ports "fails explicitly
// when a projected observation omits its baseline".
func TestTransportFailsWhenTheObservationOmitsItsBaseline(t *testing.T) {
	h := newTestHost(t, Options{})
	h.createSession(t, "transport-projectionless", &session.SessionHeaderMeta{Cwd: "/workspace"})
	h.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		// The unprojected read is DSH's synthetic observation without a
		// `projections` member.
		options.ProjectionMode = sessionquery.ProjectionModeNone
		query, ok := cordis.Get(h.root, sessionquery.Key)
		if !ok || query == nil {
			t.Fatal("sessionQuery is unavailable")
		}
		return query.ObserveSession(sessionID, options)
	}
	web := transportWeb(h, nil)
	err := web.Follow(SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-projectionless"},
	}, context.Background(), func(any) error { return nil })
	if remote := remoteErrorOf(t, err); remote.Code != "session/projections-unavailable" {
		t.Fatalf("error = %#v", remote)
	}
}

// TestTransportDoesNotActivateWithoutTheFlag ports "does not activate a
// prepared Session when the request omits activate".
func TestTransportDoesNotActivateWithoutTheFlag(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("transport-passive", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), nil)
	promoted := make(chan struct{}, 1)
	web := transportWeb(h, func(*sessionquery.SessionObservation) { promoted <- struct{}{} })
	follow := startWebFollow(web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-passive"},
	})
	defer follow.close(t)
	transportSnapshot(t, follow.next(t))
	select {
	case <-promoted:
		t.Fatal("the opening activated a prepared Session")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestTransportActivatesAfterTheOpening ports "starts activation for a
// consumer that stops after the opening snapshot": the activation lease is
// taken before the opening is yielded, so a consumer that stops immediately
// still starts it.
func TestTransportActivatesAfterTheOpening(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("transport-activate", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), nil)
	promotions := make(chan *sessionquery.SessionObservation, 1)
	web := transportWeb(h, func(observation *sessionquery.SessionObservation) {
		promotions <- observation
		observation.Dispose()
	})
	stop := errors.New("consumer stopped")
	err := web.Follow(SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-activate"}, Activate: true,
	}, context.Background(), func(frame any) error {
		transportSnapshot(t, frame)
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("follow = %v", err)
	}
	select {
	case observation := <-promotions:
		if observation.Source != sessionquery.ObservationPrepared {
			t.Fatalf("promoted source = %q", observation.Source)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the opening never started activation")
	}
}

// TestTransportDisposesTheRetainedPromotionWhenActivationFails ports "disposes
// a retained promotion when background activation rejects synchronously": the
// controller releases the retained lease on every activation outcome and
// publishes the failure.
func TestTransportDisposesTheRetainedPromotionWhenActivationFails(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("transport-promotion-failure", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), nil)
	var failures []cordis.Value
	if _, err := globalOn(h.root, EventAPISessionError, func(args []cordis.Value) {
		failures = append(failures, args[1])
	}); err != nil {
		t.Fatal(err)
	}
	h.controller.resolveObserved = func(*sessionquery.SessionObservation) ApiSessionAgentResult {
		return ApiSessionAgentResult{Error: gateway.NewRemoteError(
			"gateway/internal", "activation failed", map[string]any{})}
	}
	follow := startFollow(h.controller, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-promotion-failure"}, Activate: true,
	})
	transportSnapshot(t, follow.next(t))
	follow.close(t)
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.controller.mu.Lock()
		pending := len(h.controller.promotions)
		h.controller.mu.Unlock()
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the failed activation never settled")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(failures) != 1 {
		t.Fatalf("api-session/error frames = %d, want 1", len(failures))
	}
}

// TestTransportRequiresDurableParentAndMode ports "requires the durable parent
// and mode for a direct subagent address".
func TestTransportRequiresDurableParentAndMode(t *testing.T) {
	h := newTestHost(t, Options{})
	if _, err := sp.Register(h.root, subagent.SubagentIdentityProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	h.createSession(t, "transport-parent", &session.SessionHeaderMeta{Cwd: "/workspace"})
	child := h.createSession(t, "transport-child", &session.SessionHeaderMeta{
		Cwd: "/workspace", Origin: session.OriginSubagent, ParentSession: "transport-parent",
	})
	if _, err := child.Append("subagent/descriptor", map[string]any{
		"version": 3, "mode": "continuable", "provider": "test", "label": "child",
	}, nil); err != nil {
		t.Fatal(err)
	}
	signal := context.Background()
	through := 0
	page, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{
			Kind: AddressSubagent, ParentSessionID: "transport-parent",
			ChildSessionID: "transport-child", Mode: "continuable",
		}, ThroughSeq: &through,
	}, signal)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || page.Records[0].Event.Type != "subagent/descriptor" {
		t.Fatalf("page = %#v", page)
	}
	unknown, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{
			Kind: AddressSubagent, ParentSessionID: "transport-parent",
			ChildSessionID: "transport-child", Mode: "unknown",
		}, ThroughSeq: &through,
	}, signal)
	if err != nil || len(unknown.Records) != 1 {
		t.Fatalf("unknown mode page = %#v, %v", unknown, err)
	}
	for _, address := range []SessionAddress{
		{Kind: AddressSubagent, ParentSessionID: "other-parent", ChildSessionID: "transport-child", Mode: "unknown"},
		{Kind: AddressSubagent, ParentSessionID: "other-parent", ChildSessionID: "transport-child", Mode: "continuable"},
		{Kind: AddressSubagent, ParentSessionID: "transport-parent", ChildSessionID: "transport-child", Mode: "one-shot"},
	} {
		_, err := h.controller.history.Events(SessionPageRequest{Address: address, ThroughSeq: &through}, signal)
		if remote := remoteErrorOf(t, err); remote.Code != "subagent/unauthorized" {
			t.Fatalf("address %#v = %#v", address, remote)
		}
	}
	_, err = h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-child"}, ThroughSeq: &through,
	}, signal)
	if remote := remoteErrorOf(t, err); remote.Code != "session/agent-busy" {
		t.Fatalf("ordinary child address = %#v", remote)
	}
}

// TestTransportPreservesAColdInspectionFailure ports "preserves a cold
// inspection failure for the Gateway error branch".
func TestTransportPreservesAColdInspectionFailure(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	failure := errors.New("cold log is corrupt")
	store.put(specHeader("transport-corrupt-cold", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), nil)
	store.openHook = func(
		context.Context, session.SessionID, sessionpersistence.SessionAccess,
	) (sessionpersistence.SessionHandle, error) {
		return nil, failure
	}
	through := -1
	_, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-corrupt-cold"}, ThroughSeq: &through,
	}, context.Background())
	transportQueryCode(t, err, sessionquery.CodePersistenceFailed)
	if !errors.Is(err, failure) {
		t.Fatalf("error = %v, want the inspection failure preserved", err)
	}
}

// TestTransportRejectsMalformedWindows ports "rejects malformed page and
// follow cursors at the service boundary". Integer-only wire fields reject
// fractional values at decode time (PARITY 偏差 11), so the Go requests cover
// the semantic bounds.
func TestTransportRejectsMalformedWindows(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-validation", &session.SessionHeaderMeta{Cwd: "/workspace"})
	address := SessionAddress{Kind: AddressSession, SessionID: s.ID()}
	signal := context.Background()
	for _, request := range []SessionPageRequest{
		{Address: address, ThroughSeq: transportIntPtr(-2)},
		{Address: address, ThroughSeq: transportIntPtr(-1), BeforeSeq: transportIntPtr(-1)},
		{Address: address, ThroughSeq: transportIntPtr(-1), MaxMessages: transportIntPtr(0)},
		{Address: address, ThroughSeq: transportIntPtr(-1), TurnWindow: &TurnWindow{MinMessages: 0, MinTurns: 2}},
		{Address: address, ThroughSeq: transportIntPtr(-1), TurnWindow: &TurnWindow{MinMessages: 51, MinTurns: 2}},
		{Address: address, ThroughSeq: transportIntPtr(-1), MaxMessages: transportIntPtr(20),
			TurnWindow: &TurnWindow{MinMessages: 21, MinTurns: 2}},
		{Address: address, ThroughSeq: transportIntPtr(-1), TurnWindow: &TurnWindow{MinMessages: 50, MinTurns: 0}},
	} {
		_, err := h.controller.history.Events(request, signal)
		if remote := remoteErrorOf(t, err); remote.Code != "gateway/bad-request" {
			t.Fatalf("request %#v = %#v", request, remote)
		}
	}
	// A cut past the observed end is rejected.
	if _, err := h.controller.history.Events(SessionPageRequest{Address: address, ThroughSeq: transportIntPtr(0)}, signal); err == nil {
		t.Fatal("a cut past the observed end was accepted")
	} else if remote := remoteErrorOf(t, err); remote.Code != "gateway/bad-request" {
		t.Fatalf("cut error = %#v", remote)
	}

	store := newSpecPersistence()
	corrupt := newTestHost(t, Options{})
	provideScriptedPersistence(t, corrupt.root, store)
	store.put(specHeader("transport-missing-through", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), coldEvents(t,
		`{"type":"fixture/start","seq":0,"time":1,"data":{}}`,
		`{"type":"fixture/gap","seq":2,"time":3,"data":{}}`,
	))
	_, err := corrupt.controller.history.Events(SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: "transport-missing-through"},
		ThroughSeq: transportIntPtr(1),
	}, signal)
	transportQueryCode(t, err, sessionquery.CodeCorruptSession)

	web := transportWeb(h, nil)
	for _, request := range []SessionFollowRequest{
		{Address: address, MaxMessages: transportIntPtr(0)},
		{Address: address, TurnWindow: &TurnWindow{MinMessages: 0, MinTurns: 2}},
		{Address: address, TurnWindow: &TurnWindow{MinMessages: 51, MinTurns: 2}},
		{Address: address, TurnWindow: &TurnWindow{MinMessages: 50, MinTurns: 0}},
	} {
		err := web.Follow(request, signal, func(any) error { return nil })
		if remote := remoteErrorOf(t, err); remote.Code != "gateway/bad-request" {
			t.Fatalf("follow %#v = %#v", request, remote)
		}
	}
}

// TestTransportReportsMissingSourcesWithoutInspectionFailures ports "reports
// missing ordinary and subagent sources without fabricating inspection
// failures".
func TestTransportReportsMissingSourcesWithoutInspectionFailures(t *testing.T) {
	h := newTestHost(t, Options{})
	ordinary := SessionAddress{Kind: AddressSession, SessionID: "transport-missing"}
	through := -1
	_, err := h.controller.history.Events(SessionPageRequest{Address: ordinary, ThroughSeq: &through}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "session/not-found" {
		t.Fatalf("live missing = %#v", remote)
	}

	store := newSpecPersistence()
	cold := newTestHost(t, Options{})
	provideScriptedPersistence(t, cold.root, store)
	_, err = cold.controller.history.Events(SessionPageRequest{Address: ordinary, ThroughSeq: &through}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "session/not-found" {
		t.Fatalf("cold missing = %#v", remote)
	}
	_, err = cold.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{
			Kind: AddressSubagent, ParentSessionID: "transport-parent",
			ChildSessionID: "transport-missing-child", Mode: "continuable",
		}, ThroughSeq: &through,
	}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "subagent/not-found" {
		t.Fatalf("missing child = %#v", remote)
	}
	_, _, opens, _, _ := store.calls()
	if opens != 0 {
		t.Fatalf("body opens = %d; absence must be decided by the stat preflight", opens)
	}
}

// TestTransportRejectsIncompleteColdMetadata ports "rejects incomplete cold
// metadata before serving a source".
func TestTransportRejectsIncompleteColdMetadata(t *testing.T) {
	through := -1
	address := SessionAddress{Kind: AddressSession, SessionID: "transport-incomplete"}

	firstStore := newSpecPersistence()
	first := newTestHost(t, Options{})
	provideScriptedPersistence(t, first.root, firstStore)
	incomplete := specHeader("transport-incomplete", 1)
	incomplete.Cwd = ""
	firstStore.put(incomplete, nil)
	_, err := first.controller.history.Events(SessionPageRequest{Address: address, ThroughSeq: &through}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "session/not-found" {
		t.Fatalf("listed incomplete = %#v", remote)
	}

	secondStore := newSpecPersistence()
	second := newTestHost(t, Options{})
	provideScriptedPersistence(t, second.root, secondStore)
	secondStore.put(specHeader("transport-incomplete", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), nil)
	secondStore.openHook = func(
		ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess,
	) (sessionpersistence.SessionHandle, error) {
		// The inspected metadata is the authority; this body carries no cwd.
		inspected := specHeader("transport-incomplete", 1)
		inspected.Cwd = ""
		secondStore.mu.Lock()
		secondStore.sessions[id] = &specStored{
			header:   inspected,
			status:   sessionpersistence.FormatCurrent,
			revision: "test:" + sessionpersistence.SessionPersistenceRevision(id),
		}
		secondStore.mu.Unlock()
		return &specHandle{store: secondStore, id: id, access: access}, nil
	}
	_, err = second.controller.history.Events(SessionPageRequest{Address: address, ThroughSeq: &through}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "session/not-found" {
		t.Fatalf("inspected incomplete = %#v", remote)
	}
}

// TestTransportServesColdHistoryAndDescriptorStates ports "serves cold
// ordinary history and validates every durable subagent descriptor state".
func TestTransportServesColdHistoryAndDescriptorStates(t *testing.T) {
	ordinaryStore := newSpecPersistence()
	ordinary := newTestHost(t, Options{})
	provideScriptedPersistence(t, ordinary.root, ordinaryStore)
	ordinaryStore.put(specHeader("transport-cold-ordinary", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	}), coldEvents(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`))
	through := 0
	page, err := ordinary.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "transport-cold-ordinary"}, ThroughSeq: &through,
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := transportSeqs(page); len(got) != 1 || got[0] != 0 {
		t.Fatalf("cold ordinary page = %v", got)
	}

	childAddress := SessionAddress{
		Kind: AddressSubagent, ParentSessionID: "transport-cold-parent",
		ChildSessionID: "transport-cold-child", Mode: "continuable",
	}
	childHeader := specHeader("transport-cold-child", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
		header.Origin = session.OriginSubagent
		header.ParentSession = "transport-cold-parent"
	})

	missingStore := newSpecPersistence()
	missing := newTestHost(t, Options{})
	provideScriptedPersistence(t, missing.root, missingStore)
	if _, err := sp.Register(missing.root, subagent.SubagentIdentityProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	missingStore.put(childHeader, nil)
	throughAny := -1
	_, err = missing.controller.history.Events(SessionPageRequest{Address: childAddress, ThroughSeq: &throughAny}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "subagent/catalog-diagnostic" || remote.Details["reason"] != "corrupt" {
		t.Fatalf("missing descriptor = %#v", remote)
	}

	corruptStore := newSpecPersistence()
	corrupt := newTestHost(t, Options{})
	provideScriptedPersistence(t, corrupt.root, corruptStore)
	if _, err := sp.Register(corrupt.root, subagent.SubagentIdentityProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	corruptStore.put(childHeader, coldEvents(t, `{"type":"subagent/descriptor","seq":0,"time":1,"data":{"version":"bad"}}`))
	zero := 0
	_, err = corrupt.controller.history.Events(SessionPageRequest{Address: childAddress, ThroughSeq: &zero}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "subagent/catalog-diagnostic" || remote.Details["reason"] != "corrupt" {
		t.Fatalf("corrupt descriptor = %#v", remote)
	}

	ordinaryChildStore := newSpecPersistence()
	ordinaryChild := newTestHost(t, Options{})
	provideScriptedPersistence(t, ordinaryChild.root, ordinaryChildStore)
	if _, err := sp.Register(ordinaryChild.root, subagent.SubagentIdentityProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	header := childHeader
	header.Origin = ""
	header.ParentSession = ""
	ordinaryChildStore.put(header, nil)
	_, err = ordinaryChild.controller.history.Events(SessionPageRequest{Address: childAddress, ThroughSeq: &throughAny}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "subagent/unauthorized" {
		t.Fatalf("ordinary child = %#v", remote)
	}
}

// TestTransportReportsAnUnavailableDescriptorWithoutTheUnit ports "reports an
// unavailable descriptor when an observed child has no projection value": a
// registry without the subagent unit leaves the key undefined (DSH
// `undefined`), which is distinct from the projected `null` corruption.
func TestTransportReportsAnUnavailableDescriptorWithoutTheUnit(t *testing.T) {
	h := newTestHost(t, Options{})
	child := h.createSession(t, "transport-missing-projection-child", &session.SessionHeaderMeta{
		Cwd: "/workspace", Origin: session.OriginSubagent, ParentSession: "transport-missing-projection-parent",
	})
	if _, err := child.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	through := 0
	_, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{
			Kind: AddressSubagent, ParentSessionID: "transport-missing-projection-parent",
			ChildSessionID: "transport-missing-projection-child", Mode: "continuable",
		}, ThroughSeq: &through,
	}, context.Background())
	if remote := remoteErrorOf(t, err); remote.Code != "subagent/catalog-diagnostic" || remote.Details["reason"] != "unsupported" {
		t.Fatalf("missing unit = %#v", remote)
	}
}

// TestTransportKeepsPagesProjectionFree ports "keeps pages projection-free and
// computes projections only for child authorization".
func TestTransportKeepsPagesProjectionFree(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-projected", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	snapshots := 0
	original := h.controller.history.observeSession
	h.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		if options.ProjectionMode == sessionquery.ProjectionModeAll {
			snapshots++
		}
		return transportObserve(h, original, sessionID, options)
	}
	through := 0
	if _, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, ThroughSeq: &through,
	}, context.Background()); err != nil {
		t.Fatal(err)
	}
	if snapshots != 0 {
		t.Fatalf("ordinary page requested %d projection baselines, want 0", snapshots)
	}

	childHost := newTestHost(t, Options{})
	if _, err := sp.Register(childHost.root, subagent.SubagentIdentityProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	childHost.createSession(t, "transport-projection-parent", &session.SessionHeaderMeta{Cwd: "/workspace"})
	child := childHost.createSession(t, "transport-projection-child", &session.SessionHeaderMeta{
		Cwd: "/workspace", Origin: session.OriginSubagent, ParentSession: "transport-projection-parent",
	})
	if _, err := child.Append("subagent/descriptor", map[string]any{
		"version": 3, "mode": "continuable", "provider": "test", "label": "child",
	}, nil); err != nil {
		t.Fatal(err)
	}
	childSnapshots := 0
	childOriginal := childHost.controller.history.observeSession
	childHost.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		if options.ProjectionMode == sessionquery.ProjectionModeAll {
			childSnapshots++
		}
		return transportObserve(childHost, childOriginal, sessionID, options)
	}
	if _, err := childHost.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{
			Kind: AddressSubagent, ParentSessionID: "transport-projection-parent",
			ChildSessionID: "transport-projection-child", Mode: "continuable",
		}, ThroughSeq: &through,
	}, context.Background()); err != nil {
		t.Fatal(err)
	}
	if childSnapshots != 1 {
		t.Fatalf("child page requested %d projection baselines, want 1", childSnapshots)
	}
}

// TestTransportKeepsPaginationContiguousAcrossReplacement ports "keeps
// message-aligned pagination contiguous across replacement source-event
// references".
func TestTransportKeepsPaginationContiguousAcrossReplacement(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-pagination", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	appendSurface := &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	userMessage := llm.CreateUserMessage(nil, llm.MessageSource{Kind: llm.SourceUser})
	if _, err := s.Append("user/message", userMessage, appendSurface); err != nil {
		t.Fatal(err)
	}
	firstReply, err := s.Append("assistant/message", map[string]any{"turn": 1, "step": 1, "message": map[string]any{}}, appendSurface)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("user/message", userMessage, appendSurface); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("assistant/message", map[string]any{"turn": 1, "step": 2, "message": map[string]any{}}, appendSurface); err != nil {
		t.Fatal(err)
	}
	summary, err := s.Append("fixture/summary", map[string]any{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := s.Append("user/message",
		llm.CreateUserMessage(nil, llm.MessageSource{Kind: llm.SourceTool}),
		&session.SurfaceIntent{
			SurfaceOp: session.ReplaceOp(1, 4),
			SourceEventSeqs: []session.SessionSeq{
				1, firstReply.Seq, 3, 4, summary.Seq,
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	through := int(replacement.Seq)
	max := 2
	page, err := h.controller.history.Events(SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through, MaxMessages: &max,
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []int{3, 4, 5, int(replacement.Seq)}
	got := transportSeqs(page)
	if len(got) != len(want) {
		t.Fatalf("page = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("page = %v, want %v", got, want)
		}
	}
	if !page.HasMore {
		t.Fatal("the page reported no earlier records")
	}
	before := 3
	one := 1
	older, err := h.controller.history.Events(SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through, BeforeSeq: &before, MaxMessages: &one,
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := transportSeqs(older); len(got) != 1 || got[0] != 2 {
		t.Fatalf("older page = %v, want [2]", got)
	}
}

// TestTransportKeepsCitedSourceEventsInTheOwningPage ports "keeps cited source
// events in the page that owns their appended message".
func TestTransportKeepsCitedSourceEventsInTheOwningPage(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-pagination-sources", &session.SessionHeaderMeta{Cwd: "/workspace"})
	source, err := s.Append("fixture/source", map[string]any{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("user/message",
		llm.CreateUserMessage(nil, llm.MessageSource{Kind: llm.SourceTool}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp, SourceEventSeqs: []session.SessionSeq{source.Seq}},
	); err != nil {
		t.Fatal(err)
	}
	through := 1
	one := 1
	page, err := h.controller.history.Events(SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through, MaxMessages: &one,
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := transportSeqs(page); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("page = %v, want [0 1]", got)
	}
	if page.HasMore {
		t.Fatal("the page reported earlier records")
	}
}

// TestTransportEndsFollowersWhenTheControllerUnloads ports "ends active
// followers when the owning Controller unloads".
func TestTransportEndsFollowersWhenTheControllerUnloads(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "transport-unload", &session.SessionHeaderMeta{Cwd: "/workspace"})
	owner := cordis.Root()
	t.Cleanup(func() { _ = owner.DisposeAll() })
	web := NewWebController(owner, h.controller.history, func(observation *sessionquery.SessionObservation) {
		observation.Dispose()
	})
	follow := startWebFollow(web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	transportSnapshot(t, follow.next(t))
	if err := owner.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-follow.done:
		if err != nil {
			t.Fatalf("follow = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the follow outlived its owning controller")
	}
	follow.cancel()
}

// ensure the agent package stays referenced by the fixtures this port grows.
var _ = agent.StatusIdle
