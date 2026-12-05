// Port of DSH packages/experimental/liveshare/src/host/wire-json.ts.
//
// JSON payload helpers shared by the owner's HTTP adapters and Relay reads.

package liveshare

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

// JSON answers one JSON payload with the content type the owner routes use
// (DSH `new Response(JSON.stringify(value), {status, headers})`).
func JSON(value any, status int) *connection.Response {
	body, err := json.Marshal(value)
	if err != nil {
		body = []byte("null")
	}
	header := http.Header{}
	header.Set("content-type", "application/json; charset=utf-8")
	return &connection.Response{Status: status, Header: header, Body: bytes.NewReader(body)}
}

// IsRecord reports whether one decoded JSON value is a plain record, the only
// object shape wire payloads may take.
func IsRecord(value any) bool {
	_, ok := value.(map[string]any)
	return ok
}

// ReadJSONBody reads one JSON request body (DSH request.json().catch(...));
// ok is false when the body is absent or malformed.
func ReadJSONBody(request *http.Request) (any, bool) {
	if request == nil || request.Body == nil {
		return nil, false
	}
	decoder := json.NewDecoder(request.Body)
	var value any
	if err := decoder.Decode(&value); err != nil {
		if err == io.EOF {
			return nil, false
		}
		return nil, false
	}
	return value, true
}

// jsEncodeURIComponent is ECMAScript's encodeURIComponent, which the owner
// routes use to build a share link; Go's url.PathEscape leaves a different
// character set unaescaped.
func jsEncodeURIComponent(value string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	const hex = "0123456789ABCDEF"
	var out []byte
	for i := 0; i < len(value); i++ {
		b := value[i]
		if strings.IndexByte(unreserved, b) >= 0 {
			out = append(out, b)
			continue
		}
		out = append(out, '%', hex[b>>4], hex[b&0x0f])
	}
	return string(out)
}
