// Go-only port of the WebSocket transport half of pi-ai 1.7.0
// api/openai-codex-responses.js: the Codex backend's preferred transport.
//
// pi-ai sends one `{type:"response.create", ...body}` text frame per turn and
// maps the JSON frames that come back through the same Responses mapping the
// SSE transport uses. A socket is cached per (session id, account id) so a
// `websocket-cached` (and `auto`) conversation can continue the server-side
// response with `previous_response_id` plus only the new input items; a
// transport-level failure before the stream starts falls back to SSE for that
// session, which is what the SSE golden records pin.
//
// Go uses github.com/coder/websocket (the kernel's allowed dependency) where
// pi-ai uses the runtime's global WebSocket.

package llmpiai

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// codexWebSocketBeta is OPENAI_BETA_RESPONSES_WEBSOCKETS.
	codexWebSocketBeta = "responses_websockets=2026-02-06"
	// codexWebSocketConnectionLimitReachedCode is
	// WEBSOCKET_CONNECTION_LIMIT_REACHED_CODE.
	codexWebSocketConnectionLimitReachedCode = "websocket_connection_limit_reached"
	// codexPreviousResponseNotFoundCode is PREVIOUS_RESPONSE_NOT_FOUND_CODE.
	codexPreviousResponseNotFoundCode = "previous_response_not_found"
	// codexWebSocketCacheTTL is SESSION_WEBSOCKET_CACHE_TTL_MS.
	codexWebSocketCacheTTL = 5 * time.Minute
	// codexWebSocketMaxAge is SESSION_WEBSOCKET_MAX_AGE_MS.
	codexWebSocketMaxAge = 45 * time.Minute
	// codexWebSocketDefaultConnectTimeout is
	// DEFAULT_WEBSOCKET_CONNECT_TIMEOUT_MS.
	codexWebSocketDefaultConnectTimeout = 15 * time.Second
	// codexWebSocketMessageTooBigCloseCode is
	// WEBSOCKET_MESSAGE_TOO_BIG_CLOSE_CODE.
	codexWebSocketMessageTooBigCloseCode = 1009
)

// codexWebSocket kind values: how a failure may be handled.
const (
	codexWSTransport = "transport"
	codexWSApi       = "api"
	codexWSProtocol  = "protocol"
)

// codexWebSocketError is pi-ai's WebSocketCloseError / CodexApiError /
// CodexProtocolError reduced to what the retry and fallback logic reads.
type codexWebSocketError struct {
	kind    string
	code    string
	message string
}

func (e *codexWebSocketError) Error() string { return e.message }

// isCodexWSNonTransportError is isCodexNonTransportError.
func isCodexWSNonTransportError(err error) bool {
	var wsErr *codexWebSocketError
	if !errors.As(err, &wsErr) {
		return false
	}
	return wsErr.kind == codexWSApi || wsErr.kind == codexWSProtocol
}

func codexWSCode(err error) string {
	var wsErr *codexWebSocketError
	if errors.As(err, &wsErr) {
		return wsErr.code
	}
	return ""
}

// codexSocket is the frame-level socket the transport needs (a seam for the
// tests, which pair a local server with the recorded behaviour).
type codexSocket interface {
	Send(text string) error
	// Read returns the next text frame; an error ends the stream.
	Read(ctx context.Context) (string, error)
	Close(code int, reason string)
	// Open reports whether the socket can carry another request (pi-ai's
	// `readyState === 1`, or an unknown state treated as reusable).
	Open() bool
}

// codexDialer opens one Codex WebSocket connection.
type codexDialer func(ctx context.Context, url string, headers http.Header, timeout time.Duration) (codexSocket, error)

// codexWebSocketDial is the production dialer.
func codexWebSocketDial(ctx context.Context, url string, headers http.Header, timeout time.Duration) (codexSocket, error) {
	dialCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		dialCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	conn, _, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		return nil, &codexWebSocketError{kind: codexWSTransport, message: err.Error()}
	}
	conn.SetReadLimit(64 << 20)
	return &coderSocket{conn: conn}, nil
}

type coderSocket struct{ conn *websocket.Conn }

func (s *coderSocket) Send(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageText, []byte(text))
}

