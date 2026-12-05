// Port of DSH packages/test-support/remote-mock/tests/{unary,rpc,streams}.spec.ts
// against the Go dispatch/open core (the vitest-spy proxy surface is not
// ported; see PARITY.md).

package remotemock_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	remotemock "github.com/zeokeel/zeokeel/packages/test-support/remote-mock"
)

// call builds one unary call.
func call(endpoint string, args ...any) remotemock.RpcCall {
	return remotemock.RpcCall{Endpoint: endpoint, Args: args, Signal: context.Background()}
}

func TestAnswersRegisteredUnaryValuesAndHandlers(t *testing.T) {
	mock := remotemock.New().Load(remotemock.Table{
		Unary: map[string]any{
			"settings/describe": remotemock.Ok(map[string]any{"writable": true}),
			"session/page": remotemock.UnaryHandler(func(args []any) any {
				return remotemock.Ok(map[string]any{"first": args[0]})
			}),
		},
	})
	value, err := mock.Dispatch(call("settings/describe", "locale"))
	if err != nil {
		t.Fatal(err)
	}
	envelope := value.(remotemock.Envelope)
	if !envelope.OK || envelope.Value.(map[string]any)["writable"] != true {
		t.Fatalf("value = %+v", value)
	}
	derived, err := mock.Dispatch(call("session/page", "session-1"))
	if err != nil {
		t.Fatal(err)
	}
	if derived.(remotemock.Envelope).Value.(map[string]any)["first"] != "session-1" {
		t.Fatalf("derived = %+v", derived)
	}
	calls := mock.Log().Calls("settings/describe")
	if len(calls) != 1 || calls[0].State != remotemock.CallAnswered {
		t.Fatalf("calls = %+v", calls)
	}
	if len(calls[0].Args) != 1 || calls[0].Args[0] != "locale" {
		t.Fatalf("args = %+v", calls[0].Args)
	}
	requests := mock.Log().Requests("")
	if len(requests) != 2 || requests[0] != "locale" || requests[1] != "session-1" {
		t.Fatalf("requests = %+v", requests)
	}
}

func TestFailsMissingRulesAndReportsThemAtTeardown(t *testing.T) {
	mock := remotemock.New().Load(remotemock.Table{Unary: map[string]any{"a/b": 1}})
	if _, err := mock.Dispatch(call("missing/endpoint")); err == nil ||
		!strings.Contains(err.Error(), "no rule for missing/endpoint") ||
		!strings.Contains(err.Error(), "registered:") {
		t.Fatalf("err = %v", err)
	}
	if _, err := mock.Open(call("missing/endpoint")); err == nil ||
		!strings.Contains(err.Error(), "no rule for missing/endpoint") {
		t.Fatalf("err = %v", err)
	}
	if err := mock.AssertNoUnmatched(); err == nil ||
		!strings.Contains(err.Error(), "2 request(s) had no rule") {
		t.Fatalf("err = %v", err)
	}
	if len(mock.Log().Unmatched()) != 2 {
		t.Fatalf("unmatched = %+v", mock.Log().Unmatched())
	}
}

func TestAnswersAStreamScriptAndStaysOpenForControl(t *testing.T) {
	mock := remotemock.New().Stream("session/follow", remotemock.OpenStream([]any{"snapshot"}))
	stream, err := mock.Open(call("session/follow", map[string]any{"sessionId": "s1"}))
	if err != nil {
		t.Fatal(err)
	}
	if item, ok, err := stream.Next(); err != nil || !ok || item != "snapshot" {
		t.Fatalf("first item = %v %v %v", item, ok, err)
	}
	if pushed := mock.Push("session/follow", "event", func(args []any) bool {
		request, _ := args[0].(map[string]any)
		return request["sessionId"] == "s1"
	}); pushed != 1 {
		t.Fatalf("pushed = %d", pushed)
	}
	if item, ok, err := stream.Next(); err != nil || !ok || item != "event" {
		t.Fatalf("second item = %v %v %v", item, ok, err)
	}
	if ended := mock.End("session/follow", nil); ended != 1 {
		t.Fatalf("ended = %d", ended)
	}
	if _, ok, err := stream.Next(); err != nil || ok {
		t.Fatalf("after end = ok=%v err=%v", ok, err)
	}
	streams := mock.Log().Streams("session/follow")
	if len(streams) != 1 || streams[0].State != remotemock.StreamEnded || streams[0].Pushed != 2 {
		t.Fatalf("streams = %+v", streams)
	}
}

