// Port of DSH packages/experimental/inspector/src/host/inspection/network.ts
// (full fetch capture) and src/shared/bridge/messages/network.ts (topics).
//
// DSH wraps `globalThis.fetch`; in ZeoKeel the process-wide outbound HTTP path is
// `http.DefaultTransport` (the same decision `packages/util/http-proxy` records
// for undici's global dispatcher), so capture installs a RoundTripper there and
// restores the previous value on stop.
//
// 偏差: Go's response body is a stream that cannot be cloned. DSH reads a clone
// concurrently and therefore captures the whole body even when the caller reads
// none of it; the Go wrapper observes the bytes the caller actually reads
// (bounded by the same limits). 用户可见后果: a response body the host never
// consumes shows no captured bytes in DevTools.

package inspector

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Fetch observation topics (`FETCH_TOPICS`).
var FetchTopics = []string{
	"fetch/start",
	"fetch/request-body-chunk",
	"fetch/request-body-end",
	"fetch/response",
	"fetch/response-body-chunk",
	"fetch/end",
	"fetch/error",
}

// NetworkTopics are the observation topics published by the Host network
// adapter.
var NetworkTopics = FetchTopics

// FetchCaptureOptions are the per-body capture limits.
type FetchCaptureOptions struct {
	// MaxRequestBodyBytes is the retained request-body prefix.
	MaxRequestBodyBytes int
	// MaxResponseBodyBytes is the retained response-body prefix.
	MaxResponseBodyBytes int
	// MaxChunkBytes is the largest raw slice encoded into one observation.
	MaxChunkBytes int
}

// FetchObserver owns one active capture installation.
type FetchObserver struct {
	mutex     sync.Mutex
	transport http.RoundTripper
	previous  http.RoundTripper
	publisher Publisher
	options   FetchCaptureOptions
	nextID    atomic.Int64
	stopped   bool
}

// InstallFetchObserver installs full capture for every later request made
// through the process default transport.
func InstallFetchObserver(publisher Publisher, options FetchCaptureOptions) (*FetchObserver, error) {
	previous := http.DefaultTransport
	if previous == nil {
		return nil, fmt.Errorf("inspector: the default HTTP transport is unavailable")
	}
	observer := &FetchObserver{previous: previous, publisher: publisher, options: options}
	observer.transport = &observedTransport{observer: observer, next: previous}
	http.DefaultTransport = observer.transport
	return observer, nil
}

// Stop restores the prior transport. In-flight captures finish on their own
// readers; a caller that abandons a body leaves its observer attached.
func (o *FetchObserver) Stop() error {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	if o.stopped {
		return nil
	}
	o.stopped = true
	if http.DefaultTransport == o.transport {
		http.DefaultTransport = o.previous
	}
	return nil
}

type observedTransport struct {
	observer *FetchObserver
	next     http.RoundTripper
}

// RoundTrip captures one request and its response.
func (t *observedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	observer := t.observer
	requestID := fmt.Sprintf("fetch-%d", observer.nextID.Add(1))
	hasBody := request.Body != nil && request.Body != http.NoBody

	observer.publish("fetch/start", sessionformat.NewObject(
		"requestId", requestID,
		"url", request.URL.String(),
		"method", request.Method,
		"headers", headerEntries(request.Header),
		"hasBody", hasBody,
		"wallTimeMs", float64(nowWallClockMs()),
	))

	if hasBody {
		capture := &requestBodyCapture{
			reader:    request.Body,
			publisher: observer.publisher,
			requestID: requestID,
			limit:     observer.options.MaxRequestBodyBytes,
			chunk:     observer.options.MaxChunkBytes,
		}
		request.Body = capture
	}

	response, err := t.next.RoundTrip(request)
	if hasBody {
		if capture, ok := request.Body.(*requestBodyCapture); ok {
			capture.finish()
		}
	}
	if err != nil {
		observer.publish("fetch/error", sessionformat.NewObject(
			"requestId", requestID,
			"message", renderFetchError(err),
			"canceled", isCanceled(request, err),
		))
		return nil, err
	}

	mimeType := ""
	if contentType := response.Header.Get("Content-Type"); contentType != "" {
		mimeType = strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	}
	observer.publish("fetch/response", sessionformat.NewObject(
		"requestId", requestID,
		"url", responseURL(response, request),
		"status", float64(response.StatusCode),
		"statusText", response.Status,
		"headers", headerEntries(response.Header),
		"mimeType", mimeType,
	))

	if response.Body != nil && response.Body != http.NoBody {
		response.Body = &responseBodyCapture{
			reader:    response.Body,
			publisher: observer.publisher,
			requestID: requestID,
			limit:     observer.options.MaxResponseBodyBytes,
			chunk:     observer.options.MaxChunkBytes,
		}
	} else {
		observer.publish("fetch/end", sessionformat.NewObject(
			"requestId", requestID, "capturedBytes", float64(0), "responseBodyTruncated", false,
		))
	}
	return response, nil
}

