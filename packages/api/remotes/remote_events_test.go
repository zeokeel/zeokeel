// Port of DSH packages/api/remotes/tests/remote-events.host.spec.ts.

package remotes

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/scope"
)

type gatewayProbe struct {
	mu       sync.Mutex
	source   gateway.TypertRemoteEventSource
	host     *gateway.RemoteEventHostInfo
	removals int
}

func (g *gatewayProbe) RegisterRemoteEvents(source gateway.TypertRemoteEventSource, host gateway.RemoteEventHostInfo) (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.source, g.host = source, &host
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.source, g.host = nil, nil
		g.removals++
	}, nil
}

type probePlugin struct{ probe *gatewayProbe }

func (probePlugin) Name() string { return "gateway-probe" }
func (p probePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(GatewayKey, RemoteEventRegistrar(p.probe))
	return err
}

func setup(t *testing.T) (cordis.Context, *gatewayProbe, *cordis.Fiber) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	probe := &gatewayProbe{}
	if _, err := root.Plugin(probePlugin{probe}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return root, probe, fiber
}

func (g *gatewayProbe) open(t *testing.T) (<-chan gateway.TypertRemoteEventDispatch, context.CancelCauseFunc) {
	t.Helper()
	g.mu.Lock()
	source := g.source
	g.mu.Unlock()
	if source == nil {
		t.Fatal("fixture Gateway has no Remote event source")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(nil) })
	return source(ctx), cancel
}

func next(t *testing.T, stream <-chan gateway.TypertRemoteEventDispatch) (gateway.TypertRemoteEventDispatch, bool) {
	t.Helper()
	select {
	case dispatch, ok := <-stream:
		return dispatch, ok
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a dispatch")
		return nil, false
	}
}

func notification(t *testing.T, stream <-chan gateway.TypertRemoteEventDispatch) *gateway.TypertRemoteEventFrame {
	t.Helper()
	dispatch, ok := next(t, stream)
	frame, isFrame := dispatch.(*gateway.TypertRemoteEventFrame)
	if !ok || !isFrame {
		t.Fatalf("expected a notification, got %#v", dispatch)
	}
	return frame
}

func argsJSON(frame *gateway.TypertRemoteEventFrame) string {
	encoded, _ := json.Marshal(frame.Args)
	return frame.Event + " " + string(encoded)
}

