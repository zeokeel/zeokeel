// Port of DSH packages/util/plugin-detail/src/response.ts.
//
// HTTP responses of Host routes that serve images beside detail documents.

package plugindetail

import (
	"net/http"
	"strconv"
)

// DetailImage is an image read beside a detail document.
type DetailImage struct {
	Bytes     []byte
	MediaType string
}

// failureStatus is the HTTP status of each detail failure.
var failureStatus = map[DetailFailureReason]int{
	ReasonTooLarge: 413, ReasonNetwork: 502, ReasonDenied: 403, ReasonGitUnavailable: 503, ReasonInvalid: 400,
}

// Response is a complete HTTP response (DSH returns a fetch `Response`).
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// WriteTo writes the response to w.
func (r *Response) WriteTo(w http.ResponseWriter) {
	for name, values := range r.Header {
		w.Header()[name] = values
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(r.Body)))
	w.WriteHeader(r.Status)
	_, _ = w.Write(r.Body)
}

// DetailImageResponse is the response of an image route: the image (image
// non-nil), 404 when there is none (image nil, failure ""), or the failure's
// status with its reason as the body. Every response carries
// `X-Content-Type-Options: nosniff` and a sandbox content security policy,
// because an SVG opened directly would otherwise run scripts on the
// authenticated API origin; only an image gets cacheControl. `invalid` also
// answers a malformed request.
func DetailImageResponse(image *DetailImage, failure DetailFailureReason, cacheControl string) *Response {
	status, body, contentType := 0, []byte(nil), ""
	switch {
	case image != nil:
		// A copy, so the caller's buffer is not retained.
		status, body, contentType = 200, append([]byte(nil), image.Bytes...), image.MediaType
	case failure == "":
		status, body = 404, []byte("not found")
	default:
		status, body = failureStatus[failure], []byte(failure)
	}
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	cache := "no-store"
	if status == 200 {
		cache = cacheControl
	}
	header := http.Header{}
	header.Set("Content-Type", contentType)
	header.Set("Cache-Control", cache)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	return &Response{Status: status, Header: header, Body: body}
}
