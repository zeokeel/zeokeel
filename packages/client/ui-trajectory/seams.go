// Typed bindings to the ported `sessions`, `tools` and Session event feeds
// this package reads (DSH `ctx.sessions`, the `tools/result` payload
// `(exec, result)` and `session/event` / `session/disposed`).
//
// DSH imports these as TypeScript types; the Go owners are
// `packages/core/session` and `packages/core/tools`.

package uitrajectory

import (
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// liveSession is DSH `ctx.sessions.get(id)`.
func (s *SessionToolResults) liveSession(id string) (*session.Session, bool) {
	store, ok := cordis.Get(s.ctx, session.Key)
	if !ok {
		return nil, false
	}
	return store.Get(session.SessionID(id))
}

// isLive is DSH `ctx.sessions.get(session.id) === session`: the exact instance
// must still be the registry's.
func (s *SessionToolResults) isLive(target *session.Session) bool {
	if target == nil {
		return false
	}
	live, ok := s.liveSession(string(target.ID()))
	return ok && live == target
}

// resultValue decodes the execution-local canonical value of a successful
// result the way DSH reads `result.value` (a JSON value); ok is false when the
// result carried none.
func resultValue(result *tools.ToolExecutionResult) (any, bool) {
	if len(result.Value) == 0 {
		return nil, false
	}
	var value any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		return nil, false
	}
	return value, true
}

// eventCallID is the ToolCallId a `session/event` commits a pending value
// under: `data.message.toolCallId` for `tool/result`, `data.subCallId` for
// `tool/ptc-dispatch`; ok is false for every other event.
func eventCallID(event session.SessionEvent) (string, bool) {
	data, _ := sf.AsObject(event.Data)
	switch event.Type {
	case "tool/result":
		message, _ := sf.AsObject(data.At("message"))
		return sf.AsString(message.At("toolCallId"))
	case "tool/ptc-dispatch":
		return sf.AsString(data.At("subCallId"))
	}
	return "", false
}