func TestRegistersTheHostHome(t *testing.T) {
	_, probe, fiber := setup(t)
	if probe.host == nil || probe.host.Home == "" {
		t.Fatalf("host %+v", probe.host)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if probe.host != nil || probe.removals != 1 {
		t.Fatalf("host %+v removals %d", probe.host, probe.removals)
	}
}

func TestAllowlistHasThirtyOneEntries(t *testing.T) {
	if len(APIRemoteForwardedEvents) != 31 {
		t.Fatalf("got %d entries", len(APIRemoteForwardedEvents))
	}
}

func TestEachClientStreamHasAnIndependentQueue(t *testing.T) {
	root, probe, fiber := setup(t)
	first, abortFirst := probe.open(t)
	second, abortSecond := probe.open(t)
	emits := []struct {
		event string
		args  []cordis.Value
		want  string
	}{
		{"settings/document-updated", []cordis.Value{"ui-theme", 1}, `settings/document-updated ["ui-theme",1]`},
		{"goal/activation-changed", []cordis.Value{map[string]any{"sessionId": "session-1", "goal": map[string]any{"id": "goal-1", "revision": 1, "activation": "disarmed"}}}, `goal/activation-changed [{"goal":{"activation":"disarmed","id":"goal-1","revision":1},"sessionId":"session-1"}]`},
		{"schedule/changed", nil, `schedule/changed []`},
		{"web/providers-changed", nil, `web/providers-changed []`},
	}
	for _, emit := range emits {
		root.Emit(emit.event, emit.args...)
		for _, stream := range []<-chan gateway.TypertRemoteEventDispatch{first, second} {
			if got := argsJSON(notification(t, stream)); got != emit.want {
				t.Fatalf("got %s want %s", got, emit.want)
			}
		}
	}
	// A non-allowlisted event is not forwarded.
	root.Emit("not/allowlisted", 1)
	abortFirst(errors.New("first Client disconnected"))
	root.Emit("commands/change")
	if _, ok := next(t, first); ok {
		// The aborted stream may still hold nothing; it must end.
		if _, ok := next(t, first); ok {
			t.Fatal("aborted stream kept delivering")
		}
	}
	if got := argsJSON(notification(t, second)); got != `commands/change []` {
		t.Fatalf("got %s", got)
	}
	abortSecond(errors.New("second Client disconnected"))
	if _, ok := next(t, second); ok {
		t.Fatal("aborted stream kept delivering")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if probe.source != nil || probe.removals != 1 {
		t.Fatalf("source still registered, removals %d", probe.removals)
	}
}

func TestAttachesDeclaredResourceReaders(t *testing.T) {
	root, probe, _ := setup(t)
	stream, _ := probe.open(t)
	cases := []struct {
		event     string
		args      []cordis.Value
		sessionID string
	}{
		{"api-session/activity", []cordis.Value{"s-activity", 1}, "s-activity"},
		{"api-session/added", []cordis.Value{map[string]any{"sessionId": "s-added"}}, "s-added"},
		{"api-session/error", []cordis.Value{"s-error", "boom"}, "s-error"},
		{"api-session/removed", []cordis.Value{"s-removed"}, "s-removed"},
		{"api-session/status", []cordis.Value{"s-status", true}, "s-status"},
	}
	for _, c := range cases {
		root.Emit(c.event, c.args...)
		frame := notification(t, stream)
		reader := frame.Resources["session"]
		if frame.Event != c.event || reader == nil {
			t.Fatalf("%s: %+v", c.event, frame)
		}
		if id, err := reader(frame.Args...); err != nil || id != c.sessionID {
			t.Fatalf("%s: got %v %v", c.event, id, err)
		}
	}
	// An event that declares no resources carries no readers.
	root.Emit("commands/change")
	if frame := notification(t, stream); frame.Resources != nil {
		t.Fatalf("got %+v", frame)
	}
}

func TestRejectsANonJSONArgumentWithoutPoisoningTheStream(t *testing.T) {
	root, probe, _ := setup(t)
	stream, abort := probe.open(t)
	root.Emit("settings/document-updated", "ui-theme", func() {})
	root.Emit("settings/document-updated", "ui-theme", 2)
	if got := argsJSON(notification(t, stream)); got != `settings/document-updated ["ui-theme",2]` {
		t.Fatalf("got %s", got)
	}
	abort(nil)
	if _, ok := next(t, stream); ok {
		t.Fatal("aborted stream kept delivering")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := next(t, probe.source(ctx)); ok {
		t.Fatal("an already aborted source delivered")
	}
}

type fixtureAgent struct {
	id  string
	ctx cordis.Context
}

func (a *fixtureAgent) ID() string          { return a.id }
func (a *fixtureAgent) Ctx() cordis.Context { return a.ctx }

// waterfall dispatches one forwarded event the way a scoped waterfall does: the
// scope carrier travels first, keyed by the request's own Agent.
func waterfall(root cordis.Context, event string, request map[string]any) <-chan cordis.Value {
	return waterfallAs(root, event, request["agent"], request)
}

// waterfallAs is waterfall with an explicit carrier key (nil = no carrier, the
// dispatch DSH delegates from).
func waterfallAs(root cordis.Context, event string, carrier any, request map[string]any) <-chan cordis.Value {
	args := []cordis.Value{request}
	if carrier != nil {
		args = []cordis.Value{scope.ScopeTarget(nil, carrier), request}
	}
	done := make(chan cordis.Value, 1)
	go func() {
		done <- root.WaterfallAsync(context.Background(), event, args, func(context.Context, []cordis.Value) cordis.Value {
			return "host fallback"
		})
	}()
	return done
}

func invocation(t *testing.T, stream <-chan gateway.TypertRemoteEventDispatch) *gateway.TypertRemoteEventInvocation {
	t.Helper()
	dispatch, ok := next(t, stream)
	invocation, isInvocation := dispatch.(*gateway.TypertRemoteEventInvocation)
	if !ok || !isInvocation {
		t.Fatalf("fixture did not receive a scoped Remote Event invocation: %#v", dispatch)
	}
	return invocation
}

func await(t *testing.T, done <-chan cordis.Value) cordis.Value {
	t.Helper()
	select {
	case value := <-done:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the waterfall")
		return nil
	}
}

func TestBridgesScopedWaterfallResultNextAndRejection(t *testing.T) {
	root, probe, _ := setup(t)
	stream, abort := probe.open(t)
	agent := &fixtureAgent{id: "agent-1", ctx: root}
	request := map[string]any{"questions": []any{}, "agent": agent}

	if got := await(t, waterfallAs(root, "user-questions/request", agent, map[string]any{"questions": []any{}, "agent": "not-an-agent"})); got == nil {
		t.Fatal("a request with a foreign agent was forwarded")
	} else if err, _ := got.(error); err == nil || err.Error() != `forwarded scoped event "user-questions/request" must carry its Agent directly` {
		t.Fatalf("got %v", got)
	}
	// A request without an Agent delegates to the Host chain.
	if got := await(t, waterfall(root, "user-questions/request", map[string]any{"questions": []any{}})); got != "host fallback" {
		t.Fatalf("got %v", got)
	}

	claimed := waterfall(root, "user-questions/request", request)
	dispatch := invocation(t, stream)
	if dispatch.Event != "user-questions/request" || dispatch.Context.Subject != agent || dispatch.Context.AgentID != "agent-1" {
		t.Fatalf("got %+v", dispatch)
	}
	dispatch.Resolve(gateway.TypertRemoteEventOutcome{Kind: "result", Value: json.RawMessage(`"client answer"`)})
	if got, _ := await(t, claimed).(json.RawMessage); string(got) != `"client answer"` {
		t.Fatalf("got %v", got)
	}

	delegated := waterfall(root, "user-questions/request", request)
	invocation(t, stream).Resolve(gateway.TypertRemoteEventOutcome{Kind: "next"})
	if got := await(t, delegated); got != "host fallback" {
		t.Fatalf("got %v", got)
	}

	rejection := errors.New("the user cancelled ask_user_question")
	rejected := waterfall(root, "user-questions/request", request)
	invocation(t, stream).Reject(rejection)
	if got := await(t, rejected); got != rejection {
		t.Fatalf("got %v", got)
	}
	abort(nil)
	if _, ok := next(t, stream); ok {
		t.Fatal("aborted stream kept delivering")
	}
}

func TestRejectsAQueuedWaterfallWhenItsSourceIsWithdrawn(t *testing.T) {
	root, probe, _ := setup(t)
	g := probe
	g.mu.Lock()
	source := g.source
	g.mu.Unlock()
	ctx, abort := context.WithCancelCause(context.Background())
	stream := source(ctx)
	agent := &fixtureAgent{id: "agent-1", ctx: root}
	reason := errors.New("forwarded event source removed")
	// Hold the dispatch unread so it stays queued, then withdraw the source.
	pending := waterfall(root, "user-questions/request", map[string]any{"questions": []any{}, "agent": agent})
	time.Sleep(20 * time.Millisecond)
	abort(reason)
	got := await(t, pending)
	if got != reason {
		// The queue may have handed the dispatch to the channel already;
		// drain it and reject it like the Gateway does after cancellation.
		t.Fatalf("got %v", got)
	}
	for range stream {
	}
}
