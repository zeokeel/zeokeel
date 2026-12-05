// Port of the applicable cases of DSH packages/api/gateway/tests/
// stream-server.host.spec.ts and gateway-stream.host.spec.ts over the real
// /api/remote.mux WebSocket.

package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestMuxStreamsItemsAndEnd(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	m := h.dial(t, "owner")
	m.open("s1", "test/count", `{"n":3}`)
	for _, want := range []string{
		`{"type":"item","streamId":"s1","value":0}`,
		`{"type":"item","streamId":"s1","value":1}`,
		`{"type":"item","streamId":"s1","value":2}`,
		`{"type":"end","streamId":"s1"}`,
	} {
		if got := m.read(); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	m.open("s2", "test/nothing", `{}`)
	if got := m.read(); got != `{"type":"end","streamId":"s2"}` {
		t.Fatalf("got %s", got)
	}
}

func TestMuxDeliversOpenFailures(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	m := h.dial(t, "owner")
	cases := []struct{ endpoint, args, want string }{
		{"test/missing", `{}`, `{"type":"error","streamId":"x","error":{"code":"gateway/invocation-unavailable","message":"typert gateway: test/missing: no active Remote method exports this endpoint","details":{"endpoint":"test/missing"}}}`},
		{"test/echo", `{"text":"a"}`, `{"type":"error","streamId":"x","error":{"code":"gateway/signature-invalid","message":"typert gateway: test/echo: unary Remote methods cannot be opened through the stream carrier","details":{"endpoint":"test/echo"}}}`},
		{"test/count", `{}`, `{"type":"error","streamId":"x","error":{"code":"gateway/arguments-invalid","message":"typert gateway: test/count: args fields do not match the descriptor: missing \"n\"","details":{"endpoint":"test/count"}}}`},
		{"$events", `{"x":1}`, `{"type":"error","streamId":"x","error":{"code":"gateway/arguments-invalid","message":"typert gateway: $events: forwarded Remote event stream requires an empty args object","details":{"endpoint":"$events"}}}`},
		{"$events", `{}`, `{"type":"error","streamId":"x","error":{"code":"gateway/service-unavailable","message":"typert gateway: $events: forwarded Remote event source is unavailable","details":{"endpoint":"$events"}}}`},
	}
	for i, c := range cases {
		// A stream id stays taken until its terminal frame is written and the
		// stream leaves the table, so each open uses a fresh id.
		id := fmt.Sprintf("x%d", i)
		m.open(id, c.endpoint, c.args)
		if got := m.read(); got != strings.Replace(c.want, `"streamId":"x"`, `"streamId":"`+id+`"`, 1) {
			t.Errorf("%s:\n got %s\nwant %s", c.endpoint, got, c.want)
		}
	}
	m.open("y", "test/failing", `{}`)
	if got := m.read(); got != `{"type":"item","streamId":"y","value":"first"}` {
		t.Fatalf("got %s", got)
	}
	if got := m.read(); got != `{"type":"error","streamId":"y","error":{"code":"test/stream-failed","message":"stream fixture failure","details":{}}}` {
		t.Fatalf("got %s", got)
	}
}

func TestMuxCancelStopsTheMethod(t *testing.T) {
	h, f := composeFixture(t, composeOptions{})
	f.foreverStarted = make(chan struct{})
	m := h.dial(t, "owner")
	m.open("s1", "test/forever", `{}`)
	if got := m.read(); got != `{"type":"item","streamId":"s1","value":0}` {
		t.Fatalf("got %s", got)
	}
	m.send(`{"type":"cancel","streamId":"s1"}`)
	waitFor(t, "the cancelled stream method to return", func() bool { return f.foreverCancelled.Load() == 1 })
	// A cancelled stream sends no terminal frame; later frames on the socket
	// belong to other streams.
	m.open("s2", "test/count", `{"n":1}`)
	for {
		got := m.read()
		if strings.Contains(got, `"streamId":"s1"`) {
			if !strings.HasPrefix(got, `{"type":"item"`) {
				t.Fatalf("cancelled stream sent %s", got)
			}
			continue
		}
		if got != `{"type":"item","streamId":"s2","value":0}` {
			t.Fatalf("got %s", got)
		}
		break
	}
	if got := m.read(); got != `{"type":"end","streamId":"s2"}` {
		t.Fatalf("got %s", got)
	}
}

func TestMuxUplinkHalfClose(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	m := h.dial(t, "owner")
	m.open("u", "test/upper", `{}`)
	m.send(`{"type":"item","streamId":"u","value":"a"}`)
	m.send(`{"type":"item","streamId":"u","value":"b"}`)
	m.send(`{"type":"end","streamId":"u"}`)
	for _, want := range []string{
		`{"type":"item","streamId":"u","value":"A"}`,
		`{"type":"item","streamId":"u","value":"B"}`,
		`{"type":"item","streamId":"u","value":"done"}`,
		`{"type":"end","streamId":"u"}`,
	} {
		if got := m.read(); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	// A rejected uplink item fails the whole logical stream.
	m.open("v", "test/upper", `{}`)
	m.send(`{"type":"item","streamId":"v","value":5}`)
	if got := m.read(); got != `{"type":"error","streamId":"v","error":{"code":"gateway/input-invalid","message":"typert gateway: test/upper: wire field \"uplink\" failed boundary validation","details":{"endpoint":"test/upper","field":"uplink"}}}` {
		t.Fatalf("got %s", got)
	}
}

func TestMuxUplinkViolations(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{config: map[string]any{"streamInboxBytes": 120}})
	m := h.dial(t, "owner")
	m.open("p", "test/forever", `{}`)
	if got := m.read(); got != `{"type":"item","streamId":"p","value":0}` {
		t.Fatalf("got %s", got)
	}
	m.send(`{"type":"end","streamId":"p"}`)
	m.send(`{"type":"item","streamId":"p","value":1}`)
	for {
		got := m.read()
		if strings.HasPrefix(got, `{"type":"item"`) {
			continue
		}
		if got != `{"type":"error","streamId":"p","error":{"code":"gateway/protocol","message":"api gateway: Remote stream uplink item after end","details":{"endpoint":"test/forever"}}}` {
			t.Fatalf("got %s", got)
		}
		break
	}
	m.open("o", "test/forever", `{}`)
	if got := m.read(); got != `{"type":"item","streamId":"o","value":0}` {
		t.Fatalf("got %s", got)
	}
	m.send(`{"type":"item","streamId":"o","value":"` + strings.Repeat("x", 100) + `"}`)
	for {
		got := m.read()
		if strings.HasPrefix(got, `{"type":"item"`) {
			continue
		}
		if got != `{"type":"error","streamId":"o","error":{"code":"gateway/uplink-overflow","message":"api gateway: Remote stream uplink exceeded 120 buffered bytes","details":{"endpoint":"test/forever"}}}` {
			t.Fatalf("got %s", got)
		}
		break
	}
}

func TestMuxClosesOnProtocolViolations(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	cases := []struct {
		send   func(m *muxClient)
		code   websocket.StatusCode
		reason string
	}{
		{func(m *muxClient) {
			_ = m.conn.Write(context.Background(), websocket.MessageBinary, []byte("{}"))
		}, websocket.StatusUnsupportedData, "text messages required"},
		{func(m *muxClient) { m.send(`{"type":"bogus"}`) }, websocket.StatusPolicyViolation, "invalid Remote stream request"},
		{func(m *muxClient) {
			m.open("d", "test/forever", `{}`)
			m.open("d", "test/forever", `{}`)
		}, websocket.StatusPolicyViolation, "invalid Remote stream request"},
	}
	for _, c := range cases {
		m := h.dial(t, "owner")
		c.send(m)
		var err error
		for err == nil {
			_, err = m.readErr(5 * time.Second)
		}
		var closeErr websocket.CloseError
		if !errors.As(err, &closeErr) || closeErr.Code != c.code || closeErr.Reason != c.reason {
			t.Errorf("got %v want %d %q", err, c.code, c.reason)
		}
	}
}

func TestMuxRequiresAuthentication(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, response, err := websocket.Dial(ctx, h.ws, nil)
	if err == nil || response == nil || response.StatusCode != 401 {
		t.Fatalf("got %v %v", err, response)
	}
}

func TestMuxHeartbeatTerminatesSilentPeers(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{config: map[string]any{"websocketHeartbeatIntervalMs": 20}})
	silent := h.dial(t, "owner")
	time.Sleep(200 * time.Millisecond)
	// The client never read, so it never answered a Ping: the server has
	// terminated the socket.
	if _, err := silent.readErr(2 * time.Second); err == nil {
		t.Fatal("silent socket survived")
	}
	live := h.dial(t, "owner")
	frames := make(chan string, 8)
	go func() {
		for {
			text, err := live.readErr(10 * time.Second)
			if err != nil {
				close(frames)
				return
			}
			frames <- text
		}
	}()
	time.Sleep(200 * time.Millisecond)
	live.open("s", "test/count", `{"n":1}`)
	if got := <-frames; got != `{"type":"item","streamId":"s","value":0}` {
		t.Fatalf("live socket got %q", got)
	}
}

