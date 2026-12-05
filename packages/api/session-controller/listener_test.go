package sessioncontroller

import (
	"context"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// TestEventListenerSeesEveryCommittedEvent ports
// listeners.host.spec.ts "streams committed events without a baseline": one
// registered listener receives every event of its Session and nothing else.
func TestEventListenerSeesEveryCommittedEvent(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-session", &session.SessionHeaderMeta{Cwd: "/workspace"})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := newEventListener(h.root, "listener-session", signal, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.dispose()
	listener.setCursor(-1)
	if _, err := s.Append("probe/value", map[string]any{"value": 1}, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	value, ok, err := listener.buffer.next(ctx)
	if err != nil || !ok {
		t.Fatalf("next: ok=%v err=%v", ok, err)
	}
	entry, ok := value.(SessionEventEntry)
	if !ok || entry.Event.Type != "probe/value" || entry.Event.Seq != 0 {
		t.Fatalf("value = %#v", value)
	}
}
