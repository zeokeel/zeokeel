// Port of DSH packages/client/connection/src/rpc.ts (Host-relevant half).
//
// Generic unary RPC contracts shared by the Host and Client Connection halves.
// DSH's ClientConnectionRpc (the browser caller) is not ported.

package connection

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// RpcID is the correlation id minted by a caller and echoed by the Connection
// response.
type RpcID = string

// ConnectionRpcFailure is the carrier-neutral failure returned by one logical
// RPC endpoint. Details is a JSON object (nil encodes as `{}`).
type ConnectionRpcFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details"`
}

// MarshalJSON writes `{code, message, details}` with nil details as `{}`.
func (f ConnectionRpcFailure) MarshalJSON() ([]byte, error) {
	details := f.Details
	if details == nil {
		details = map[string]any{}
	}
	return marshalOrdered([]field{{"code", f.Code}, {"message", f.Message}, {"details", details}})
}

// JSONNull is an explicit JSON `null` success value; a nil Value is the
// absent (`undefined`) value, which the envelope omits.
var JSONNull = json.RawMessage("null")

// ConnectionRpcResult is the carrier-neutral result returned by one logical
// RPC endpoint: `{ok: true, value?}` or `{ok: false, error}`.
type ConnectionRpcResult struct {
	OK bool
	// Value is the success value; nil means absent (the `value` field is
	// omitted), JSONNull is an explicit null.
	Value any
	Error *ConnectionRpcFailure
}

// MarshalJSON writes the result in DSH's field order.
func (r ConnectionRpcResult) MarshalJSON() ([]byte, error) {
	if !r.OK {
		failure := ConnectionRpcFailure{}
		if r.Error != nil {
			failure = *r.Error
		}
		return marshalOrdered([]field{{"ok", false}, {"error", failure}})
	}
	if r.Value == nil {
		return marshalOrdered([]field{{"ok", true}})
	}
	return marshalOrdered([]field{{"ok", true}, {"value", r.Value}})
}

// ConnectionRpcAttachment is one binary value separated from a successful RPC
// result before transport framing.
type ConnectionRpcAttachment struct {
	// Path is the result-relative path (string keys and int indices) occupied
	// by the attachment's `null` placeholder.
	Path []any
	// Bytes is carried outside the JSON response metadata.
	Bytes []byte
}

// ConnectionRpcHandlerResult is a successful or failed handler result ready
// for Connection transport framing.
type ConnectionRpcHandlerResult struct {
	ConnectionRpcResult
	// Attachments are binary fields already projected by the handler that
	// owns the result protocol (success only).
	Attachments []ConnectionRpcAttachment
}

// Success builds `{ok: true, value}`.
func Success(value any) ConnectionRpcHandlerResult {
	return ConnectionRpcHandlerResult{ConnectionRpcResult: ConnectionRpcResult{OK: true, Value: value}}
}

// Failure builds `{ok: false, error}`.
func Failure(failure ConnectionRpcFailure) ConnectionRpcHandlerResult {
	return ConnectionRpcHandlerResult{ConnectionRpcResult: ConnectionRpcResult{Error: &failure}}
}

// TransportError converts a rejected transport operation into a generic
// `gateway/internal` failure preserving the available message.
func TransportError(err any) ConnectionRpcResult {
	return ConnectionRpcResult{Error: &ConnectionRpcFailure{
		Code: "gateway/internal", Message: errorMessage(err), Details: map[string]any{},
	}}
}

func errorMessage(err any) string {
	if e, ok := err.(error); ok {
		return e.Error()
	}
	return fmt.Sprint(err)
}

