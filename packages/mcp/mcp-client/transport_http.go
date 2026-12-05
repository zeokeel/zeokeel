// Port of @modelcontextprotocol/client's StreamableHTTPClientTransport: one
// POST per client message, an optional server-to-client event-stream GET, and
// the `MCP-Session-Id` / `MCP-Protocol-Version` headers.

package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
)

// httpRequest is one transport-level request (OAuth wrapping observes these).
type httpRequest struct {
	Method  string
	URL     string
	Headers http.Header
	Body    []byte
}

// httpResponse is one transport-level response; Body streams.
type httpResponse struct {
	Status int
	Header http.Header
	Body   io.ReadCloser
}

// FetchFunc sends one request; the default uses net/http, and an OAuth-bound
// implementation attaches the active grant.
type FetchFunc func(ctx context.Context, request *httpRequest) (*httpResponse, error)

// defaultFetch sends one request with net/http.
func defaultFetch(ctx context.Context, request *httpRequest) (*httpResponse, error) {
	outgoing, err := http.NewRequestWithContext(ctx, request.Method, request.URL, strings.NewReader(string(request.Body)))
	if err != nil {
		return nil, err
	}
	for name, values := range request.Headers {
		for _, value := range values {
			outgoing.Header.Add(name, value)
		}
	}
	client := &http.Client{}
	response, err := client.Do(outgoing)
	if err != nil {
		return nil, err
	}
	return &httpResponse{Status: response.StatusCode, Header: response.Header, Body: response.Body}, nil
}

// Resumable server-to-client stream budget: the SDK's default reconnection
// options (`initialReconnectionDelay`, `reconnectionDelayGrowFactor`,
// `maxReconnectionDelay`, `maxRetries`).
const (
	eventStreamInitialDelayMs  = 1000
	eventStreamDelayGrowFactor = 1.5
	eventStreamMaxDelayMs      = 30000
	eventStreamMaxRetries      = 2
)

// streamOutcome is how one server-to-client stream ended.
type streamOutcome int

const (
	// streamEnded ended cleanly; the stream may be resumed.
	streamEnded streamOutcome = iota
	// streamErrored failed; the stream may be resumed.
	streamErrored
	// streamRefused was not offered by the server (404/400/405); it is never
	// retried.
	streamRefused
	// streamClosed lost the race with Close.
	streamClosed
)

// httpTransport is the Streamable HTTP transport.
type httpTransport struct {
	url     string
	headers map[string]string
	fetch   FetchFunc

	mu       sync.Mutex
	session  string
	protocol string
	closed   bool
	// lastEventID is the id of the last event of the server-to-client stream,
	// sent back as `Last-Event-ID` when the stream is resumed.
	lastEventID string
	gets        sync.WaitGroup
	// done closes with the transport so a pending reconnection delay stops.
	done       chan struct{}
	streamOnce sync.Once
	resumeOnce sync.Once

	// observers are wired by the owner before Start and read from the stream
	// goroutine and from a concurrent Close, so they have their own lock.
	observers observers
}

func newHTTPTransport(url string, headers map[string]string, fetch FetchFunc) *httpTransport {
	if fetch == nil {
		fetch = defaultFetch
	}
	return &httpTransport{url: url, headers: headers, fetch: fetch, done: make(chan struct{})}
}

// Start validates the endpoint. The server-to-client stream opens once the
// client announced itself (`notifications/initialized`), as the SDK does.
func (t *httpTransport) Start(ctx context.Context) error {
	if _, err := parseHTTPURL(t.url); err != nil {
		return err
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return &ConnectionClosedError{}
	}
	return nil
}

// Send POSTs one frame and dispatches the answers it carries.
func (t *httpTransport) Send(ctx context.Context, frame []byte) error {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return &ConnectionClosedError{}
	}
	request := &httpRequest{Method: http.MethodPost, URL: t.url, Headers: t.baseHeaders(true), Body: frame}
	response, err := t.fetch(ctx, request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	t.captureSession(response)
	if response.Status == http.StatusAccepted || response.Status == http.StatusNoContent {
		// MCP: the server MAY send requests and notifications on the
		// server-to-client stream, which opens once the client announced
		// itself.
		if isInitializedNotification(frame) {
			t.startEventStream()
		}
		return nil
	}
	if response.Status < 200 || response.Status >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		return classifyHTTP(response.Status, string(body), t.url)
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("content-type"))
	if mediaType == "text/event-stream" {
		return t.readEventStream(ctx, response.Body)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxStdioFrame))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	t.dispatchPayload(body)
	return nil
}

