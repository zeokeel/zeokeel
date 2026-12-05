// Port of DSH packages/client/ui-session-status/tests/status.host.spec.ts
// against the real `sessions` store and a fake `sessionPersistence` /
// `remoteAccess` (DSH's spec stubs the latter two), plus the Remote methods
// through the real Gateway.

package uisessionstatus

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// fakePersistence stands in for the durable store: the spec only exercises
// `Stat`.
type fakePersistence struct {
	sessionpersistence.SessionPersistence
	mu   sync.Mutex
	stat func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error)
}

func (f *fakePersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	f.mu.Lock()
	stat := f.stat
	f.mu.Unlock()
	if stat == nil {
		return nil, nil
	}
	return stat(string(id))
}

func (f *fakePersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

type fakeAccess struct {
	mu     sync.Mutex
	allows func(resource gateway.RemoteAccessResource) bool
	follow func(invocation *gateway.Invocation, yield func(remoteaccess.RemoteAccessFrame) error) error
}

func (f *fakeAccess) Decide(gateway.AccessRequest) gateway.AccessDecision {
	return gateway.AccessDecision{Kind: "allow"}
}

func (f *fakeAccess) Allows(_ *gateway.Invocation, resource gateway.RemoteAccessResource) bool {
	f.mu.Lock()
	allows := f.allows
	f.mu.Unlock()
	return allows == nil || allows(resource)
}

func (f *fakeAccess) Follow(invocation *gateway.Invocation, yield func(remoteaccess.RemoteAccessFrame) error) error {
	f.mu.Lock()
	follow := f.follow
	f.mu.Unlock()
	if follow != nil {
		return follow(invocation, yield)
	}
	if err := yield(remoteaccess.OwnerBaseline{Type: "baseline", Owner: true}); err != nil {
		return err
	}
	<-invocation.Signal.Done()
	return nil
}

type providers struct {
	persistence *fakePersistence
	access      *fakeAccess
}

func (providers) Name() string { return "session-fixtures" }
func (p providers) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(p.persistence)); err != nil {
		return err
	}
	_, err := ctx.Provide(gateway.RemoteAccessKey, gateway.RemoteAccess(p.access))
	return err
}

type harness struct {
	t        *testing.T
	root     cordis.Context
	fixture  providers
	sessions *session.SessionStore
	fiber    *cordis.Fiber
	service  *SessionStatusService
}

func mount(t *testing.T, before func(h *harness)) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &harness{t: t, root: root, fixture: providers{persistence: &fakePersistence{}, access: &fakeAccess{}}}
	for _, plugin := range []cordis.Plugin{registry.Plugin{}, session.Plugin{}, h.fixture} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.sessions, _ = cordis.Get(h.root, session.Key)
	if before != nil {
		before(h)
	}
	h.start(t)
	return h
}