// ClientRequest is the full request envelope carried by Connection RPC
// transports. Payload is the raw JSON payload (nil when absent).
type ClientRequest struct {
	Type    string          `json:"type"`
	RpcID   RpcID           `json:"rpcId"`
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ServerResponse is the full response envelope carried by Connection RPC
// transports.
type ServerResponse struct {
	Type   string              `json:"type"`
	RpcID  RpcID               `json:"rpcId"`
	Result ConnectionRpcResult `json:"result"`
}

// MarshalJSON writes `{type, rpcId, result}`.
func (s ServerResponse) MarshalJSON() ([]byte, error) {
	return marshalOrdered([]field{{"type", s.Type}, {"rpcId", s.RpcID}, {"result", s.Result}})
}

// ConnectionTrustRequest carries the HTTP request facts consumed by browser
// trust and authentication.
type ConnectionTrustRequest struct {
	// Headers are the request headers; the authority is under "Host".
	Headers http.Header
	// Signal is the cancellation of the request.
	Signal context.Context
	// Socket is the current disconnection state of a native carrier.
	Socket webserver.SocketState
	// Method and URL (the request target) are supplied by the HTTP carrier.
	Method string
	URL    string
}

// AuthenticationProvider is a credential verifier returning the existing Peer
// this request may represent, or nil to try the next provider. A panic counts
// as a verification failure (DSH: a thrown exception).
type AuthenticationProvider interface {
	Authenticate(request *ConnectionTrustRequest) PeerScope
}

// AuthenticationProviderFunc adapts a function to AuthenticationProvider.
type AuthenticationProviderFunc func(request *ConnectionTrustRequest) PeerScope

// Authenticate implements AuthenticationProvider.
func (f AuthenticationProviderFunc) Authenticate(request *ConnectionTrustRequest) PeerScope {
	return f(request)
}

// PeerAdmission is the outcome of admitting one request: the Peer it speaks
// for, or the status (401, 403, 503) refusing it.
type PeerAdmission struct {
	Peer      PeerScope
	Rejection int
}

// ConnectionRpcHandler is invoked after Connection has decoded the transport
// envelope. payload is the raw envelope payload (nil when absent); signal is
// the request cancellation; peer is the Peer the carrier admitted. A returned
// error is a handler failure (HTTP 500).
type ConnectionRpcHandler func(endpoint string, payload json.RawMessage, signal context.Context, peer PeerScope) (ConnectionRpcHandlerResult, error)

// ConnectionRpcEndpointMatcher is the synchronous ownership test for one
// endpoint on a shared RPC channel.
type ConnectionRpcEndpointMatcher func(endpoint string) bool

// ConnectionFetchMethod is an HTTP method supported by exact Fetch routes:
// GET, HEAD or POST.
type ConnectionFetchMethod = string

// ConnectionRequestBodyMode is how the HTTP bridge presents one request body
// to its Fetch route: "buffered" or "streaming".
type ConnectionRequestBodyMode = string

// Request body modes.
const (
	BodyBuffered  ConnectionRequestBodyMode = "buffered"
	BodyStreaming ConnectionRequestBodyMode = "streaming"
)

// Response is a Fetch-shaped response (DSH: WHATWG Response).
type Response = webserver.Response

// ConnectionFetchRoute is one exact, transport-independent Fetch route owned
// by a Host feature.
type ConnectionFetchRoute struct {
	// Path is the absolute path below `/api`.
	Path string
	// Methods this route owns.
	Methods []ConnectionFetchMethod
	// RequestBody is BodyBuffered (obeys the configured cap) or BodyStreaming.
	RequestBody ConnectionRequestBodyMode
	// Fetch handles one request after the carrier applied its trust and
	// authentication policy. Only owner Peers reach an exact route.
	Fetch func(request *http.Request) (*Response, error)
}

// ConnectionFetchHandler is the transport-independent Fetch handler used by
// HTTP and worker carriers.
type ConnectionFetchHandler interface {
	// RequestBodyMode resolves body handling before the bridge reads any
	// request bytes.
	RequestBodyMode(method string, target *url.URL) ConnectionRequestBodyMode
	// Fetch dispatches one already-authenticated request as peer.
	Fetch(request *http.Request, peer PeerScope) (*Response, error)
}

// HostConnectionHandle is the Host `ctx.connection` surface consumed by
// transport-independent adapters. Go has no Context-bound service views, so
// every registration names its owner Context explicitly (DSH: the Context
// that read `ctx.connection`).
type HostConnectionHandle interface {
	// HandleRPC registers one authenticated absolute channel prefix.
	HandleRPC(owner cordis.Context, channel string, handler ConnectionRpcHandler) (func(), error)
	// InterceptRPC intercepts owned endpoints on the shared `/api` channel.
	InterceptRPC(owner cordis.Context, channel string, matches ConnectionRpcEndpointMatcher, handler ConnectionRpcHandler) (func(), error)
	// RegisterFetch registers one exact route on the shared API channel.
	RegisterFetch(owner cordis.Context, route ConnectionFetchRoute) (func(), error)
	// BrowserPeer is the Connection-owned Peer for trusted in-process callers.
	BrowserPeer() PeerScope
	// AllowsRemoteAuthorities reports whether trustedHosts names a
	// non-loopback hostname.
	AllowsRemoteAuthorities() bool
	// CreateSharedFetchHandler composes exact Fetch routes and the
	// shared-channel RPC interceptor.
	CreateSharedFetchHandler(channel string) ConnectionFetchHandler
	// Admit applies Host/Origin checks and admits the first live Peer.
	Admit(request *ConnectionTrustRequest) PeerAdmission
	// CreatePeer creates an independent in-process Peer owned by owner.
	CreatePeer(owner cordis.Context, options PeerOptions) (PeerScope, error)
	// Authentication is the credential verifier sub-service.
	Authentication() *ConnectionAuthentication
}

// field is one ordered JSON object member.
type field struct {
	key   string
	value any
}

// marshalOrdered writes an object with the given member order, the way
// JSON.stringify writes an object literal.
func marshalOrdered(fields []field) ([]byte, error) {
	out := []byte{'{'}
	for i, f := range fields {
		if i > 0 {
			out = append(out, ',')
		}
		key, _ := json.Marshal(f.key)
		out = append(out, key...)
		out = append(out, ':')
		value, err := MarshalJSValue(f.value)
		if err != nil {
			return nil, err
		}
		out = append(out, value...)
	}
	return append(out, '}'), nil
}