// readEventStream dispatches SSE events until the response for the POST
// arrives, the stream ends, or ctx is cancelled. A stream that breaks before
// its response and carried an event id is resumed with `Last-Event-ID`, so the
// replayed events (including the response) still arrive.
func (t *httpTransport) readEventStream(ctx context.Context, body io.Reader) error {
	reader := bufio.NewReaderSize(body, 32<<10)
	resumable := false
	for {
		event, id, err := readSSEEvent(reader)
		if id != "" {
			t.setLastEvent(id)
			resumable = true
		}
		if event != nil {
			if done := t.dispatchPayload(event); done {
				return nil
			}
		}
		if err != nil {
			t.startResumption(resumable)
			if errors.Is(err, io.EOF) {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			return err
		}
	}
}

// dispatchPayload dispatches one JSON-RPC payload and reports whether it
// carried a response (so the POST's stream can end).
func (t *httpTransport) dispatchPayload(payload []byte) bool {
	payload = trimSpaceBytes(payload)
	if len(payload) == 0 {
		return false
	}
	if payload[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(payload, &batch); err != nil {
			t.emitError(&InvalidResultError{Message: "MCP server sent an invalid JSON-RPC batch: " + err.Error()})
			return false
		}
		done := false
		for _, item := range batch {
			if t.dispatchOne(item) {
				done = true
			}
		}
		return done
	}
	return t.dispatchOne(payload)
}

func (t *httpTransport) dispatchOne(payload []byte) bool {
	var message rpcMessage
	if err := json.Unmarshal(payload, &message); err != nil {
		t.emitError(&InvalidResultError{Message: "MCP server sent an invalid JSON-RPC message: " + err.Error()})
		return false
	}
	if receiver := t.observers.messageSnapshot(); receiver != nil {
		receiver(payload)
	}
	return len(message.ID) > 0 && message.Method == ""
}

// startEventStream opens the server-to-client stream once.
func (t *httpTransport) startEventStream() {
	t.streamOnce.Do(func() {
		t.gets.Add(1)
		go func() {
			defer t.gets.Done()
			t.eventStream()
		}()
	})
}

// startResumption resumes a broken POST stream with `Last-Event-ID`; the
// resumed stream carries the replayed events, including the pending response.
func (t *httpTransport) startResumption(resumable bool) {
	if !resumable || t.isClosed() || t.lastEvent() == "" {
		return
	}
	t.resumeOnce.Do(func() {
		t.gets.Add(1)
		go func() {
			defer t.gets.Done()
			t.readServerStream()
		}()
	})
}

// eventStream keeps the server-to-client stream open, resuming it with
// `Last-Event-ID` after an interruption under the SDK's reconnection budget.
func (t *httpTransport) eventStream() {
	reconnects := 0
	for {
		outcome := t.readServerStream()
		switch outcome {
		case streamClosed, streamRefused:
			return
		}
		if t.isClosed() {
			return
		}
		if reconnects >= eventStreamMaxRetries {
			t.emitError(fmt.Errorf("Maximum reconnection attempts (%d) exceeded.", eventStreamMaxRetries))
			return
		}
		delay := eventStreamDelay(reconnects)
		reconnects++
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-t.done:
			timer.Stop()
			return
		}
	}
}

// readServerStream opens one server-to-client stream, dispatches its messages,
// and records the ids needed to resume it.
func (t *httpTransport) readServerStream() streamOutcome {
	headers := t.baseHeaders(false)
	if id := t.lastEvent(); id != "" {
		headers.Set("last-event-id", id)
	}
	request := &httpRequest{Method: http.MethodGet, URL: t.url, Headers: headers}
	ctx := context.WithoutCancel(context.Background())
	response, err := t.fetch(ctx, request)
	if err != nil {
		if t.isClosed() {
			return streamClosed
		}
		t.emitError(err)
		return streamErrored
	}
	defer func() { _ = response.Body.Close() }()
	if response.Status < 200 || response.Status >= 300 {
		if response.Status == http.StatusMethodNotAllowed || response.Status == http.StatusNotFound || response.Status == http.StatusBadRequest {
			refusal := classifyHTTP(response.Status, "", t.url)
			refusal.Kind = HTTPKindStreamRefused
			t.emitError(refusal)
			return streamRefused
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, 8<<10))
		if t.isClosed() {
			return streamClosed
		}
		t.emitError(classifyHTTP(response.Status, string(body), t.url))
		return streamErrored
	}
	reader := bufio.NewReaderSize(response.Body, 32<<10)
	for {
		event, id, err := readSSEEvent(reader)
		if id != "" {
			t.setLastEvent(id)
		}
		if event != nil {
			t.dispatchPayload(event)
		}
		if err != nil {
			t.mu.Lock()
			closed := t.closed
			t.mu.Unlock()
			if closed {
				return streamClosed
			}
			if errors.Is(err, io.EOF) {
				return streamEnded
			}
			t.emitError(fmt.Errorf("MCP event stream failed: %w", err))
			return streamErrored
		}
	}
}

// eventStreamTick is the unit of the reconnection backoff (tests shorten it).
var eventStreamTick = time.Millisecond

