// Port of DSH packages/client/ui-trajectory/tests/tool-results.host.spec.ts
// against the real `sessions` store and real `tools/result` /
// `session/event` / `session/disposed` payloads, plus the Remote through the
// real Gateway.

package uitrajectory

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

type harness struct {
	t        *testing.T
	root     cordis.Context
	sessions *session.SessionStore
	feature  *cordis.Fiber
	results  *SessionToolResults
	agent    *agenttest.Stub
	call     int
	detach   map[session.SessionID]func()
}

func setup(t *testing.T, config map[string]any) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &harness{t: t, root: root, detach: map[session.SessionID]func(){}}
	for _, plugin := range []cordis.Plugin{registry.Plugin{}, session.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.sessions, _ = cordis.Get(root, session.Key)
	h.mountFeature(config)
	h.agent = agenttest.WithSession(root, h.create("live-values"))
	return h
}

func (h *harness) mountFeature(config map[string]any) {
	h.t.Helper()
	if config == nil {
		config = map[string]any{}
	}
	fiber, err := h.root.Plugin(Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		h.t.Fatal(err)
	}
	h.feature = fiber
	h.results, _ = cordis.Require(h.root, Key)
}

// create announces one Session in the real store and keeps its detach
// disposer so a test can unload it.
func (h *harness) create(id string) *session.Session {
	h.t.Helper()
	created, err := h.sessions.Prepare(session.SessionID(id), nil)
	if err == nil {
		var detach func()
		if detach, err = h.sessions.Enter(created); err == nil {
			if err = h.sessions.Announce(created); err == nil {
				h.detach[created.ID()] = detach
			}
		}
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return created
}

// unload removes one Session from the store, which publishes
// `session/disposed` exactly as DSH's fixture does.
func (h *harness) unload(s *session.Session) {
	h.t.Helper()
	detach, ok := h.detach[s.ID()]
	if !ok {
		h.t.Fatalf("session %q is not entered", s.ID())
	}
	detach()
	delete(h.detach, s.ID())
}

// append commits one Session event through the store's append feed.
func (h *harness) append(s *session.Session, kind string, data map[string]any) float64 {
	h.t.Helper()
	var surface *session.SurfaceIntent
	if kind == "tool/result" {
		surface = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	event, err := s.Append(kind, data, surface)
	if err != nil {
		h.t.Fatal(err)
	}
	return float64(event.Seq)
}

// execute runs one tool call: its result notification, then its committed
// `tool/result` event (when commit is true).
func (h *harness) execute(agent *agenttest.Stub, callID string, value any, isError, commit bool) float64 {
	encoded, err := json.Marshal(value)
	if err != nil {
		h.t.Fatal(err)
	}
	// The pipeline emits the normalized result by value (see
	// tools.ToolExecutionPipeline.notifyResult).
	h.root.Emit(tools.EventResult, &tools.ToolExecution{Agent: agent, CallID: llm.ToolCallID(callID)},
		tools.ToolExecutionResult{IsError: isError, Value: encoded})
	if !commit {
		return -1
	}
	return h.append(agent.Session(), "tool/result", map[string]any{"message": map[string]any{"toolCallId": callID}})
}

func (h *harness) run(value any) float64 {
	h.call++
	return h.execute(h.agent, fmt.Sprintf("value-call-%d", h.call), value, false, true)
}

type observer struct {
	items  chan SessionToolResultValue
	done   chan struct{}
	cancel context.CancelFunc
}

func (h *harness) watch(seq float64, sessionID string) *observer {
	h.t.Helper()
	if sessionID == "" {
		sessionID = string(h.agent.Session().ID())
	}
	signal, cancel := context.WithCancel(context.Background())
	o := &observer{items: make(chan SessionToolResultValue), done: make(chan struct{}), cancel: cancel}
	results := h.results
	go func() {
		defer close(o.done)
		_ = results.Watch(SessionToolResultRequest{SessionID: sessionID, Seq: seq}, signal, func(v SessionToolResultValue) error {
			select {
			case o.items <- v:
				return nil
			case <-signal.Done():
				return signal.Err()
			}
		})
	}()
	h.t.Cleanup(cancel)
	return o
}

func (o *observer) next(t *testing.T) (SessionToolResultValue, bool) {
	t.Helper()
	select {
	case v := <-o.items:
		return v, true
	case <-o.done:
		return SessionToolResultValue{}, false
	case <-time.After(5 * time.Second):
		t.Fatal("no value")
	}
	return SessionToolResultValue{}, false
}

func expectValue(t *testing.T, o *observer, want SessionToolResultValue) {
	t.Helper()
	got, ok := o.next(t)
	if !ok || got.Available != want.Available || !reflect.DeepEqual(got.Value, want.Value) {
		t.Fatalf("got %+v (%v), want %+v", got, ok, want)
	}
}

var unavailable = SessionToolResultValue{}

func available(v any) SessionToolResultValue {
	return SessionToolResultValue{Available: true, Value: v}
}

func TestRetainsFinalLiveValues(t *testing.T) {
	for _, value := range []any{nil, false, 0.0, "", map[string]any{"answer": 42.0}} {
		h := setup(t, nil)
		seq := h.run(value)
		expectValue(t, h.watch(seq, ""), available(value))
	}
}

func TestConfig(t *testing.T) {
	defaults, err := Config.Validate(map[string]any{})
	if err != nil || defaults.(map[string]any)["maxResultsPerSession"] != float64(1000) {
		t.Fatal(defaults, err)
	}
	for _, bad := range []any{0, -1, 1.5} {
		if _, err := Config.Validate(map[string]any{"maxResultsPerSession": bad}); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestRetainsLatestResultsAndInvalidatesEvicted(t *testing.T) {
	h := setup(t, map[string]any{"maxResultsPerSession": 3})
	first := h.run(42.0)
	second := h.run(42.0)
	h.run(42.0)
	o := h.watch(first, "")
	expectValue(t, o, available(42.0))
	latest := h.run(42.0)
	expectValue(t, o, unavailable)
	expectValue(t, h.watch(first, ""), unavailable)
	expectValue(t, h.watch(second, ""), available(42.0))
	expectValue(t, h.watch(latest, ""), available(42.0))
}

func TestLimitPerSession(t *testing.T) {
	h := setup(t, map[string]any{"maxResultsPerSession": 1})
	first := h.run(nil)
	other := agenttest.WithSession(h.root, h.create("other-values"))
	otherSeq := h.execute(other, "other-call", nil, false, true)
	expectValue(t, h.watch(first, ""), available(nil))
	latest := h.run(nil)
	expectValue(t, h.watch(first, ""), unavailable)
	expectValue(t, h.watch(latest, ""), available(nil))
	expectValue(t, h.watch(otherSeq, "other-values"), available(nil))
}

func TestPendingPTCResultsCountTowardLimit(t *testing.T) {
	h := setup(t, map[string]any{"maxResultsPerSession": 2})
	first := h.run(false)
	o := h.watch(first, "")
	expectValue(t, o, available(false))
	ids := []string{"pending-1", "pending-2", "pending-3"}
	for _, id := range ids {
		h.execute(h.agent, id, false, false, false)
	}
	expectValue(t, o, unavailable)
	for index, id := range ids {
		seq := h.append(h.agent.Session(), "tool/ptc-dispatch", map[string]any{"subCallId": id})
		want := available(false)
		if index == 0 {
			want = unavailable
		}
		expectValue(t, h.watch(seq, ""), want)
	}
}

func TestReleasesOnUnloadNeverRestores(t *testing.T) {
	h := setup(t, nil)
	seq := h.run(1.0)
	o := h.watch(seq, "")
	expectValue(t, o, available(1.0))
	h.unload(h.agent.Session())
	expectValue(t, o, unavailable)
	h.create(string(h.agent.Session().ID()))
	expectValue(t, h.watch(seq, ""), unavailable)
}

func TestFailedAndHistoricalResultsUnavailable(t *testing.T) {
	h := setup(t, nil)
	expectValue(t, h.watch(0, ""), unavailable)
	failed := h.execute(h.agent, "failed-call", 1.0, true, true)
	expectValue(t, h.watch(failed, ""), unavailable)
	// A result whose Session is not the live instance is ignored.
	stale := agenttest.New(h.root, string(h.agent.Session().ID()), "")
	h.execute(stale, "stale", 1.0, false, false)
	seq := h.append(h.agent.Session(), "tool/result", map[string]any{"message": map[string]any{"toolCallId": "stale"}})
	expectValue(t, h.watch(seq, ""), unavailable)
}

func TestConcurrentObservers(t *testing.T) {
	h := setup(t, nil)
	h.execute(h.agent, "observed:ptc:1", 42.0, false, false)
	seq := float64(h.agent.Session().Seq())
	first, second := h.watch(seq, ""), h.watch(seq, "")
	expectValue(t, first, unavailable)
	expectValue(t, second, unavailable)
	first.cancel()
	h.append(h.agent.Session(), "tool/ptc-dispatch", map[string]any{"subCallId": "observed:ptc:1"})
	expectValue(t, second, available(42.0))
}

// A pending PTC value is published under the committed event's sequence.
func TestPairsPTCDispatchWithCommittedSequence(t *testing.T) {
	h := setup(t, nil)
	h.execute(h.agent, "nested:ptc:1", map[string]any{"answer": 42.0}, false, false)
	seq := h.append(h.agent.Session(), "tool/ptc-dispatch", map[string]any{
		"rootCallId": "nested", "parentCallId": "nested", "subCallId": "nested:ptc:1",
		"name": "value", "arguments": map[string]any{}, "isError": false,
	})
	expectValue(t, h.watch(seq, ""), available(map[string]any{"answer": 42.0}))
}

// Closing one inspector keeps the retained value for a later one.
func TestClosingOneInspectorKeepsTheValue(t *testing.T) {
	h := setup(t, nil)
	seq := h.run(map[string]any{"answer": 42.0})
	first := h.watch(seq, "")
	expectValue(t, first, available(map[string]any{"answer": 42.0}))
	first.cancel()
	<-first.done
	expectValue(t, h.watch(seq, ""), available(map[string]any{"answer": 42.0}))
}

// A cold read stays unavailable after a Session with no retained results
// unloads.
func TestColdReadAfterUnloadWithoutResults(t *testing.T) {
	h := setup(t, nil)
	id := string(h.agent.Session().ID())
	h.unload(h.agent.Session())
	expectValue(t, h.watch(0, id), unavailable)
}

func TestOwnerDisposeEndsObservers(t *testing.T) {
	h := setup(t, nil)
	o := h.watch(h.run(1.0), "")
	o.next(t)
	if err := h.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if _, ok := o.next(t); ok {
		t.Fatal("observer continued")
	}
}

func TestRemountRetainsNothing(t *testing.T) {
	h := setup(t, nil)
	seq := h.run(1.0)
	o := h.watch(seq, "")
	o.next(t)
	if err := h.feature.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := o.next(t); ok {
		t.Fatal("observer continued")
	}
	if _, ok := h.root.Get(Key); ok {
		t.Fatal("service kept")
	}
	missed := h.run(2.0)
	h.mountFeature(nil)
	expectValue(t, h.watch(seq, ""), unavailable)
	expectValue(t, h.watch(missed, ""), unavailable)
}

func TestPreAbortedSignal(t *testing.T) {
	h := setup(t, nil)
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	if err := h.results.Watch(SessionToolResultRequest{SessionID: string(h.agent.Session().ID())}, signal, func(SessionToolResultValue) error { called = true; return nil }); err != nil || called {
		t.Fatal(err, called)
	}
}

func TestWatchThroughGateway(t *testing.T) {
	h := setup(t, nil)
	if _, err := h.root.Plugin(gateway.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	seq := h.run(map[string]any{"answer": 42.0})
	service, _ := cordis.Require(h.root, gateway.Key)
	peer, err := connection.NewPeer(h.root, connection.PeerOptions{Principal: connection.Principal{Kind: "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := json.RawMessage(`{"sessionId":"live-values","seq":` + json.Number(jsonFloat(seq)).String() + `}`)
	stream, err := service.Stream(gateway.InvokeRemoteRequest{Namespace: Namespace, Method: "watch", Peer: peer, Signal: signal, Args: map[string]json.RawMessage{"request": request}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	item, ok, err := stream.Next(signal)
	encoded, _ := json.Marshal(item)
	if err != nil || !ok || string(encoded) != `{"available":true,"value":{"answer":42}}` {
		t.Fatal(string(encoded), ok, err)
	}
	if _, err := service.Stream(gateway.InvokeRemoteRequest{Namespace: Namespace, Method: "watch", Peer: peer, Signal: signal,
		Args: map[string]json.RawMessage{"request": json.RawMessage(`{"sessionId":"x","seq":1,"extra":true}`)}}); err == nil {
		// Strict codec failures surface on the first Next for streams.
		s, _ := service.Stream(gateway.InvokeRemoteRequest{Namespace: Namespace, Method: "watch", Peer: peer, Signal: signal,
			Args: map[string]json.RawMessage{"request": json.RawMessage(`{"sessionId":"x","seq":1,"extra":true}`)}})
		if _, _, err := s.Next(signal); err == nil {
			t.Fatal("strict request accepted")
		}
		s.Close()
	}
}

func jsonFloat(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}
