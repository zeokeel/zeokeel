package sessioncontroller

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// TestFollowOpensWithSnapshotThenDurableFrames ports
// session-history-journal.host.spec.ts "opens with a snapshot and then
// delivers durable frames": the opening covers the observed cut and every
// later committed event arrives once, in seq order.
func TestFollowOpensWithSnapshotThenDurableFrames(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "follow-session", &session.SessionHeaderMeta{Cwd: "/workspace"})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var frames []string
	done := make(chan error, 1)
	go func() {
		done <- h.controller.web.Follow(SessionFollowRequest{
			Address:         SessionAddress{Kind: AddressSession, SessionID: "follow-session"},
			AssistantStream: true,
		}, signal, func(frame any) error {
			encoded, _ := json.Marshal(frame)
			mu.Lock()
			frames = append(frames, string(encoded))
			mu.Unlock()
			return nil
		})
	}()
	time.Sleep(300 * time.Millisecond)
	if _, err := s.Append("probe/value", map[string]any{"value": 1}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(frames) != 2 {
		t.Fatalf("frames = %v, want a snapshot and one durable event", frames)
	}
	if !strings.Contains(frames[0], `"type":"snapshot"`) || !strings.Contains(frames[0], `"cursor":-1`) {
		t.Fatalf("opening = %s", frames[0])
	}
	if !strings.Contains(frames[1], `"type":"event"`) || !strings.Contains(frames[1], `"seq":0`) {
		t.Fatalf("increment = %s", frames[1])
	}
}
