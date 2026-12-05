// Port of DSH packages/experimental/read-aloud/tests/log-double.ts: stored
// Session log stand-ins for read-aloud specs.

package readaloud

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// readCall is one recorded storage read.
type readCall struct{ offset, length int }

func eventOf(seq int, kind string, data any) session.SessionEvent {
	raw, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	value, err := sf.ParseJSON(raw)
	if err != nil {
		panic(err)
	}
	return session.SessionEvent{Type: kind, Seq: session.SessionSeq(seq), Data: value}
}

// reply builds an assistant message event; a tool call sits between text
// blocks.
func reply(seq int, id string, texts ...string) session.SessionEvent {
	content := []any{}
	for index, text := range texts {
		if index > 0 {
			content = append(content, map[string]any{"type": "tool-call", "id": fmt.Sprintf("call-%d", index)})
		}
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	return eventOf(seq, session.EventAssistantMessage, map[string]any{
		"turn": 0, "step": 0, "stream": []any{}, "message": map[string]any{"id": id, "role": "assistant", "content": content},
	})
}

// prompt builds a user message event that carries an identity read-aloud
// must not match.
func prompt(seq int, id ...string) session.SessionEvent {
	identity := fmt.Sprintf("user-%d", seq)
	if len(id) > 0 {
		identity = id[0]
	}
	return eventOf(seq, "user/message", map[string]any{
		"id": identity, "role": "user", "content": []any{map[string]any{"type": "text", "text": "question"}},
	})
}

// logDouble is a read handle over a fixed event list that records every read
// and whether it was closed.
type logDouble struct {
	sessionpersistence.SessionHandle
	events []session.SessionEvent

	mu     sync.Mutex
	reads  []readCall
	closed bool
}

func logHandle(events []session.SessionEvent) *logDouble { return &logDouble{events: events} }

func (l *logDouble) Read(ctx context.Context, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	if ctx.Err() != nil {
		return sessionpersistence.SessionHandleReadResult{}, context.Cause(ctx)
	}
	l.mu.Lock()
	l.reads = append(l.reads, readCall{offset, length})
	l.mu.Unlock()
	from, to := min(offset, len(l.events)), min(offset+length, len(l.events))
	return sessionpersistence.SessionHandleReadResult{Events: append([]session.SessionEvent(nil), l.events[from:to]...)}, nil
}

func (l *logDouble) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	return nil
}

func (l *logDouble) takeReads() []readCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	reads := l.reads
	l.reads = nil
	return reads
}