func (h *harness) start(t *testing.T) {
	t.Helper()
	fiber, err := h.root.Plugin(Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	h.fiber = fiber
	h.service, err = cordis.Require(h.root, Key)
	if err != nil {
		t.Fatal(err)
	}
}

// live creates and announces one Session in the real store.
func (h *harness) live(t *testing.T, id string) *session.Session {
	t.Helper()
	created, err := h.sessions.Create(h.root, session.SessionID(id), nil)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// end appends the `turn/start` and `turn/end` pair of one turn, which is what
// the store's `session/event` feed publishes.
func (h *harness) end(s *session.Session, turn int, reason string) {
	if _, err := s.Append("turn/start", map[string]any{"turn": turn}, nil); err != nil {
		h.t.Fatal(err)
	}
	if _, err := s.Append("turn/end", map[string]any{"turn": turn, "reason": map[string]any{"kind": reason}}, nil); err != nil {
		h.t.Fatal(err)
	}
}

type follow struct {
	frames chan SessionReadFrame
	done   chan error
	cancel context.CancelFunc
}

func (h *harness) follow(inv *gateway.Invocation) *follow {
	signal, cancel := context.WithCancel(context.Background())
	if inv == nil {
		inv = &gateway.Invocation{}
	}
	inv.Signal = signal
	f := &follow{frames: make(chan SessionReadFrame), done: make(chan error, 1), cancel: cancel}
	go func() {
		f.done <- h.service.Follow(inv, func(frame SessionReadFrame) error {
			select {
			case f.frames <- frame:
				return nil
			case <-signal.Done():
				return signal.Err()
			}
		})
		close(f.frames)
	}()
	return f
}

func (f *follow) next(t *testing.T) (SessionReadFrame, bool) {
	t.Helper()
	select {
	case frame, ok := <-f.frames:
		return frame, ok
	case <-time.After(5 * time.Second):
		t.Fatal("no frame")
	}
	return SessionReadFrame{}, false
}

func (f *follow) result(t *testing.T) error {
	t.Helper()
	for range f.frames {
	}
	return <-f.done
}

func (h *harness) baseline(t *testing.T) []SessionReadState {
	t.Helper()
	f := h.follow(nil)
	defer f.cancel()
	frame, ok := f.next(t)
	if !ok || frame.Type != "baseline" {
		t.Fatal("missing reading baseline")
	}
	return frame.Items
}

func mark(t *testing.T, h *harness, id string, action SessionReadAction) {
	t.Helper()
	if err := h.service.Mark(context.Background(), id, action); err != nil {
		t.Fatal(err)
	}
}

func codeOf(err error) string {
	if remote := protocol.RemoteErrorOf(err); remote != nil {
		return remote.Code
	}
	return ""
}

func TestNoReminderForPriorHistory(t *testing.T) {
	var history *session.Session
	h := mount(t, func(h *harness) {
		history = h.live(t, "history")
		h.end(history, 7, "completed")
	})
	if got := h.baseline(t); len(got) != 0 {
		t.Fatal(got)
	}
	h.end(history, 8, "completed")
	if got := h.baseline(t); len(got) != 1 || got[0].CompletedTurn != 8 || got[0].ReadTurn != 0 {
		t.Fatal(got)
	}
}

// A Session restored from stored history raises no reminder: a replayed
// `turn/end` reaches no listener.
func TestNoReminderForRestoredHistory(t *testing.T) {
	h := mount(t, nil)
	seed := []session.SessionEvent{{Type: "turn/end",
		Data: sf.NewObject("turn", float64(7), "reason", sf.NewObject("kind", "completed"))}}
	if _, err := h.sessions.Create(h.root, "restored", &session.CreateSessionOptions{Seed: seed}); err != nil {
		t.Fatal(err)
	}
	if got := h.baseline(t); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRecordsFailedTurn(t *testing.T) {
	h := mount(t, nil)
	s := h.live(t, "failed")
	h.end(s, 1, "error")
	if got := h.baseline(t); got[0].CompletedTurn != 1 || !got[0].Failed {
		t.Fatal(got)
	}
	h.end(s, 2, "completed")
	if got := h.baseline(t); got[0].CompletedTurn != 2 || got[0].Failed {
		t.Fatal(got)
	}
}

func TestMarksBroadcastAndLaterCompletionsStayUnread(t *testing.T) {
	h := mount(t, nil)
	s := h.live(t, "shared")
	h.end(s, 1, "completed")
	left, right := h.follow(nil), h.follow(nil)
	defer left.cancel()
	defer right.cancel()
	opening, _ := left.next(t)
	right.next(t)
	mark(t, h, string(s.ID()), SessionReadAction{Type: "read", ThroughTurn: opening.Items[0].CompletedTurn})
	read := SessionReadState{SessionID: string(s.ID()), CompletedTurn: 1, ReadTurn: 1}
	for _, f := range []*follow{left, right} {
		if frame, _ := f.next(t); frame.Type != "changed" || *frame.State != read {
			t.Fatal(frame)
		}
	}
	mark(t, h, string(s.ID()), SessionReadAction{Type: "unread"})
	h.end(s, 2, "completed")
	mark(t, h, string(s.ID()), SessionReadAction{Type: "acknowledge", ThroughTurn: 1})
	want := read
	want.CompletedTurn, want.ManualUnread = 2, true
	if got := h.baseline(t); !slices.Equal(got, []SessionReadState{want}) {
		t.Fatal(got)
	}
	mark(t, h, string(s.ID()), SessionReadAction{Type: "read", ThroughTurn: 1})
	want.ManualUnread = false
	if got := h.baseline(t); !slices.Equal(got, []SessionReadState{want}) {
		t.Fatal(got)
	}
	mark(t, h, string(s.ID()), SessionReadAction{Type: "acknowledge", ThroughTurn: 9})
	mark(t, h, string(s.ID()), SessionReadAction{Type: "acknowledge", ThroughTurn: 0})
	want.ReadTurn = 2
	if got := h.baseline(t); !slices.Equal(got, []SessionReadState{want}) {
		t.Fatal(got)
	}
}

func TestFiltersByAccessAndRejectsMissing(t *testing.T) {
	h := mount(t, nil)
	visible, hidden := h.live(t, "visible"), h.live(t, "hidden")
	h.end(visible, 1, "completed")
	h.end(hidden, 1, "completed")
	h.fixture.access.allows = func(r gateway.RemoteAccessResource) bool { return r.Kind != "session" || r.ID != string(hidden.ID()) }
	if got := h.baseline(t); len(got) != 1 || got[0].SessionID != string(visible.ID()) {
		t.Fatal(got)
	}
	f := h.follow(nil)
	defer f.cancel()
	f.next(t)
	h.end(hidden, 2, "completed")
	h.end(visible, 2, "completed")
	if frame, _ := f.next(t); frame.State.SessionID != string(visible.ID()) || frame.State.CompletedTurn != 2 {
		t.Fatal(frame)
	}
	err := h.service.Mark(context.Background(), "missing", SessionReadAction{Type: "unread"})
	if codeOf(err) != CodeNotFound || err.Error() != "Session no longer exists" {
		t.Fatal(err)
	}
}

func TestMarksColdHistory(t *testing.T) {
	h := mount(t, nil)
	h.fixture.persistence.stat = func(string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return &sessionpersistence.SessionPersistenceSnapshot{}, nil
	}
	mark(t, h, "cold", SessionReadAction{Type: "unread"})
	if got := h.baseline(t); !slices.Equal(got, []SessionReadState{{SessionID: "cold", ManualUnread: true}}) {
		t.Fatal(got)
	}
}

func TestClosesIdleFollowerOnDispose(t *testing.T) {
	h := mount(t, nil)
	f := h.follow(nil)
	f.next(t)
	if err := h.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if err := f.result(t); err != nil {
		t.Fatal(err)
	}
}

func TestAccessChangeEndsGeneration(t *testing.T) {
	h := mount(t, nil)
	change := make(chan struct{})
	h.fixture.access.follow = func(inv *gateway.Invocation, yield func(remoteaccess.RemoteAccessFrame) error) error {
		if err := yield(remoteaccess.Baseline{Type: "baseline"}); err != nil {
			return err
		}
		<-change
		return yield(remoteaccess.Upsert{Type: "upsert"})
	}
	f := h.follow(nil)
	defer f.cancel()
	f.next(t)
	close(change)
	if err := f.result(t); err != nil {
		t.Fatal(err)
	}
}

func TestReportsFailedAccessStream(t *testing.T) {
	h := mount(t, nil)
	h.fixture.access.follow = func(_ *gateway.Invocation, yield func(remoteaccess.RemoteAccessFrame) error) error {
		_ = yield(remoteaccess.OwnerBaseline{Type: "baseline", Owner: true})
		return errors.New("access stream failed")
	}
	f := h.follow(nil)
	defer f.cancel()
	f.next(t)
	err := f.result(t)
	if codeOf(err) != CodeUnavailable || !strings.Contains(err.Error(), "could not be updated: Error: access stream failed.") {
		t.Fatal(err)
	}
}

// The access watcher stops even when the consumer pauses after the baseline.
func TestCancelsAccessWatcherWithPausedConsumer(t *testing.T) {
	h := mount(t, nil)
	stopped := make(chan struct{})
	h.fixture.access.follow = func(inv *gateway.Invocation, yield func(remoteaccess.RemoteAccessFrame) error) error {
		defer close(stopped)
		if err := yield(remoteaccess.Baseline{Type: "baseline"}); err != nil {
			return err
		}
		<-inv.Signal.Done()
		return nil
	}
	f := h.follow(nil)
	defer f.cancel()
	f.next(t)
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the access watcher was still running")
	}
	f.result(t)
}

// Completions are recorded without a Session flush: `session/flush` is never
// dispatched.
func TestRecordsCompletionsWithoutFlush(t *testing.T) {
	h := mount(t, nil)
	flushes := 0
	if _, err := h.root.On(session.EventSessionFlush, func([]cordis.Value) cordis.EventResult {
		flushes++
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	s := h.live(t, "memory-only")
	h.end(s, 1, "completed")
	if got := h.baseline(t); len(got) != 1 || got[0].CompletedTurn != 1 || got[0].ReadTurn != 0 {
		t.Fatal(got)
	}
	if flushes != 0 {
		t.Fatalf("flush dispatched %d times", flushes)
	}
}

func TestReloadDiscardsRecords(t *testing.T) {
	h := mount(t, nil)
	s := h.live(t, "restart")
	h.end(s, 1, "completed")
	mark(t, h, string(s.ID()), SessionReadAction{Type: "unread"})
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	h.start(t)
	if got := h.baseline(t); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRechecksSessionOpenedDuringLookup(t *testing.T) {
	h := mount(t, nil)
	release := make(chan struct{})
	h.fixture.persistence.stat = func(string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		<-release
		return &sessionpersistence.SessionPersistenceSnapshot{}, nil
	}
	done := make(chan error, 1)
	go func() {
		done <- h.service.Mark(context.Background(), "opening", SessionReadAction{Type: "read", ThroughTurn: 0})
	}()
	time.Sleep(10 * time.Millisecond)
	s := h.live(t, "opening")
	h.end(s, 1, "completed")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := h.baseline(t); got[0].CompletedTurn != 1 || got[0].ReadTurn != 0 {
		t.Fatal(got)
	}
}

// A pending mark is discarded without waiting for metadata, whether the
// service fiber or the whole Host is torn down.
func TestDiscardsPendingMarksOnTeardown(t *testing.T) {
	for _, owner := range []string{"service", "Host"} {
		t.Run(owner, func(t *testing.T) {
			h := mount(t, nil)
			release := make(chan struct{})
			h.fixture.persistence.stat = func(string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
				<-release
				return &sessionpersistence.SessionPersistenceSnapshot{}, nil
			}
			f := h.follow(nil)
			f.next(t)
			done := make(chan error, 1)
			go func() { done <- h.service.Mark(context.Background(), "closing", SessionReadAction{Type: "unread"}) }()
			time.Sleep(10 * time.Millisecond)
			var err error
			if owner == "Host" {
				err = h.root.DisposeAll()
			} else {
				err = h.fiber.Dispose()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := f.result(t); err != nil {
				t.Fatal(err)
			}
			if err := h.service.Mark(context.Background(), "closing", SessionReadAction{Type: "read"}); codeOf(err) != CodeUnavailable {
				t.Fatal(err)
			}
			if err := h.follow(nil).result(t); codeOf(err) != CodeUnavailable {
				t.Fatal(err)
			}
			close(release)
			if err := <-done; codeOf(err) != CodeUnavailable {
				t.Fatal(err)
			}
		})
	}
}

// A read position that arrives after the metadata lookup still sees the
// completion recorded meanwhile, so it stays unread.
func TestEarlierReadPositionAfterMetadataLookup(t *testing.T) {
	h := mount(t, nil)
	release := make(chan struct{})
	h.fixture.persistence.stat = func(string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		<-release
		return &sessionpersistence.SessionPersistenceSnapshot{}, nil
	}
	done := make(chan error, 1)
	go func() {
		done <- h.service.Mark(context.Background(), "opening-completed", SessionReadAction{Type: "read", ThroughTurn: 0})
	}()
	time.Sleep(10 * time.Millisecond)
	h.end(h.live(t, "opening-completed"), 1, "completed")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := h.baseline(t); len(got) != 1 || got[0].CompletedTurn != 1 || got[0].ReadTurn != 0 {
		t.Fatal(got)
	}
}

func TestMetadataFailureKeepsOthers(t *testing.T) {
	h := mount(t, nil)
	h.fixture.persistence.stat = func(string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return nil, errors.New("metadata unavailable")
	}
	if err := h.service.Mark(context.Background(), "failed", SessionReadAction{Type: "unread"}); codeOf(err) != CodeUnavailable {
		t.Fatal(err)
	}
	s := h.live(t, "healthy")
	h.end(s, 1, "completed")
	if got := h.baseline(t); got[0].SessionID != "healthy" {
		t.Fatal(got)
	}
}

func TestArbitrarySessionIDs(t *testing.T) {
	h := mount(t, nil)
	ids := []string{"thread.42", "user/1", "..", strings.Repeat("a", 200), "�"}
	for _, id := range ids {
		h.end(h.live(t, id), 1, "completed")
	}
	got := []string{}
	for _, record := range h.baseline(t) {
		got = append(got, record.SessionID)
	}
	slices.Sort(got)
	slices.Sort(ids)
	if !slices.Equal(got, ids) {
		t.Fatal(got)
	}
}

func TestFollowerIgnoresLateUpdates(t *testing.T) {
	follower := NewSessionReadFollower()
	signal, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- follower.Read(signal, func(SessionReadFrame) error { t.Error("late frame"); return nil })
	}()
	cancel()
	follower.Push(SessionReadFrame{Type: "changed", State: &SessionReadState{SessionID: "closed", CompletedTurn: 1}})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFollowerPreservesFirstFailure(t *testing.T) {
	follower := NewSessionReadFollower()
	signal, cancel := context.WithCancel(context.Background())
	failure := errors.New("failed")
	follower.Close(failure)
	cancel()
	follower.Close(nil)
	if err := follower.Read(signal, func(SessionReadFrame) error { return nil }); err != failure {
		t.Fatal(err)
	}
}

func TestZeroTurnSessionMarkedUnreadThenRead(t *testing.T) {
	h := mount(t, nil)
	s := h.live(t, "first-turn")
	mark(t, h, string(s.ID()), SessionReadAction{Type: "unread"})
	mark(t, h, string(s.ID()), SessionReadAction{Type: "read", ThroughTurn: 0})
	h.end(s, 1, "completed")
	if got := h.baseline(t); got[0].CompletedTurn != 1 || got[0].ReadTurn != 0 {
		t.Fatal(got)
	}
}

func TestWireThroughGateway(t *testing.T) {
	h := mount(t, nil)
	if _, err := h.root.Plugin(gateway.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	s := h.live(t, "wire")
	h.end(s, 3, "completed")
	service, _ := cordis.Require(h.root, gateway.Key)
	peer, err := connection.NewPeer(h.root, connection.PeerOptions{Principal: connection.Principal{Kind: "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(action string) error {
		_, err := service.Invoke(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "mark", Peer: peer,
			Args: map[string]json.RawMessage{"sessionId": json.RawMessage(`"wire"`), "action": json.RawMessage(action)}})
		return err
	}
	if err := invoke(`{"type":"read","throughTurn":2}`); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"type":"read"}`, `{"type":"unread","throughTurn":1}`, `{"type":"other"}`} {
		if err := invoke(bad); codeOf(err) != gateway.CodeInputInvalid {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	if _, err := service.Invoke(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "mark", Peer: peer,
		Args: map[string]json.RawMessage{"sessionId": json.RawMessage(`"gone"`), "action": json.RawMessage(`{"type":"unread"}`)}}); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := service.Stream(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "follow", Peer: peer, Signal: signal, Args: map[string]json.RawMessage{}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	item, ok, err := stream.Next(signal)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	encoded, _ := json.Marshal(item)
	if string(encoded) != `{"type":"baseline","items":[{"sessionId":"wire","completedTurn":3,"failed":false,"readTurn":2,"manualUnread":false}]}` {
		t.Fatal(string(encoded))
	}
	h.end(s, 4, "error")
	item, _, _ = stream.Next(signal)
	encoded, _ = json.Marshal(item)
	if string(encoded) != `{"type":"changed","state":{"sessionId":"wire","completedTurn":4,"failed":true,"readTurn":2,"manualUnread":false}}` {
		t.Fatal(string(encoded))
	}
}