func TestMuxSocketClosesWithItsPeer(t *testing.T) {
	h, f := composeFixture(t, composeOptions{})
	m := h.dial(t, "owner")
	m.open("s1", "test/forever", `{}`)
	m.read()
	peer := h.auth.peer(h.root, mustConnection(t, h), "owner")
	if err := peer.Dispose(); err != nil {
		t.Fatal(err)
	}
	var err error
	for err == nil {
		_, err = m.readErr(5 * time.Second)
	}
	var closeErr websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != websocket.StatusGoingAway || closeErr.Reason != "peer left" {
		t.Fatalf("got %v", err)
	}
	waitFor(t, "the stream to stop", func() bool { return f.foreverCancelled.Load() == 1 })
}

// TestMuxDisconnectSettlesEveryProducer is the regression for the audit's
// finding #2 (2026-12-03): run() published open=false outside c.mu and waited
// for every stream's done channel, while writeLoop could leave through
// ctx.Done with a terminal frame still queued. A producer waiting on that
// frame's result never settled, so run() blocked forever, the gateway's
// WaitGroup never reached zero, and dispose (app exit) hung.
//
// Each round opens a stream and drops the socket without reading, so the
// disconnect lands inside the terminal-frame window. Every stream method must
// return, and disposing the whole kernel must complete: a leaked producer
// makes both assertions fail.
func TestMuxDisconnectSettlesEveryProducer(t *testing.T) {
	h, f := composeFixture(t, composeOptions{})
	rounds := 200
	for i := 0; i < rounds; i++ {
		m := h.dial(t, "owner")
		switch i % 3 {
		case 0:
			// Ends immediately: the pump queues `end` and waits on its result.
			m.open("s", "test/count", `{"n":0}`)
		case 1:
			// An item, then a failure frame: the error terminal path.
			m.open("s", "test/failing", `{}`)
		default:
			// A producer that yields forever, cancelled by the disconnect.
			m.open("s", "test/forever", `{}`)
		}
		_ = m.conn.CloseNow()
	}
	waitFor(t, "every stream method to return", func() bool { return f.streamReturns.Load() >= int32(rounds) })
	done := make(chan error, 1)
	go func() { done <- h.root.DisposeAll() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("kernel dispose hung after client disconnects: a producer was left waiting on a frame result")
	}
}

