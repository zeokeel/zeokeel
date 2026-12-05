// Port of DSH packages/experimental/inspector/src/host/bridge/rpc.ts.
//
// Host-side non-CDP query bridge over the Worker channel.

package inspector

import sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"

// HostBridgeRPC owns query correlation for one Host source generation.
type HostBridgeRPC struct {
	connection *QueryConnection
	port       *MessagePort
}

// NewHostBridgeRPC creates the requester for one Host source generation.
func NewHostBridgeRPC(port *MessagePort, options QueryConnectionOptions) *HostBridgeRPC {
	return &HostBridgeRPC{connection: NewQueryConnection(options), port: port}
}

// ConnectPort connects query writes after the Worker accepts the Host source.
func (r *HostBridgeRPC) ConnectPort(source SourceDescriptor) error {
	return r.connection.Connect(source.SourceID, source.Generation, func(frame QueryRequestFrame) error {
		r.port.Post(frame.Object())
		return nil
	})
}

// Receive consumes a query response when the value belongs to the protocol.
func (r *HostBridgeRPC) Receive(value sessionformat.Value) (bool, error) {
	return r.connection.Receive(value)
}

// Disconnect rejects pending requests for a replaced generation.
func (r *HostBridgeRPC) Disconnect(reason string) { r.connection.Disconnect(reason) }

// Close permanently rejects pending requests.
func (r *HostBridgeRPC) Close(reason string) { r.connection.Close(reason) }

// Request implements QueryRequester.
func (r *HostBridgeRPC) Request(query InspectorQuery) (InspectorQueryResult, error) {
	return r.connection.Request(query)
}
