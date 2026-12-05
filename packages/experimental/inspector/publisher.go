// Port of DSH packages/experimental/inspector/src/shared/bridge/publisher.ts.
//
// Source-side interfaces shared by the in-process MessagePort carrier and the
// WebSocket bridge implementation.

package inspector

import sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"

// Publisher is the transport-independent observation publisher.
type Publisher interface {
	// Publish publishes one validated observation.
	Publish(topic string, payload sessionformat.Value, monotonicMs float64) error
}

// StatePublisher also retains the latest value of stateful observation topics.
type StatePublisher interface {
	Publisher
	// SetState replaces one topic's retained state and publishes the
	// replacement, which is replayed after source resynchronization.
	SetState(topic string, payload sessionformat.Value, monotonicMs float64) error
}

// QueryRequester executes one non-CDP query through the active source
// generation.
type QueryRequester interface {
	// Request executes one closed typed query command.
	Request(query InspectorQuery) (InspectorQueryResult, error)
}

// InspectorConnection is the shared capability set exposed above a Host port or
// Client WebSocket carrier.
type InspectorConnection interface {
	StatePublisher
	QueryRequester
}

// InspectorSourceConnection implements the shared observation and query
// delegation inherited by both source transports.
type InspectorSourceConnection struct {
	// Publisher receives observations.
	Publisher StatePublisher
	// Queries owns correlated non-CDP queries.
	Queries QueryRequester
}

// Publish publishes one JSON observation without waiting on its carrier.
func (c InspectorSourceConnection) Publish(topic string, payload sessionformat.Value, monotonicMs float64) error {
	return c.Publisher.Publish(topic, payload, monotonicMs)
}

// SetState retains and publishes one state value for reconnect recovery.
func (c InspectorSourceConnection) SetState(topic string, payload sessionformat.Value, monotonicMs float64) error {
	return c.Publisher.SetState(topic, payload, monotonicMs)
}

// Request executes one non-CDP query through the active source generation.
func (c InspectorSourceConnection) Request(query InspectorQuery) (InspectorQueryResult, error) {
	return c.Queries.Request(query)
}
