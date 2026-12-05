// Port of DSH packages/client/connection/src/http-bridge.ts.
//
// net/http ↔ Fetch-shaped bridge for the /api transport (host side of the web
// carrier; the fetch-shaped handler itself is transport-agnostic).

package connection

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
)

// DefaultMaxRequestBodyBytes is the default carrier cap for all HTTP RPC
// bodies: sized for the default aggregate image limit (200 MiB) after base64
// expansion plus envelope headroom, rounded up for slack. The bridge buffers
// each body in memory, so this cap is also the per-request resident bound.
const DefaultMaxRequestBodyBytes = 300 * 1024 * 1024

// bridgeOrigin is the placeholder origin requests are resolved against.
const bridgeOrigin = "dsh.internal"

// trackedBody records whether a streaming request body was read to its end.
type trackedBody struct {
	io.ReadCloser
	ended atomic.Bool
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		b.ended.Store(true)
	}
	return n, err
}

func refuseTooLarge(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	w.Header()["Content-Type"] = nil
	w.WriteHeader(http.StatusRequestEntityTooLarge)
}

// Bridge bridges one net/http request to the fetch-shaped handler (client
// close aborts the request context; response writes stop on disconnect and
// drain the remaining body). maxRequestBodyBytes <= 0 uses the default.
func Bridge(w http.ResponseWriter, r *http.Request, apiHandler ConnectionFetchHandler, peer PeerScope, maxRequestBodyBytes int64) error {
	if maxRequestBodyBytes <= 0 {
		maxRequestBodyBytes = DefaultMaxRequestBodyBytes
	}
	signal := r.Context()
	target := &url.URL{Scheme: "http", Host: bridgeOrigin, Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	bodyMode := apiHandler.RequestBodyMode(method, target)
	request := r.Clone(signal)
	request.URL = target
	request.RequestURI = ""
	var streamed *trackedBody
	if bodyMode == BodyBuffered {
		if declared := r.Header.Get("Content-Length"); declared != "" {
			if length, err := strconv.ParseFloat(declared, 64); err == nil && length > float64(maxRequestBodyBytes) {
				refuseTooLarge(w)
				return nil
			}
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
		if err != nil {
			return err
		}
		if int64(len(body)) > maxRequestBodyBytes {
			refuseTooLarge(w)
			return nil
		}
		request.Body = io.NopCloser(bytes.NewReader(body))
		request.ContentLength = int64(len(body))
	} else {
		streamed = &trackedBody{ReadCloser: r.Body}
		request.Body = streamed
	}
	response, err := apiHandler.Fetch(request, peer)
	if err != nil {
		return err
	}
	if response == nil {
		response = &Response{Status: http.StatusOK}
	}
	requestUnread := streamed != nil && !streamed.ended.Load()
	for name, values := range response.Header {
		w.Header()[name] = append([]string(nil), values...)
	}
	if _, set := w.Header()["Content-Type"]; !set {
		w.Header()["Content-Type"] = nil
	}
	if requestUnread {
		w.Header().Set("Connection", "close")
	}
	status := response.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if response.Body == nil {
		return nil
	}
	if closer, ok := response.Body.(io.Closer); ok {
		defer closer.Close()
	}
	flusher, _ := w.(http.Flusher)
	chunk := make([]byte, 32*1024)
	for {
		n, readErr := response.Body.Read(chunk)
		// Drain without writing after disconnect.
		if n > 0 && signal.Err() == nil {
			if _, writeErr := w.Write(chunk[:n]); writeErr == nil && flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}