// eventStreamDelay is the SDK's backoff for one reconnection attempt.
func eventStreamDelay(attempt int) time.Duration {
	delay := float64(eventStreamInitialDelayMs)
	for step := 0; step < attempt; step++ {
		delay *= eventStreamDelayGrowFactor
	}
	if delay > eventStreamMaxDelayMs {
		delay = eventStreamMaxDelayMs
	}
	return time.Duration(delay) * eventStreamTick
}

// isInitializedNotification reports whether frame is the client's
// `notifications/initialized`.
func isInitializedNotification(frame []byte) bool {
	var message rpcMessage
	if err := json.Unmarshal(frame, &message); err != nil {
		return false
	}
	return message.Method == "notifications/initialized"
}

// lastEvent reads the id of the last received event.
func (t *httpTransport) lastEvent() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastEventID
}

// setLastEvent records the id of one received event.
func (t *httpTransport) setLastEvent(id string) {
	t.mu.Lock()
	t.lastEventID = id
	t.mu.Unlock()
}

// isClosed reports whether the transport was closed.
func (t *httpTransport) isClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

// readSSEEvent reads one SSE event's id and data lines; a nil payload means a
// comment, keep-alive, or id-only (priming) event.
func readSSEEvent(reader *bufio.Reader) ([]byte, string, error) {
	var data []string
	id := ""
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if len(data) > 0 || id != "" {
				return joinedSSEData(data), id, nil
			}
			return nil, "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(data) > 0 || id != "" {
				return joinedSSEData(data), id, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "id:") {
			id = strings.TrimPrefix(strings.TrimPrefix(line, "id:"), " ")
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
}

// joinedSSEData is one event's payload, or nil for an id-only event.
func joinedSSEData(data []string) []byte {
	if len(data) == 0 {
		return nil
	}
	return []byte(strings.Join(data, "\n"))
}

// baseHeaders builds the request headers of one call.
func (t *httpTransport) baseHeaders(withContentType bool) http.Header {
	headers := http.Header{}
	if withContentType {
		headers.Set("content-type", "application/json")
	}
	headers.Set("accept", "application/json, text/event-stream")
	for name, value := range t.headers {
		headers.Set(name, value)
	}
	t.mu.Lock()
	session, protocol := t.session, t.protocol
	t.mu.Unlock()
	if session != "" {
		headers.Set("mcp-session-id", session)
	}
	if protocol != "" {
		headers.Set("mcp-protocol-version", protocol)
	}
	return headers
}

// captureSession records the session id the server assigned.
func (t *httpTransport) captureSession(response *httpResponse) {
	if session := response.Header.Get("mcp-session-id"); session != "" {
		t.mu.Lock()
		t.session = session
		t.mu.Unlock()
	}
}

// Close sends the session-terminating DELETE and stops the event stream.
func (t *httpTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	session := t.session
	t.mu.Unlock()
	close(t.done)
	if session != "" {
		request := &httpRequest{Method: http.MethodDelete, URL: t.url, Headers: t.baseHeaders(false)}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if response, err := t.fetch(ctx, request); err == nil {
			_ = response.Body.Close()
		}
		cancel()
	}
	t.emitClose()
	return nil
}

// SessionID is the negotiated session id.
func (t *httpTransport) SessionID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session
}

// SetProtocolVersion records the negotiated revision.
func (t *httpTransport) SetProtocolVersion(version string) {
	t.mu.Lock()
	t.protocol = version
	t.mu.Unlock()
}

// OnMessage installs the frame receiver.
func (t *httpTransport) OnMessage(receiver func([]byte)) { t.observers.setMessage(receiver) }

// OnClose installs the closure observer.
//
// A closure that was emitted before this call is delivered immediately: Close
// runs concurrently with the connect path that installs this observer.
func (t *httpTransport) OnClose(observer func()) {
	if pending := t.observers.setClosed(observer); pending != nil {
		pending()
	}
}

// OnError installs the failure observer.
func (t *httpTransport) OnError(observer func(error)) { t.observers.setFailure(observer) }

func (t *httpTransport) emitClose() {
	if observer := t.observers.takeClosed(); observer != nil {
		observer()
	}
}

func (t *httpTransport) emitError(err error) {
	if observer := t.observers.failureSnapshot(); observer != nil {
		observer(err)
	}
}

func parseHTTPURL(value string) (string, error) {
	if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		return "", fmt.Errorf("MCP server URL must be http(s): %q", value)
	}
	return value, nil
}

func trimSpaceBytes(payload []byte) []byte {
	start := 0
	for start < len(payload) && (payload[start] == ' ' || payload[start] == '\t' || payload[start] == '\r' || payload[start] == '\n') {
		start++
	}
	end := len(payload)
	for end > start && (payload[end-1] == ' ' || payload[end-1] == '\t' || payload[end-1] == '\r' || payload[end-1] == '\n') {
		end--
	}
	return payload[start:end]
}
