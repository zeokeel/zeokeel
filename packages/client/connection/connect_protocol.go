// Port of DSH packages/client/connection/src/connect-protocol.ts.
//
// API connection inputs shared by the Host and its clients.

package connection

// ConnectionInteractions is whether a Peer participates in forwarded human
// interactions: InteractionsAnswer or InteractionsNone.
type ConnectionInteractions = string

// Interaction modes.
const (
	InteractionsAnswer ConnectionInteractions = "answer"
	InteractionsNone   ConnectionInteractions = "none"
)

// ConnectPath is the launch-token exchange route for API clients.
const ConnectPath = "/connect"
