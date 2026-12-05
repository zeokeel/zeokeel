// Port of DSH packages/experimental/inspector/src/shared/service.ts.
//
// The `inspector` Cordis service: publish Host-realm observations and read the
// shared Cordis topology without activating CDP domains.

package inspector

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ServiceName is the Cordis service key (`ctx.inspector`).
const ServiceName = "inspector"

// Service is the shared Host/Client service façade over the realm's source
// publisher.
type Service struct {
	connection InspectorConnection
}

// NewService creates the façade without exposing the carrier implementation.
func NewService(connection InspectorConnection) *Service {
	return &Service{connection: connection}
}

// Publish publishes one JSON observation without waiting for Worker delivery
// and returns the validation or transport failure DSH would throw.
func (s *Service) Publish(topic string, payload sessionformat.Value) error {
	return s.connection.Publish(topic, payload, nowMonotonicMs())
}

// PublishAt publishes one JSON observation with an explicit source-clock
// timestamp.
func (s *Service) PublishAt(topic string, payload sessionformat.Value, monotonicMs float64) error {
	return s.connection.Publish(topic, payload, monotonicMs)
}

// Cordis is the read-only Cordis topology reader.
func (s *Service) Cordis() CordisRuntimeTreeReader {
	return NewQueryCordisRuntimeTreeReaderOf(s.connection)
}

// GetTree reads the latest committed Cordis runtime tree.
func (s *Service) GetTree() (CordisRuntimeTree, error) {
	result, err := NewQueryCordisRuntimeTreeReaderOf(s.connection).GetTree()
	return result, err
}

// ServiceKey resolves the Inspector service from a Context.
var ServiceKey = cordis.NewServiceKey[*Service](ServiceName)

// NewQueryCordisRuntimeTreeReaderOf adapts any query requester.
func NewQueryCordisRuntimeTreeReaderOf(requester QueryRequester) CordisRuntimeTreeReader {
	return &requesterCordisRuntimeTreeReader{requester: requester}
}

type requesterCordisRuntimeTreeReader struct {
	requester QueryRequester
}

// GetTree requests `cordis-tree/get` and returns its tree.
func (r *requesterCordisRuntimeTreeReader) GetTree() (CordisRuntimeTree, error) {
	result, err := r.requester.Request(InspectorQuery{Op: QueryCordisTreeGet})
	if err != nil {
		return CordisRuntimeTree{}, err
	}
	return *result.Tree, nil
}