func (o *FetchObserver) publish(topic string, payload *sessionformat.Object) {
	_ = o.publisher.Publish(topic, payload, NowMonotonicMs())
}

type requestBodyCapture struct {
	mutex     sync.Mutex
	reader    io.ReadCloser
	publisher Publisher
	requestID string
	limit     int
	chunk     int
	captured  int
	ended     bool
}

func (c *requestBodyCapture) Read(buffer []byte) (int, error) {
	count, err := c.reader.Read(buffer)
	if count > 0 {
		c.emit(buffer[:count])
	}
	if err != nil {
		c.finish()
	}
	return count, err
}

// Close closes the captured request body and ends its observation.
func (c *requestBodyCapture) Close() error {
	c.finish()
	return c.reader.Close()
}

func (c *requestBodyCapture) emit(bytes []byte) {
	c.mutex.Lock()
	remaining := c.limit - c.captured
	c.mutex.Unlock()
	if remaining <= 0 {
		return
	}
	offset := 0
	for offset < len(bytes) {
		c.mutex.Lock()
		remaining = c.limit - c.captured
		chunk := c.chunk
		c.mutex.Unlock()
		if remaining <= 0 {
			return
		}
		size := len(bytes) - offset
		if size > remaining {
			size = remaining
		}
		if size > chunk {
			size = chunk
		}
		data := base64.StdEncoding.EncodeToString(bytes[offset : offset+size])
		_ = c.publisher.Publish("fetch/request-body-chunk",
			sessionformat.NewObject("requestId", c.requestID, "data", data), NowMonotonicMs())
		c.mutex.Lock()
		c.captured += size
		c.mutex.Unlock()
		offset += size
	}
}

func (c *requestBodyCapture) finish() {
	c.mutex.Lock()
	if c.ended {
		c.mutex.Unlock()
		return
	}
	c.ended = true
	captured := c.captured
	truncated := captured >= c.limit
	c.mutex.Unlock()
	_ = c.publisher.Publish("fetch/request-body-end",
		sessionformat.NewObject("requestId", c.requestID, "capturedBytes", float64(captured), "truncated", truncated),
		NowMonotonicMs())
}

type responseBodyCapture struct {
	mutex     sync.Mutex
	reader    io.ReadCloser
	publisher Publisher
	requestID string
	limit     int
	chunk     int
	captured  int
	ended     bool
}

func (c *responseBodyCapture) Read(buffer []byte) (int, error) {
	count, err := c.reader.Read(buffer)
	if count > 0 {
		c.emit(buffer[:count])
	}
	if err != nil {
		c.finish()
	}
	return count, err
}

// Close closes the captured response body and ends its observation.
func (c *responseBodyCapture) Close() error {
	c.finish()
	return c.reader.Close()
}

func (c *responseBodyCapture) emit(bytes []byte) {
	offset := 0
	for offset < len(bytes) {
		c.mutex.Lock()
		remaining := c.limit - c.captured
		chunk := c.chunk
		c.mutex.Unlock()
		if remaining <= 0 {
			return
		}
		size := len(bytes) - offset
		if size > remaining {
			size = remaining
		}
		if size > chunk {
			size = chunk
		}
		data := base64.StdEncoding.EncodeToString(bytes[offset : offset+size])
		_ = c.publisher.Publish("fetch/response-body-chunk",
			sessionformat.NewObject("requestId", c.requestID, "data", data), NowMonotonicMs())
		c.mutex.Lock()
		c.captured += size
		c.mutex.Unlock()
		offset += size
	}
}

func (c *responseBodyCapture) finish() {
	c.mutex.Lock()
	if c.ended {
		c.mutex.Unlock()
		return
	}
	c.ended = true
	captured := c.captured
	truncated := captured >= c.limit
	c.mutex.Unlock()
	_ = c.publisher.Publish("fetch/end", sessionformat.NewObject(
		"requestId", c.requestID,
		"capturedBytes", float64(captured),
		"responseBodyTruncated", truncated,
	), NowMonotonicMs())
}

// headerEntries flattens headers into `[name, value]` pairs. Go maps have no
// insertion order, so names are sorted for a stable observation.
func headerEntries(headers http.Header) []sessionformat.Value {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]sessionformat.Value, 0, len(headers))
	for _, name := range names {
		for _, value := range headers[name] {
			entries = append(entries, []sessionformat.Value{strings.ToLower(name), value})
		}
	}
	return entries
}

func responseURL(response *http.Response, request *http.Request) string {
	if response.Request != nil && response.Request.URL != nil {
		return response.Request.URL.String()
	}
	return request.URL.String()
}

func renderFetchError(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%T: %s", err, err.Error())
}

func isCanceled(request *http.Request, err error) bool {
	if request.Context() != nil && request.Context().Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// nowWallClockMs is `Date.now()`.
func nowWallClockMs() int64 {
	return time.Now().UnixMilli()
}
