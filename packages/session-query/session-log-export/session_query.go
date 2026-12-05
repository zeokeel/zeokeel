// Go-only: binds the ported `sessionQuery` engine
// (packages/session-query/session-query) to the narrow SessionQuery view this
// package reads (DSH `readSession(id).events`, `traceSession(id).descendants`).

package sessionlogexport

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// engineSessionQuery adapts *sessionquery.SessionQueryEngine.
type engineSessionQuery struct {
	engine *sessionquery.SessionQueryEngine
}

// ReadSessionEvents implements SessionQuery.
func (q engineSessionQuery) ReadSessionEvents(id session.SessionID) ([]session.SessionEvent, error) {
	snapshot, err := q.engine.ReadSession(id)
	if err != nil {
		return nil, err
	}
	return snapshot.Events, nil
}

// TraceSessionDescendants implements SessionQuery.
func (q engineSessionQuery) TraceSessionDescendants(signal context.Context, id session.SessionID) ([]SessionLineageNode, error) {
	trace, err := q.engine.TraceSession(signal, id)
	if err != nil {
		return nil, err
	}
	return lineageNodes(trace.Descendants), nil
}

func lineageNodes(nodes []*sessionquery.SessionLineageNode) []SessionLineageNode {
	out := make([]SessionLineageNode, 0, len(nodes))
	for _, node := range nodes {
		if node == nil {
			continue
		}
		out = append(out, SessionLineageNode{Header: node.Session.Header, Descendants: lineageNodes(node.Descendants)})
	}
	return out
}

// sessionQueryOf resolves `ctx.sessionQuery`: the ported engine, or any
// value provided under SessionQueryKey.
func sessionQueryOf(ctx cordis.Context) (SessionQuery, bool) {
	if engine, ok := ctx.Get(sessionquery.Key); ok && engine != nil {
		return engineSessionQuery{engine}, true
	}
	query, ok := ctx.Get(SessionQueryKey)
	return query, ok && query != nil
}
