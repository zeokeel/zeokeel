// Port of DSH packages/host/authentication-token/src/types.ts.
//
// Internal HTTP facts consumed by the default token and cookie
// implementation. DSH's ConnectionIndexResponse (writeHead/end) is Go's
// http.ResponseWriter.

package authenticationtoken

// ConnectionIndexRequest is the request metadata accepted by the token
// exchange (ConnectionTrustRequest already carries method and url).
type ConnectionIndexRequest = ConnectionTrustRequest

// ConnectionInteractions is the forwarded interaction participation for one
// API connection: "answer" or "none".
type ConnectionInteractions = string