func TestFailsAStreamAndCancelsOnConsumerExit(t *testing.T) {
	mock := remotemock.New().Stream("a/stream", remotemock.OpenStream(nil))
	stream, err := mock.Open(call("a/stream"))
	if err != nil {
		t.Fatal(err)
	}
	if failed := mock.Fail("a/stream", errors.New("gone"), nil); failed != 1 {
		t.Fatalf("failed = %d", failed)
	}
	if _, _, err := stream.Next(); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("err = %v", err)
	}

	second, err := mock.Open(call("a/stream"))
	if err != nil {
		t.Fatal(err)
	}
	second.Cancel()
	// DSH ends a cancelled consumer's iteration without throwing.
	if _, ok, err := second.Next(); ok || err != nil {
		t.Fatalf("cancelled read = ok=%v err=%v", ok, err)
	}
	states := map[string]bool{}
	for _, record := range mock.Log().Streams("a/stream") {
		states[record.State] = true
	}
	if !states[remotemock.StreamFailed] || !states[remotemock.StreamCancelled] {
		t.Fatalf("states = %+v", mock.Log().Streams("a/stream"))
	}
}

func TestHonoursTheOpeningSignal(t *testing.T) {
	mock := remotemock.New().Stream("a/stream", remotemock.OpenStream(nil))
	signal, cancel := context.WithCancel(context.Background())
	stream, err := mock.Open(remotemock.RpcCall{Endpoint: "a/stream", Signal: signal})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, _, err := stream.Next(); err == nil {
		t.Fatal("aborted stream read did not fail")
	}
	cancelled, cancelCancelled := context.WithCancel(context.Background())
	cancelCancelled()
	if _, err := mock.Open(remotemock.RpcCall{Endpoint: "a/stream", Signal: cancelled}); err == nil {
		t.Fatal("cancelled open did not fail")
	}
}

func TestWaitsForOpensAndDrains(t *testing.T) {
	mock := remotemock.New().Stream("session/follow", remotemock.OpenStream(nil))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := mock.Opened(ctx, "session/follow", 1); err != nil {
			t.Errorf("Opened: %v", err)
		}
	}()
	stream, err := mock.Open(call("session/follow"))
	if err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if pushed := mock.Push("session/follow", "frame", nil); pushed != 1 {
		t.Fatalf("pushed = %d", pushed)
	}
	// Nobody has pulled the frame yet, so drained must not resolve.
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := mock.Drained(short, "session/follow", nil); err == nil {
		t.Fatal("Drained resolved before the consumer pulled")
	}
	if item, ok, err := stream.Next(); err != nil || !ok || item != "frame" {
		t.Fatalf("frame = %v %v %v", item, ok, err)
	}
	ctx, done := context.WithTimeout(context.Background(), 2*time.Second)
	defer done()
	if err := mock.Drained(ctx, "session/follow", nil); err != nil {
		t.Fatalf("Drained: %v", err)
	}
}

func TestServesTheGatewayReadyFrameAndHidesItFromRequests(t *testing.T) {
	mock := remotemock.Create(remotemock.MockOptions{Host: map[string]any{"home": "/custom/home"}})
	stream, err := mock.Open(call(remotemock.EventsEndpoint, map[string]any{"clientId": "c"}))
	if err != nil {
		t.Fatal(err)
	}
	item, ok, err := stream.Next()
	if err != nil || !ok {
		t.Fatalf("ready frame = %v %v", ok, err)
	}
	frame := item.(map[string]any)
	if frame["type"] != "ready" || frame["clientId"] == "" {
		t.Fatalf("frame = %+v", frame)
	}
	if frame["host"].(map[string]any)["home"] != "/custom/home" {
		t.Fatalf("host = %+v", frame["host"])
	}
	if requests := mock.Log().Requests(""); len(requests) != 0 {
		t.Fatalf("requests = %+v", requests)
	}
	if requests := mock.Log().Requests(remotemock.EventsEndpoint); len(requests) != 1 {
		t.Fatalf("event requests = %+v", requests)
	}
	// A second open gets a fresh client id and stays open.
	second, err := mock.Open(call(remotemock.EventsEndpoint))
	if err != nil {
		t.Fatal(err)
	}
	if item, _, _ := second.Next(); item.(map[string]any)["clientId"] == frame["clientId"] {
		t.Fatalf("client id repeated: %v", item)
	}
}

