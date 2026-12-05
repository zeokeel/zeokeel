// Port of the `appReady` gating cases of DSH packages/api/gateway/tests/
// gateway-stream.host.spec.ts: the mux route exists only after the launcher
// commits readiness, and a pending subscription is withdrawn with the Gateway.

package gateway

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

var _ cmdline.AppReady = (*startupProbe)(nil)

// startupProbe is the launcher's `appReady` service (DSH StartupProbe).
type startupProbe struct {
	mu        sync.Mutex
	ready     bool
	next      int
	listeners map[int]func()
	order     []int
	last      func()
}

func newStartupProbe() *startupProbe {
	return &startupProbe{listeners: map[int]func(){}}
}

// OnReady implements cmdline.AppReady.
func (p *startupProbe) OnReady(listener func()) (cancel func()) {
	p.mu.Lock()
	p.last = listener
	if p.ready {
		p.mu.Unlock()
		listener()
		return func() {}
	}
	id := p.next
	p.next++
	p.listeners[id] = listener
	p.order = append(p.order, id)
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.listeners, id)
		p.mu.Unlock()
	}
}

// pending is the number of listeners still waiting for the commit.
func (p *startupProbe) pending() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.listeners)
}

// lastListener is the listener the Gateway subscribed, even after withdrawal.
func (p *startupProbe) lastListener() func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// commit releases the committed readiness signal once.
func (p *startupProbe) commit() {
	p.mu.Lock()
	if p.ready {
		p.mu.Unlock()
		return
	}
	p.ready = true
	var run []func()
	for _, id := range p.order {
		if listener, ok := p.listeners[id]; ok {
			run = append(run, listener)
		}
	}
	p.listeners, p.order = map[int]func(){}, nil
	p.mu.Unlock()
	for _, listener := range run {
		listener()
	}
}

// acceptsSocket reports whether the mux upgrade is served. An unregistered
// upgrade path destroys the socket (WebServer), so the dial fails.
func (h *gatewayHarness) acceptsSocket(t *testing.T) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	header := map[string][]string{testPrincipalHeader: {"owner"}}
	conn, _, err := websocket.Dial(ctx, h.ws, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		return false
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	return true
}

func TestMuxAcceptsStreamsOnlyAfterApplicationReadiness(t *testing.T) {
	for _, alreadyReady := range []bool{false, true} {
		t.Run("already ready: "+map[bool]string{true: "true", false: "false"}[alreadyReady], func(t *testing.T) {
			startup := newStartupProbe()
			if alreadyReady {
				startup.commit()
			}
			h, _ := composeFixture(t, composeOptions{ready: startup})
			if !alreadyReady {
				if got := startup.pending(); got != 1 {
					t.Fatalf("pending startup subscriptions = %d, want 1", got)
				}
				// No stream may enter before the launcher audited its controllers.
				if h.acceptsSocket(t) {
					t.Fatal("the mux accepted a socket before application readiness")
				}
				// A slow boot keeps the gate closed.
				time.Sleep(50 * time.Millisecond)
				if h.acceptsSocket(t) {
					t.Fatal("the mux accepted a socket while readiness was still pending")
				}
				startup.commit()
			}
			if !h.acceptsSocket(t) {
				t.Fatal("the mux refused a socket after application readiness")
			}
			if got := startup.pending(); got != 0 {
				t.Fatalf("pending startup subscriptions = %d, want 0", got)
			}
			// The mounted mux is the real one: a stream round-trips.
			m := h.dial(t, "owner")
			m.open("s1", "test/count", `{"n":1}`)
			if got := m.read(); got != `{"type":"item","streamId":"s1","value":0}` {
				t.Fatalf("got %s", got)
			}
			if got := m.read(); got != `{"type":"end","streamId":"s1"}` {
				t.Fatalf("got %s", got)
			}
		})
	}
}

func TestMuxWithdrawsPendingStartupSubscriptionOnUnload(t *testing.T) {
	startup := newStartupProbe()
	h, _ := composeFixture(t, composeOptions{ready: startup})
	if got := startup.pending(); got != 1 {
		t.Fatalf("pending startup subscriptions = %d, want 1", got)
	}
	if h.fiber == nil {
		t.Fatal("the fixture did not record the Gateway fiber")
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := startup.pending(); got != 0 {
		t.Fatalf("pending startup subscriptions after unload = %d, want 0", got)
	}
	// A launcher commit can already hold a copy of the cancelled listener: it
	// must neither throw nor mount the withdrawn route.
	listener := startup.lastListener()
	if listener == nil {
		t.Fatal("the Gateway never subscribed to appReady")
	}
	listener()
	startup.commit()
	if h.acceptsSocket(t) {
		t.Fatal("the withdrawn Gateway mounted its mux route after unload")
	}
}
