// Port of DSH packages/experimental/inspector/src/worker/cdp/protocol.ts.
//
// Minimal CDP request and transport types owned by the Worker.

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CdpRequest is one parsed client request.
type CdpRequest struct {
	// ID is the caller-supplied request id.
	ID int64
	// Method is the CDP method name.
	Method string
	// Params are the request parameters (never nil).
	Params *sessionformat.Object
}

// CdpTransport is one connected DevTools transport.
type CdpTransport struct {
	// Send writes one JSON payload.
	Send func(payload *sessionformat.Object)
	// Close closes the connection.
	Close func()
}

// ParseCdpRequest parses one DevTools request before routing it.
func ParseCdpRequest(value sessionformat.Value) (CdpRequest, error) {
	record, ok := plainObject(value)
	if !ok {
		return CdpRequest{}, fmt.Errorf("inspector CDP: invalid request")
	}
	id, idOK := safeInteger(record.At("id"))
	method, methodOK := record.At("method").(string)
	params, hasParams := record.Get("params")
	if !idOK || id < 0 || !methodOK || method == "" {
		return CdpRequest{}, fmt.Errorf("inspector CDP: invalid request")
	}
	dto := sessionformat.NewObject()
	if hasParams {
		object, ok := plainObject(params)
		if !ok {
			return CdpRequest{}, fmt.Errorf("inspector CDP: invalid request")
		}
		dto = object
	}
	return CdpRequest{ID: id, Method: method, Params: dto}, nil
}

// CdpError builds a stable CDP error response.
func CdpError(id int64, code int, message string) *sessionformat.Object {
	return sessionformat.NewObject("id", float64(id), "error",
		sessionformat.NewObject("code", float64(code), "message", message))
}

// SendCdpFailure sends one failed CDP operation using the domain error code.
func SendCdpFailure(transport CdpTransport, request CdpRequest, err error) {
	message := err.Error()
	transport.Send(CdpError(request.ID, -32000, message))
}

// RespondToCdpRequest settles one CDP operation through its transport.
func RespondToCdpRequest(transport CdpTransport, request CdpRequest, operation func() (*sessionformat.Object, error)) {
	result, err := operation()
	if err != nil {
		SendCdpFailure(transport, request, err)
		return
	}
	transport.Send(sessionformat.NewObject("id", float64(request.ID), "result", result))
}