func TestDistinguishesDeclaredStreamsFromUnaryEndpoints(t *testing.T) {
	mock := remotemock.New().Load(remotemock.Table{Streams: []string{"a/stream"}})
	mode, ok := mock.ModeOf("a/stream")
	if !ok || mode != remotemock.ModeStream {
		t.Fatalf("mode = %q %v", mode, ok)
	}
	if _, err := mock.Open(call("a/stream")); err != nil {
		t.Fatalf("declared stream open: %v", err)
	}
	// A stream declaration only selects stream mode for `open`; `dispatch`
	// still has no unary rule and records a miss.
	if _, err := mock.Dispatch(call("a/stream")); err == nil ||
		!strings.Contains(err.Error(), "no rule for a/stream") {
		t.Fatalf("err = %v", err)
	}
	// Registering the endpoint as unary selects unary mode again.
	mock.Unary("a/stream", 1)
	if mode, ok := mock.ModeOf("a/stream"); !ok || mode != remotemock.ModeUnary {
		t.Fatalf("mode = %q %v", mode, ok)
	}
}

func TestFailsAStreamWhoseScriptThrows(t *testing.T) {
	mock := remotemock.New().Stream("a/stream", func([]any, *remotemock.StreamHandle) {
		panic("script exploded")
	})
	stream, err := mock.Open(call("a/stream"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := stream.Next(); err == nil || !strings.Contains(err.Error(), "script exploded") {
		t.Fatalf("err = %v", err)
	}
}

func TestReportsJSONLosslessness(t *testing.T) {
	if !remotemock.IsJSONLossless(map[string]any{"a": 1}) {
		t.Fatal("plain JSON rejected")
	}
	if remotemock.IsJSONLossless(func() {}) {
		t.Fatal("function accepted as JSON")
	}
}

// TestReplacesDefaultsOnRegistrationAndReload covers DSH
// "replaces defaults on registration and table reload, including an explicit
// undefined answer": each endpoint holds only its latest default, and an
// explicit nil answer is still an answer.
func TestReplacesDefaultsOnRegistrationAndReload(t *testing.T) {
	mock := remotemock.New()
	mock.Unary("settings/describe", "first")
	mock.Unary("settings/describe", "second")
	value, err := mock.Dispatch(call("settings/describe", "locale"))
	if err != nil || value != "second" {
		t.Fatalf("value = %v err = %v", value, err)
	}
	mock.Load(remotemock.Table{Unary: map[string]any{"settings/describe": nil}})
	value, err = mock.Dispatch(call("settings/describe", "locale"))
	if err != nil {
		t.Fatal(err)
	}
	if value != nil {
		t.Fatalf("explicit nil answer replayed as %v", value)
	}
	// A stream registration takes the endpoint out of unary mode.
	mock.Stream("settings/describe", remotemock.OpenStream(nil))
	if mode, ok := mock.ModeOf("settings/describe"); !ok || mode != remotemock.ModeStream {
		t.Fatalf("mode = %q %v", mode, ok)
	}
	if _, err := mock.Dispatch(call("settings/describe")); err == nil || !strings.Contains(err.Error(), "the endpoint is a stream") {
		t.Fatalf("err = %v", err)
	}
}

// TestLogsEachCallWhenItsRuleIsSelected covers DSH "logs a call when its rule
// is selected and settles it with the rule: pending, answered, or failed".
func TestLogsEachCallWhenItsRuleIsSelected(t *testing.T) {
	mock := remotemock.New()
	observed := ""
	mock.Unary("a/echo", remotemock.UnaryHandler(func(args []any) any {
		observed = mock.Log().Calls("a/echo")[0].State
		return args[0]
	}))
	if _, err := mock.Dispatch(call("a/echo", "payload")); err != nil {
		t.Fatal(err)
	}
	if observed != remotemock.CallPending {
		t.Fatalf("state while running = %q", observed)
	}
	logged := mock.Log().Calls("a/echo")
	if len(logged) != 1 || logged[0].State != remotemock.CallAnswered || logged[0].Result != "payload" ||
		len(logged[0].Args) != 1 || logged[0].Args[0] != "payload" {
		t.Fatalf("log = %+v", logged)
	}
	mock.Unary("a/boom", remotemock.UnaryHandler(func([]any) any { panic("handler exploded") }))
	if _, err := mock.Dispatch(call("a/boom")); err == nil || !strings.Contains(err.Error(), "handler panicked") {
		t.Fatalf("err = %v", err)
	}
	failed := mock.Log().Calls("a/boom")
	if len(failed) != 1 || failed[0].State != remotemock.CallFailed || failed[0].Result == nil {
		t.Fatalf("failed log = %+v", failed)
	}
	// The seq is one order across calls and stream opens.
	mock.Stream("a/stream", remotemock.OpenStream(nil))
	stream, err := mock.Open(call("a/stream"))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Cancel()
	opened := mock.Log().Streams("a/stream")
	if len(failed) == 0 || len(opened) != 1 || opened[0].Seq <= failed[0].Seq {
		t.Fatalf("seq order: calls %+v streams %+v", failed, opened)
	}
}

// TestRequestsListTheFirstArgumentInOrder covers DSH "requests() lists the
// first arg of calls and opens in order, per endpoint or across all but the
// Gateway's own".
func TestRequestsListTheFirstArgumentInOrder(t *testing.T) {
	mock := remotemock.Create(remotemock.MockOptions{})
	mock.Unary("settings/describe", remotemock.Ok(nil))
	mock.Stream("session/follow", remotemock.OpenStream(nil))
	if _, err := mock.Dispatch(call("settings/describe", "locale")); err != nil {
		t.Fatal(err)
	}
	stream, err := mock.Open(call("session/follow", "session-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Cancel()
	events, err := mock.Open(call(remotemock.EventsEndpoint, map[string]any{"clientId": "c1"}))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Cancel()
	requests := mock.Log().Requests("")
	if len(requests) != 2 || requests[0] != "locale" || requests[1] != "session-1" {
		t.Fatalf("requests = %#v", requests)
	}
	if got := mock.Log().Requests("settings/describe"); len(got) != 1 || got[0] != "locale" {
		t.Fatalf("per-endpoint requests = %#v", got)
	}
}

// TestDropsPushesAndSettlesOnce covers DSH "queues items sent before the
// script reads and drops the rest once it stops reading" and "settling twice
// is a no-op".
func TestDropsPushesAndSettlesOnce(t *testing.T) {
	mock := remotemock.New().Stream("a/stream", remotemock.OpenStream([]any{"one", "two"}))
	stream, err := mock.Open(call("a/stream"))
	if err != nil {
		t.Fatal(err)
	}
	if mock.Push("a/stream", "three", nil) != 1 {
		t.Fatal("push must reach the open stream")
	}
	for _, want := range []string{"one", "two", "three"} {
		item, ok, readErr := stream.Next()
		if !ok || readErr != nil || item != want {
			t.Fatalf("read %q: %v %v %v", want, item, ok, readErr)
		}
	}
	// Ending twice is a no-op and later pushes are dropped.
	mock.End("a/stream", nil)
	mock.End("a/stream", nil)
	if mock.Push("a/stream", "late", nil) != 0 {
		t.Fatal("a settled stream must not accept pushes")
	}
	if item, ok, readErr := stream.Next(); ok || readErr != nil || item != nil {
		t.Fatalf("settled read = %v %v %v", item, ok, readErr)
	}
	if state := mock.Log().Streams("a/stream")[0]; state.State != remotemock.StreamEnded || state.Pushed != 3 {
		t.Fatalf("stream log = %+v", state)
	}
}