// TestMuxDisconnectInsideSendWindowSettlesTheProducer pins the exact
// interleaving of audit finding #2 deterministically: the client disconnects
// while a producer is inside send, past the open check and before its frame
// enters the queue. The writer is already leaving through ctx.Done with an
// empty queue, so that frame can never be written; the close path must fail it
// (and refuse later frames under the same lock) or the producer waits forever
// and dispose hangs.
func TestMuxDisconnectInsideSendWindowSettlesTheProducer(t *testing.T) {
	h, f := composeFixture(t, composeOptions{})
	f.foreverStarted = make(chan struct{})
	m := h.dial(t, "owner")
	m.open("s", "test/forever", `{}`)
	if got := m.read(); got != `{"type":"item","streamId":"s","value":0}` {
		t.Fatalf("got %s", got)
	}
	inWindow := make(chan struct{})
	release := make(chan struct{})
	// Bounded waits keep a failed assertion from stranding a producer inside
	// the critical section and turning the failure into a hang.
	var capture, releaseOnce, guardOnce sync.Once
	guard := make(chan struct{})
	releaseWindow := func() { releaseOnce.Do(func() { close(release) }) }
	dropGuard := func() { guardOnce.Do(func() { close(guard) }) }
	setSendWindowHook(func() {
		first := false
		capture.Do(func() { first = true; close(inWindow) })
		if !first {
			return
		}
		select {
		case <-release:
		case <-guard:
		case <-time.After(10 * time.Second):
		}
	})
	t.Cleanup(func() {
		setSendWindowHook(nil)
		dropGuard()
		releaseWindow()
	})
	select {
	case <-inWindow:
	case <-time.After(5 * time.Second):
		dropGuard()
		releaseWindow()
		t.Fatal("a producer never entered the send window")
	}
	// The producer now holds the connection mutex with its frame not yet
	// queued. Disconnect, give the close path time to cancel the writer (which
	// then leaves through ctx.Done with an empty queue), and only then let the
	// frame through. The wait is interleaving setup, not the assertion: the
	// assertion below is that the teardown still completes.
	_ = m.conn.CloseNow()
	time.Sleep(observationBudget(200 * time.Millisecond))
	releaseWindow()
	done := make(chan error, 1)
	go func() { done <- h.root.DisposeAll() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(20 * time.Second):
		dropGuard()
		t.Fatal("kernel dispose hung: a producer was left waiting on an unwritable frame")
	}
	// The return bookkeeping can land just after the dispose that caused it;
	// the assertion is that the stream did return, so give the observation a
	// scaled window instead of sampling once.
	deadline := time.Now().Add(observationBudget(2 * time.Second))
	for f.streamReturns.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.streamReturns.Load() < 1 {
		t.Fatal("the stream method never returned")
	}
}