func (s *coderSocket) Read(ctx context.Context) (string, error) {
	_, data, err := s.conn.Read(ctx)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (s *coderSocket) Close(code int, reason string) {
	_ = s.conn.Close(websocket.StatusCode(code), reason)
}

func (s *coderSocket) Open() bool { return true }

// codexContinuation is one connection's cached continuation state.
type codexContinuation struct {
	lastRequestBody   *jsObject
	lastResponseID    string
	lastResponseItems []any
}

// codexWebSocketEntry is one cached (session, account) socket.
type codexWebSocketEntry struct {
	socket       codexSocket
	busy         bool
	createdAt    time.Time
	continuation *codexContinuation
	idleTimer    *time.Timer
}

var codexWebSocketState = struct {
	mu       sync.Mutex
	sessions map[string]map[string]*codexWebSocketEntry
	fallback map[string]bool
}{sessions: map[string]map[string]*codexWebSocketEntry{}, fallback: map[string]bool{}}

// codexWSFallbackActive is isWebSocketSseFallbackActive.
func codexWSFallbackActive(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	codexWebSocketState.mu.Lock()
	defer codexWebSocketState.mu.Unlock()
	return codexWebSocketState.fallback[sessionID]
}

// recordCodexWSFallback marks a session as SSE-only after a transport failure.
func recordCodexWSFallback(sessionID string) {
	if sessionID == "" {
		return
	}
	codexWebSocketState.mu.Lock()
	defer codexWebSocketState.mu.Unlock()
	codexWebSocketState.fallback[sessionID] = true
}

// resetCodexWebSocketState drops every cached socket and fallback mark. Tests
// call it between sessions; the plugin has none of pi-ai's debug surface.
func resetCodexWebSocketState() {
	codexWebSocketState.mu.Lock()
	entries := make([]*codexWebSocketEntry, 0)
	for sessionID, byAccount := range codexWebSocketState.sessions {
		for _, entry := range byAccount {
			entries = append(entries, entry)
		}
		delete(codexWebSocketState.sessions, sessionID)
	}
	codexWebSocketState.fallback = map[string]bool{}
	codexWebSocketState.mu.Unlock()
	for _, entry := range entries {
		entry.stopIdleTimer()
		entry.socket.Close(1000, "debug_close")
	}
}

func (e *codexWebSocketEntry) stopIdleTimer() {
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
}

// scheduleCodexWebSocketExpiry is scheduleSessionWebSocketExpiry.
func scheduleCodexWebSocketExpiry(sessionID, accountID string, entry *codexWebSocketEntry) {
	entry.stopIdleTimer()
	entry.idleTimer = time.AfterFunc(codexWebSocketCacheTTL, func() {
		codexWebSocketState.mu.Lock()
		if entry.busy {
			codexWebSocketState.mu.Unlock()
			return
		}
		byAccount := codexWebSocketState.sessions[sessionID]
		if byAccount != nil && byAccount[accountID] == entry {
			delete(byAccount, accountID)
			if len(byAccount) == 0 {
				delete(codexWebSocketState.sessions, sessionID)
			}
		}
		codexWebSocketState.mu.Unlock()
		entry.socket.Close(1000, "idle_timeout")
	})
}

// dropCodexWebSocket deletes a cached entry whose socket can no longer be used.
func dropCodexWebSocket(sessionID, accountID string, entry *codexWebSocketEntry) {
	codexWebSocketState.mu.Lock()
	if byAccount := codexWebSocketState.sessions[sessionID]; byAccount != nil && byAccount[accountID] == entry {
		delete(byAccount, accountID)
		if len(byAccount) == 0 {
			delete(codexWebSocketState.sessions, sessionID)
		}
	}
	codexWebSocketState.mu.Unlock()
	entry.stopIdleTimer()
}

// codexAcquireWebSocket is acquireWebSocket.
func codexAcquireWebSocket(ctx context.Context, dial codexDialer, url string, headers http.Header, sessionID, accountID string, timeout time.Duration) (codexSocket, *codexWebSocketEntry, bool, func(keep bool), error) {
	connect := func() (codexSocket, error) { return dial(ctx, url, headers, timeout) }
	if sessionID == "" {
		socket, err := connect()
		if err != nil {
			return nil, nil, false, func(bool) {}, err
		}
		return socket, nil, false, func(bool) { socket.Close(1000, "done") }, nil
	}
	codexWebSocketState.mu.Lock()
	cached := codexWebSocketState.sessions[sessionID][accountID]
	if cached != nil {
		cached.stopIdleTimer()
		if !cached.busy && time.Since(cached.createdAt) >= codexWebSocketMaxAge {
			codexWebSocketState.mu.Unlock()
			cached.socket.Close(1000, "connection_age_limit")
			dropCodexWebSocket(sessionID, accountID, cached)
		} else if !cached.busy && cached.socket.Open() {
			cached.busy = true
			codexWebSocketState.mu.Unlock()
			release := func(keep bool) {
				if !keep || !cached.socket.Open() {
					cached.socket.Close(1000, "done")
					dropCodexWebSocket(sessionID, accountID, cached)
					return
				}
				codexWebSocketState.mu.Lock()
				cached.busy = false
				codexWebSocketState.mu.Unlock()
				scheduleCodexWebSocketExpiry(sessionID, accountID, cached)
			}
			return cached.socket, cached, true, release, nil
		} else if cached.busy {
			codexWebSocketState.mu.Unlock()
			socket, err := connect()
			if err != nil {
				return nil, nil, false, func(bool) {}, err
			}
			return socket, nil, false, func(bool) { socket.Close(1000, "done") }, nil
		} else {
			codexWebSocketState.mu.Unlock()
			cached.socket.Close(1000, "done")
			dropCodexWebSocket(sessionID, accountID, cached)
		}
	} else {
		codexWebSocketState.mu.Unlock()
	}
	socket, err := connect()
	if err != nil {
		return nil, nil, false, func(bool) {}, err
	}
	entry := &codexWebSocketEntry{socket: socket, busy: true, createdAt: time.Now()}
	codexWebSocketState.mu.Lock()
	byAccount := codexWebSocketState.sessions[sessionID]
	if byAccount == nil {
		byAccount = map[string]*codexWebSocketEntry{}
		codexWebSocketState.sessions[sessionID] = byAccount
	}
	byAccount[accountID] = entry
	codexWebSocketState.mu.Unlock()
	release := func(keep bool) {
		if !keep || !entry.socket.Open() {
			entry.socket.Close(1000, "done")
			dropCodexWebSocket(sessionID, accountID, entry)
			return
		}
		codexWebSocketState.mu.Lock()
		entry.busy = false
		current := codexWebSocketState.sessions[sessionID]
		codexWebSocketState.mu.Unlock()
		if current != nil {
			scheduleCodexWebSocketExpiry(sessionID, accountID, entry)
		}
	}
	return socket, entry, false, release, nil
}

// codexWebSocketURL is resolveCodexWebSocketUrl.
func codexWebSocketURL(baseURL string) string {
	url := resolveCodexURL(baseURL)
	switch {
	case len(url) > 6 && url[:6] == "https:":
		return "wss:" + url[6:]
	case len(url) > 5 && url[:5] == "http:":
		return "ws:" + url[5:]
	}
	return url
}

// codexWebSocketRequestID is `codexSessionId || uuidv7()`.
func codexWebSocketRequestID(cacheSessionID string) string {
	if cacheSessionID != "" {
		return cacheSessionID
	}
	return uuidv7()
}

// codexEventError is extractCodexEventError.
func codexEventError(event *jsObject) (code, message string) {
	code, _ = strField(event, "code")
	message, _ = strField(event, "message")
	if nested := objField(event, "error"); nested != nil {
		if code == "" {
			code, _ = strField(nested, "code")
		}
		if message == "" {
			message, _ = strField(nested, "message")
		}
	}
	return code, message
}

// codexWebSocketSource adapts the socket's frames to the Responses event
// stream, applying mapCodexEvents' error and terminal handling.
func codexWebSocketSource(ctx context.Context, socket codexSocket, raw *string) responsesEventSource {
	return func(yield func(event any) bool) error {
		for {
			if ctx != nil && ctx.Err() != nil {
				return &codexWebSocketError{kind: codexWSTransport, message: "Request was aborted"}
			}
			text, err := socket.Read(ctx)
			if err != nil {
				if ctx != nil && ctx.Err() != nil {
					return &codexWebSocketError{kind: codexWSTransport, message: "Request was aborted"}
				}
				return &codexWebSocketError{kind: codexWSTransport, message: err.Error()}
			}
			parsed, parseErr := jsonParse(text)
			if parseErr != nil {
				return &codexWebSocketError{kind: codexWSProtocol, message: "Invalid Codex WebSocket JSON: " + parseErr.Error()}
			}
			event, ok := parsed.(*jsObject)
			if !ok {
				continue
			}
			kind, _ := strField(event, "type")
			switch kind {
			case "error":
				code, message := codexEventError(event)
				text := message
				if text == "" {
					text = code
				}
				if text == "" {
					text = jsStringify(event)
				}
				return &codexWebSocketError{kind: codexWSApi, code: code, message: "Codex error: " + text}
			case "response.failed":
				code, message := codexEventError(objField(event, "response"))
				if message == "" {
					message = "Codex response failed"
				}
				return &codexWebSocketError{kind: codexWSApi, code: code, message: message}
			case "response.completed", "response.done", "response.incomplete":
				yield(event)
				return nil
			}
			if !yield(event) {
				return nil
			}
		}
	}
}

// codexWebSocketHeaders is buildWebSocketHeaders.
func codexWebSocketHeaders(model *piModel, options responsesOptions, accountID, token, requestID string) *headerList {
	headers := newHeaderList().set("originator", "pi").mergeMap(model.Headers).merge(options.Headers).
		set("Authorization", "Bearer "+token).
		set("chatgpt-account-id", accountID)
	headers.remove("accept").remove("content-type").remove("OpenAI-Beta").remove("openai-beta")
	headers.set("OpenAI-Beta", codexWebSocketBeta).
		set("x-client-request-id", requestID).
		set("session-id", requestID)
	return headers
}

// requestBodyWithoutInput is requestBodyWithoutInput.
func requestBodyWithoutInput(body *jsObject) *jsObject {
	out := newJSObject()
	for _, key := range body.ordered() {
		switch key {
		case "input", "previous_response_id":
			continue
		}
		value, _ := body.get(key)
		out.set(key, value)
	}
	return out
}

// getCachedWebSocketInputDelta is getCachedWebSocketInputDelta; nil means the
// cached context cannot be reused for this request.
func getCachedWebSocketInputDelta(body *jsObject, continuation *codexContinuation) []any {
	if jsStringify(requestBodyWithoutInput(body)) != jsStringify(requestBodyWithoutInput(continuation.lastRequestBody)) {
		return nil
	}
	current, _ := arrField(body, "input")
	baseline, _ := arrField(continuation.lastRequestBody, "input")
	baseline = append(append([]any{}, baseline...), continuation.lastResponseItems...)
	if len(current) < len(baseline) {
		return nil
	}
	prefix := current[:len(baseline)]
	if jsStringify(prefix) != jsStringify(baseline) {
		return nil
	}
	return current[len(baseline):]
}

// buildCachedWebSocketRequestBody is buildCachedWebSocketRequestBody.
func buildCachedWebSocketRequestBody(entry *codexWebSocketEntry, body *jsObject) *jsObject {
	if entry == nil || entry.continuation == nil {
		return body
	}
	delta := getCachedWebSocketInputDelta(body, entry.continuation)
	if delta == nil || entry.continuation.lastResponseID == "" {
		entry.continuation = nil
		return body
	}
	out := newJSObject()
	for _, key := range body.ordered() {
		value, _ := body.get(key)
		out.set(key, value)
	}
	out.set("previous_response_id", entry.continuation.lastResponseID)
	out.set("input", delta)
	return out
}

// responseCreateFrame is `{type: "response.create", ...requestBody}`.
func responseCreateFrame(body *jsObject) string {
	frame := newJSObject().set("type", "response.create")
	for _, key := range body.ordered() {
		value, _ := body.get(key)
		frame.set(key, value)
	}
	return jsStringify(frame)
}

// codexWebSocketExchange runs one request over a (possibly reused) socket and
// feeds the frames through the Responses mapping. started reports whether the
// first event reached the caller (pi-ai's `onStart`).
func codexWebSocketExchange(
	dial codexDialer, model *piModel, body *jsObject, options responsesOptions,
	output *piMessage, push func(piEvent), stopped func() bool,
	accountID, token, cacheSessionID string, connectTimeout time.Duration,
) (started bool, err error) {
	headers := codexWebSocketHeaders(model, options, accountID, token, codexWebSocketRequestID(cacheSessionID))
	ctx := contextOrBackground(options.Signal)
	socket, entry, _, release, err := codexAcquireWebSocket(ctx, dial, codexWebSocketURL(model.BaseURL), headers.httpHeader(), cacheSessionID, accountID, connectTimeout)
	if err != nil {
		return false, err
	}
	keepConnection := true
	defer func() { release(keepConnection) }()
	useCachedContext := options.Transport == "websocket-cached" || options.Transport == "auto"
	requestBody := body
	if useCachedContext && entry != nil {
		requestBody = buildCachedWebSocketRequestBody(entry, body)
	}
	if err := socket.Send(responseCreateFrame(requestBody)); err != nil {
		return false, &codexWebSocketError{kind: codexWSTransport, message: err.Error()}
	}
	source := codexWebSocketSource(ctx, socket, nil)
	wrapped := func(yield func(event any) bool) error {
		return source(func(event any) bool {
			if !started {
				started = true
				push(piEvent{Type: "start"})
			}
			return yield(event)
		})
	}
	streamErr := processResponsesEvents(wrapped, output, push, stopped, options, func(err error) error { return err })
	if streamErr != nil {
		if entry != nil {
			entry.continuation = nil
		}
		keepConnection = false
		return started, streamErr
	}
	if options.Signal != nil && options.Signal.Err() != nil {
		keepConnection = false
	}
	if useCachedContext && entry != nil && output.ResponseID != nil {
		responseItems := codexContinuationItems(model, output)
		entry.continuation = &codexContinuation{
			lastRequestBody:   body,
			lastResponseID:    *output.ResponseID,
			lastResponseItems: responseItems,
		}
	}
	return started, nil
}

// codexContinuationItems is convertResponsesMessages(...).filter(item =>
// item.type !== "function_call_output" && item.type !== "custom_tool_call_output")
// over the assistant message that just finished.
func codexContinuationItems(model *piModel, output *piMessage) []any {
	input, _, err := renderResponsesTranscriptFor(model, normalizeContext(&piContext{Messages: []*piMessage{output}}), responsesCompatOf(model), nil, openAIToolCallProviders)
	if err != nil {
		return nil
	}
	out := make([]any, 0, len(input))
	for _, item := range input {
		kind, _ := strField(item, "type")
		if kind == "function_call_output" || kind == "custom_tool_call_output" {
			continue
		}
		out = append(out, item)
	}
	return out
}

// httpHeader renders the header list as handshake headers (a plain map: the
// WebSocket handshake has no ordering contract).
func (h *headerList) httpHeader() http.Header {
	header := http.Header{}
	h.apply(header)
	return header
}

// uuidv7 is utils/uuid.js uuidv7: a time-ordered UUID used as the request id
// when the caller has no session id.
func uuidv7() string {
	now := time.Now().UnixMilli()
	var b [16]byte
	b[0] = byte(now >> 40)
	b[1] = byte(now >> 32)
	b[2] = byte(now >> 24)
	b[3] = byte(now >> 16)
	b[4] = byte(now >> 8)
	b[5] = byte(now)
	_, _ = rand.Read(b[6:])
	b[6] = 0x70 | (b[6] & 0x0f)
	b[8] = 0x80 | (b[8] & 0x3f)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// codexWebSocketTurn runs the WebSocket half of the Codex stream: it retries the
// two recoverable failures pi-ai retries, and otherwise either finishes the
// turn (handled = true) or reports that the caller must fall back to SSE
// (handled = false, after retiring this session's socket).
func codexWebSocketTurn(
	dial codexDialer, model *piModel, body *jsObject, options responsesOptions,
	output *piMessage, push func(piEvent), stopped func() bool,
	accountID, token, cacheSessionID string,
) (handled bool) {
	fail := func(err error) {
		output.StopReason = "error"
		if aborted(options.Signal) {
			output.StopReason = "aborted"
		}
		message := err.Error()
		output.ErrorMessage = &message
		push(piEvent{Type: "error", Message: output})
	}
	retriedConnectionLimit := false
	retriedMissingContinuation := false
	for {
		started, err := codexWebSocketExchange(dial, model, body, options, output, push, stopped, accountID, token, cacheSessionID, codexWebSocketDefaultConnectTimeout)
		if err == nil {
			if aborted(options.Signal) {
				fail(&piError{message: "Request was aborted"})
				return true
			}
			if err := assertCodexOutput(output); err != nil {
				fail(err)
				return true
			}
			push(piEvent{Type: "done", Message: output})
			return true
		}
		if aborted(options.Signal) {
			fail(err)
			return true
		}
		connectionLimitBeforeStart := !started && codexWSCode(err) == codexWebSocketConnectionLimitReachedCode
		if codexWSCode(err) == codexPreviousResponseNotFoundCode && !retriedMissingContinuation {
			retriedMissingContinuation = true
			continue
		}
		if connectionLimitBeforeStart && !retriedConnectionLimit {
			retriedConnectionLimit = true
			continue
		}
		if isCodexWSNonTransportError(err) && !connectionLimitBeforeStart {
			fail(err)
			return true
		}
		// Transport failure: this session keeps to SSE from here on.
		recordCodexWSFallback(cacheSessionID)
		if started {
			fail(err)
			return true
		}
		return false
	}
}

// assertCodexOutput is assertSuccessfulOutput: a finished WebSocket stream must
// carry a real stop reason.
func assertCodexOutput(output *piMessage) error {
	switch output.StopReason {
	case "pending":
		return &piError{message: "Codex stream ended without a stop reason"}
	case "error", "aborted":
		message := "An unknown error occurred"
		if output.ErrorMessage != nil && *output.ErrorMessage != "" {
			message = *output.ErrorMessage
		}
		return &piError{message: message}
	}
	return nil
}
