// Typed bindings to the ported Session services this package reads (DSH
// `ctx.sessions`, `ctx.sessionPersistence` and the `session/event` feed).
//
// DSH imports these as TypeScript types from `@deepseek-ai/dsh-session` and
// `@deepseek-ai/dsh-session-persistence`; the Go owners are
// `packages/core/session` and `packages/session/session-persistence`, whose
// service keys are used directly.

package uisessionstatus

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// liveSession reports whether the `sessions` store owns id right now (DSH
// `ctx.sessions.get(sessionId) !== undefined`).
func (s *SessionStatusService) liveSession(id string) bool {
	store, ok := cordis.Get(s.ctx, session.Key)
	if !ok {
		return false
	}
	_, found := store.Get(session.SessionID(id))
	return found
}

// storedSession reports whether durable metadata still has id (DSH
// `await ctx.sessionPersistence.stat(sessionId) !== undefined`).
func (s *SessionStatusService) storedSession(signal context.Context, id string) (bool, error) {
	persistence, ok := cordis.Get(s.ctx, sessionpersistence.Key)
	if !ok {
		return false, errors.New("sessionPersistence is unavailable")
	}
	snapshot, err := persistence.Stat(signal, session.SessionID(id))
	if err != nil {
		return false, err
	}
	return snapshot != nil, nil
}

// turnEnd reads one Session event as DSH `event.type === 'turn/end'` with
// `data.turn` and `data.reason.kind`; ok is false for any other event.
func turnEnd(event session.SessionEvent) (turn float64, failed bool, ok bool) {
	if event.Type != "turn/end" {
		return 0, false, false
	}
	data, ok := sf.AsObject(event.Data)
	if !ok {
		return 0, false, false
	}
	turn, _ = sf.AsNumber(data.At("turn"))
	reason, _ := sf.AsObject(data.At("reason"))
	kind, _ := sf.AsString(reason.At("kind"))
	return turn, kind == "error", true
}
