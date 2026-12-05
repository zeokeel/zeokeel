// Port of DSH packages/test-support/llm-mock-server/src/index.ts.
//
// Scriptable Messages HTTP/SSE server for transport, protocol, and
// semantic-empty LLM recovery tests. Each accepted Messages request consumes
// one behavior; the server never retries or interprets harness policy.

package llmmockserver

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Behaviors are the request-scoped behaviors accepted by Start.
//
// DSH lists them as a frozen array; the order is documentation order and is
// not otherwise significant.
var Behaviors = []string{
	"connection_reset",
	"stream_disconnect",
	"empty",
	"empty_body",
	"stream_eof",
	"partial_eof",
	"partial_disconnect",
	"stall",
	"malformed_json",
	"malformed_event",
	"wrong_content_type",
	"rate_limit",
	"server_error",
	"service_unavailable",
	"auth_error",
	"invalid_request",
	"context_overflow",
	"quota_exceeded",
	"success",
	"reasoning_success",
	"tool_call_success",
	"max_tokens",
	"slow_success",
	"random",
}

// BehaviorRandom selects a concrete behavior per request from weighted
// seeded randomness.
const BehaviorRandom = "random"

// MaxTimerDelayMS is the largest millisecond delay DSH accepts without
// truncation (Node's timer range).
const MaxTimerDelayMS = 2_147_483_647

// RandomWeight is one concrete behavior's relative non-negative weight.
type RandomWeight struct {
	Behavior string
	Weight   float64
}

// RandomWeights are ordered relative weights for random behavior selection.
//
// Deviation: DSH accepts a plain object and relies on JavaScript's property
// insertion order to make a seed reproducible. Go maps have no order, so the
// ordered form is the API; DefaultRandomWeights carries DSH's order.
type RandomWeights []RandomWeight

// DefaultRandomWeights is DSH's success-heavy stress profile for `random`.
// Weights are configurable test pressure, not a claim about production
// incident frequency.
func DefaultRandomWeights() RandomWeights {
	return RandomWeights{
		{"success", 48},
		{"slow_success", 10},
		{"max_tokens", 2},
		{"connection_reset", 5},
		{"stream_disconnect", 5},
		{"partial_disconnect", 10},
		{"empty", 5},
		{"stall", 2},
		{"rate_limit", 5},
		{"server_error", 4},
		{"service_unavailable", 2},
		{"partial_eof", 1},
		{"malformed_json", 1},
	}
}

// RequestOutcome is how one accepted request ended at the mock boundary.
type RequestOutcome = string

// Request outcomes.
const (
	OutcomeCompleted    RequestOutcome = "completed"
	OutcomeReset        RequestOutcome = "reset"
	OutcomeStalled      RequestOutcome = "stalled"
	OutcomeClientClosed RequestOutcome = "client_closed"
	OutcomeServerError  RequestOutcome = "server_error"
)

// ServerEvent is the immutable telemetry emitted when a request starts or
// reaches an outcome. Its JSON form is the CLI's JSONL record (DSH
// `MockLlmServerEvent`).
type ServerEvent struct {
	Type           string
	Attempt        int
	ScriptBehavior string
	Behavior       string
	Path           string
	Outcome        string
	ChunksSent     int
}

// MarshalJSON emits DSH's exact telemetry shape: `request` events carry the
// path, `result` events carry the outcome and chunk count (including a zero
// count).
func (e ServerEvent) MarshalJSON() ([]byte, error) {
	if e.Type == "result" {
		return json.Marshal(struct {
			Type           string `json:"type"`
			Attempt        int    `json:"attempt"`
			ScriptBehavior string `json:"scriptBehavior"`
			Behavior       string `json:"behavior"`
			Outcome        string `json:"outcome"`
			ChunksSent     int    `json:"chunksSent"`
		}{e.Type, e.Attempt, e.ScriptBehavior, e.Behavior, e.Outcome, e.ChunksSent})
	}
	return json.Marshal(struct {
		Type           string `json:"type"`
		Attempt        int    `json:"attempt"`
		ScriptBehavior string `json:"scriptBehavior"`
		Behavior       string `json:"behavior"`
		Path           string `json:"path"`
	}{e.Type, e.Attempt, e.ScriptBehavior, e.Behavior, e.Path})
}

// RequestRecord is a captured wire request and its final server-side
// outcome.
type RequestRecord struct {
	// Attempt is the one-based accepted Messages request number.
	Attempt int
	// ScriptBehavior is the script entry consumed before random resolution.
	ScriptBehavior string
	// Behavior is the concrete behavior selected for this request.
	Behavior string
	// Path is the original request path, including a `/v1` prefix when the
	// client supplied one.
	Path string
	// Headers are the detached request headers (Go's canonical form).
	Headers http.Header
	// Body is the parsed JSON request body (nil when absent).
	Body any
	// HasBody distinguishes an absent body from a JSON null body.
	HasBody bool
	// ChunksSent is the number of SSE `data:` events written before the
	// outcome.
	ChunksSent int
	// Outcome is the final server-side outcome; empty while a stalled request
	// remains open.
	Outcome RequestOutcome
}

// Options configure one mock server instance.
type Options struct {
	// Host is the listen address; "" uses the loopback host.
	Host string
	// Port is the TCP port; zero requests an OS-assigned port.
	Port int
	// APIKey is the optional exact `x-api-key` token; "" accepts any token.
	APIKey string
	// Sequence are the ordered request behaviors; exhaustion fails loud
	// unless RepeatLast is set.
	Sequence []string
	// RepeatLast reuses the final behavior after the sequence is consumed.
	RepeatLast bool
	// RandomSeed is the optional deterministic unsigned 32-bit seed; nil
	// generates and exposes one.
	RandomSeed *uint32
	// RandomWeights are the ordered relative weights used whenever a script
	// entry is `random` (nil uses DefaultRandomWeights).
	RandomWeights RandomWeights
	// SuccessText is the complete text returned by success-shaped behaviors.
	SuccessText string
	// PartialText is the text emitted before partial EOF/reset behaviors
	// terminate.
	PartialText string
	// ReasoningText is the reasoning text emitted by `reasoning_success`.
	ReasoningText string
	// ChunkSize is the Unicode code-point count per text or reasoning delta;
	// 0 uses DSH's default of 8.
	ChunkSize int
	// ChunkDelayMs is the inter-chunk delay for `slow_success`, in
	// milliseconds; 0 means DSH's default of 25 unless ChunkDelaySet.
	ChunkDelayMs int
	// ChunkDelaySet selects an explicit zero inter-chunk delay.
	ChunkDelaySet bool
	// DisconnectDelayMs is the delay before a forced disconnect; 0 means
	// DSH's default of 10 unless DisconnectDelaySet.
	DisconnectDelayMs int
	// DisconnectDelaySet selects an explicit zero disconnect delay.
	DisconnectDelaySet bool
	// RetryAfterMs is the provider retry delay; the wire `Retry-After` value
	// rounds up to whole seconds. 0 means DSH's default of 1000.
	RetryAfterMs int
	// RetryAfterSet selects an explicit zero retry delay (rejected by DSH
	// validation, which requires a positive value).
	RetryAfterSet bool
	// RequestID is the optional provider request id returned on HTTP
	// failures.
	RequestID string
	// ToolName is the tool name emitted by `tool_call_success`.
	ToolName string
	// ToolArguments are the raw JSON arguments emitted by
	// `tool_call_success`.
	ToolArguments string
	// OnEvent is the optional telemetry observer; observer failures never
	// affect wire behavior.
	OnEvent func(ServerEvent)
}

// Server is a running mock server and its captured request state.
type Server struct {
	// BaseURL is the URL without `/v1`; the endpoint is `/v1/messages`.
	BaseURL string
	// Port is the actual bound port, including an OS-assigned value.
	Port int
	// RandomSeed is the seed used for random behavior selection.
	RandomSeed uint32

	options *resolvedOptions
	random  func() float64

	mu      sync.Mutex
	records []*recordState
	cursor  int
	closeCh chan struct{}

	listener net.Listener
	http     *http.Server
	conns    map[net.Conn]struct{}
	connMu   sync.Mutex
	closeOne sync.Once
}

// recordState is one live record plus the mutex guarding the fields the
// handler keeps mutating (chunk count and outcome) after publication.
type recordState struct {
	RequestRecord
	mu sync.Mutex
}

// Requests returns the live request records in arrival order (a snapshot).
func (s *Server) Requests() []RequestRecord {
	s.mu.Lock()
	records := append([]*recordState{}, s.records...)
	s.mu.Unlock()
	out := make([]RequestRecord, 0, len(records))
	for _, record := range records {
		record.mu.Lock()
		out = append(out, record.RequestRecord)
		record.mu.Unlock()
	}
	return out
}

// Close stops accepting requests and force-closes stalled or streaming
// connections; it is idempotent.
func (s *Server) Close() error {
	s.closeOne.Do(func() {
		s.mu.Lock()
		close(s.closeCh)
		s.mu.Unlock()
		if s.http != nil {
			_ = s.http.Close()
		}
		s.connMu.Lock()
		for conn := range s.conns {
			destroyConn(conn)
		}
		s.conns = map[net.Conn]struct{}{}
		s.connMu.Unlock()
	})
	return nil
}

// resolvedOptions are validated options with DSH's defaults applied.
type resolvedOptions struct {
	host              string
	port              int
	apiKey            string
	hasAPIKey         bool
	sequence          []string
	lastBehavior      string
	repeatLast        bool
	randomSeed        uint32
	randomWeights     RandomWeights
	successText       string
	partialText       string
	reasoningText     string
	chunkSize         int
	chunkDelayMs      int
	disconnectDelayMs int
	retryAfterMs      int
	requestID         string
	hasRequestID      bool
	toolName          string
	toolArguments     string
	onEvent           func(ServerEvent)
}

// Behavior defaults, matching DSH's constants.
const (
	defaultSuccessText   = "mock response recovered"
	defaultPartialText   = "discarded partial response"
	defaultReasoningText = "mock reasoning"
	defaultToolName      = "mock_tool"
	defaultToolArguments = `{"value":"mock"}`
)

// boundedInteger enforces DSH's integer range check.
func boundedInteger(name string, value, min, max int) (int, error) {
	if value < min || value > max {
		return 0, fmt.Errorf("llm-mock-server: %s must be an integer between %d and %d", name, min, max)
	}
	return value, nil
}

// behaviorSet is the set of known behaviors.
func behaviorSet() map[string]bool {
	set := make(map[string]bool, len(Behaviors))
	for _, behavior := range Behaviors {
		set[behavior] = true
	}
	return set
}

// resolveOptions applies DSH's defaults and validation.
func resolveOptions(options Options) (*resolvedOptions, error) {
	resolved := &resolvedOptions{
		host:              options.Host,
		apiKey:            options.APIKey,
		hasAPIKey:         options.APIKey != "",
		sequence:          append([]string{}, options.Sequence...),
		repeatLast:        options.RepeatLast,
		successText:       options.SuccessText,
		partialText:       options.PartialText,
		reasoningText:     options.ReasoningText,
		requestID:         options.RequestID,
		hasRequestID:      options.RequestID != "",
		toolName:          options.ToolName,
		toolArguments:     options.ToolArguments,
		randomWeights:     options.RandomWeights,
		chunkSize:         options.ChunkSize,
		chunkDelayMs:      options.ChunkDelayMs,
		disconnectDelayMs: options.DisconnectDelayMs,
		retryAfterMs:      options.RetryAfterMs,
		onEvent:           options.OnEvent,
	}
	if resolved.host == "" {
		resolved.host = "127.0.0.1"
	}
	var err error
	if resolved.port, err = boundedInteger("port", options.Port, 0, 65_535); err != nil {
		return nil, err
	}
	if resolved.chunkSize == 0 {
		resolved.chunkSize = 8
	}
	if resolved.chunkSize, err = boundedInteger("chunkSize", resolved.chunkSize, 1, math.MaxInt); err != nil {
		return nil, err
	}
	if !options.ChunkDelaySet && resolved.chunkDelayMs == 0 {
		resolved.chunkDelayMs = 25
	}
	if resolved.chunkDelayMs, err = boundedInteger("chunkDelayMs", resolved.chunkDelayMs, 0, MaxTimerDelayMS); err != nil {
		return nil, err
	}
	if !options.DisconnectDelaySet && resolved.disconnectDelayMs == 0 {
		resolved.disconnectDelayMs = 10
	}
	if resolved.disconnectDelayMs, err = boundedInteger("disconnectDelayMs", resolved.disconnectDelayMs, 0, MaxTimerDelayMS); err != nil {
		return nil, err
	}
	if !options.RetryAfterSet && resolved.retryAfterMs == 0 {
		resolved.retryAfterMs = 1000
	}
	if resolved.retryAfterMs, err = boundedInteger("retryAfterMs", resolved.retryAfterMs, 1, MaxTimerDelayMS); err != nil {
		return nil, err
	}
	if options.RandomSeed != nil {
		resolved.randomSeed = *options.RandomSeed
	} else {
		var seed [4]byte
		if _, err := rand.Read(seed[:]); err != nil {
			return nil, err
		}
		resolved.randomSeed = binary.LittleEndian.Uint32(seed[:])
	}
	if resolved.successText == "" {
		resolved.successText = defaultSuccessText
	}
	if resolved.partialText == "" {
		resolved.partialText = defaultPartialText
	}
	if resolved.reasoningText == "" {
		resolved.reasoningText = defaultReasoningText
	}
	if resolved.toolName == "" {
		resolved.toolName = defaultToolName
	}
	if resolved.toolArguments == "" {
		resolved.toolArguments = defaultToolArguments
	}
	if len(resolved.sequence) == 0 {
		return nil, errors.New("llm-mock-server: sequence must not be empty")
	}
	resolved.lastBehavior = resolved.sequence[len(resolved.sequence)-1]
	known := behaviorSet()
	for _, behavior := range resolved.sequence {
		if !known[behavior] {
			return nil, fmt.Errorf("llm-mock-server: unknown behavior %q", behavior)
		}
	}
	if resolved.hasAPIKey && resolved.apiKey == "" {
		return nil, errors.New("llm-mock-server: apiKey must not be empty")
	}
	var ok bool
	if resolved.toolArguments, ok = validJSON(resolved.toolArguments); !ok {
		return nil, errors.New("llm-mock-server: toolArguments must be valid JSON")
	}
	if resolved.randomWeights == nil {
		resolved.randomWeights = DefaultRandomWeights()
	}
	var weights RandomWeights
	for _, entry := range resolved.randomWeights {
		if entry.Behavior == BehaviorRandom || !known[entry.Behavior] {
			return nil, fmt.Errorf("llm-mock-server: randomWeights contains unknown concrete behavior %q", entry.Behavior)
		}
		if math.IsNaN(entry.Weight) || math.IsInf(entry.Weight, 0) || entry.Weight < 0 {
			return nil, fmt.Errorf("llm-mock-server: random weight for %s must be a non-negative finite number", entry.Behavior)
		}
		if entry.Weight > 0 {
			weights = append(weights, entry)
		}
	}
	if len(weights) == 0 {
		return nil, errors.New("llm-mock-server: randomWeights must contain at least one positive weight")
	}
	resolved.randomWeights = weights
	return resolved, nil
}

// validJSON reports whether value parses as JSON and returns it unchanged.
func validJSON(value string) (string, bool) {
	var parsed any
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return "", false
	}
	return value, true
}

// emit publishes one telemetry event; a broken observer cannot change
// provider wire behavior.
func (r *resolvedOptions) emit(event ServerEvent) {
	if r.onEvent == nil {
		return
	}
	defer func() { _ = recover() }()
	r.onEvent(event)
}

// readJSONBody reads and parses the request body, preserving UTF-8 code
// points split across transport chunks.
func readJSONBody(body io.Reader) (any, bool, error) {
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, false, err
	}
	if len(raw) == 0 {
		return nil, false, nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, false, err
	}
	return parsed, true, nil
}

// splitText splits text into chunks of size Unicode code points.
func splitText(text string, size int) []string {
	points := []rune(text)
	chunks := make([]string, 0, (len(points)+size-1)/size)
	for index := 0; index < len(points); index += size {
		end := index + size
		if end > len(points) {
			end = len(points)
		}
		chunks = append(chunks, string(points[index:end]))
	}
	return chunks
}

// sseEvent is one provider SSE payload with an ordered field set.
type sseEvent struct {
	name    string
	payload any
	raw     bool
}

// writeSSE writes one `event:`/`data:` pair (or a bare data line for a raw
// string payload) and counts it.
func writeSSE(record *recordState, response io.Writer, event sseEvent) {
	if event.raw {
		text, _ := event.payload.(string)
		if _, err := fmt.Fprintf(response, "data: %s\n\n", text); err == nil {
			record.mu.Lock()
			record.ChunksSent++
			record.mu.Unlock()
		}
		return
	}
	encoded, err := json.Marshal(event.payload)
	if err != nil {
		return
	}
	if _, err := fmt.Fprintf(response, "event: %s\ndata: %s\n\n", event.name, encoded); err == nil {
		record.mu.Lock()
		record.ChunksSent++
		record.mu.Unlock()
	}
}

// ordered JSON payload shapes (field order is the wire bytes DSH emits).

type messageStartMessage struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Role    string         `json:"role"`
	Model   string         `json:"model"`
	Content []any          `json:"content"`
	Usage   usageInputOnly `json:"usage"`
}

type usageInputOnly struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type messageStart struct {
	Type    string              `json:"type"`
	Message messageStartMessage `json:"message"`
}

type textBlockStart struct {
	Type         string      `json:"type"`
	Index        int         `json:"index"`
	ContentBlock textContent `json:"content_block"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type thinkingBlockStart struct {
	Type         string          `json:"type"`
	Index        int             `json:"index"`
	ContentBlock thinkingContent `json:"content_block"`
}

type thinkingContent struct {
	Type     string `json:"type"`
	Thinking string `json:"thinking"`
}

type toolUseBlockStart struct {
	Type         string             `json:"type"`
	Index        int                `json:"index"`
	ContentBlock toolUseContentBody `json:"content_block"`
}

type toolUseContentBody struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// textDelta and inputJSONDelta are the two delta body shapes.
type textDeltaBody struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type thinkingDeltaBody struct {
	Type     string `json:"type"`
	Thinking string `json:"thinking"`
}

type inputJSONDeltaBody struct {
	Type        string `json:"type"`
	PartialJSON string `json:"partial_json"`
}

type blockDeltaEnvelope struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Delta any    `json:"delta"`
}

type blockStop struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
}

type terminalDelta struct {
	Type  string          `json:"type"`
	Delta stopReasonBody  `json:"delta"`
	Usage outputUsageBody `json:"usage"`
}

type stopReasonBody struct {
	StopReason   string  `json:"stop_reason"`
	StopSequence *string `json:"stop_sequence"`
}

type outputUsageBody struct {
	OutputTokens int `json:"output_tokens"`
}

type messageStop struct {
	Type string `json:"type"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

// terminalChunk builds the `message_delta` event.
func terminalChunk(reason string, outputTokens int) sseEvent {
	return sseEvent{name: "message_delta", payload: terminalDelta{
		Type:  "message_delta",
		Delta: stopReasonBody{StopReason: reason, StopSequence: nil},
		Usage: outputUsageBody{OutputTokens: outputTokens},
	}}
}

// doneEvent builds the `message_stop` event.
func doneEvent() sseEvent {
	return sseEvent{name: "message_stop", payload: messageStop{Type: "message_stop"}}
}

// startMessageEvent builds the `message_start` event.
func startMessageEvent() sseEvent {
	return sseEvent{name: "message_start", payload: messageStart{
		Type: "message_start",
		Message: messageStartMessage{
			ID: "mock-message", Type: "message", Role: "assistant", Model: "mock-model",
			Content: []any{}, Usage: usageInputOnly{InputTokens: 3, OutputTokens: 0},
		},
	}}
}

// startTextEvent builds one text `content_block_start` event.
func startTextEvent(index int) sseEvent {
	return sseEvent{name: "content_block_start", payload: textBlockStart{
		Type: "content_block_start", Index: index, ContentBlock: textContent{Type: "text", Text: ""},
	}}
}

// sseWriter is the per-request writer with its cancellation state.
type sseWriter struct {
	record   *recordState
	response http.ResponseWriter
	flusher  http.Flusher
	signal   <-chan struct{}
	closed   func() bool
	server   *Server
	request  *http.Request
}

// pause waits before the next chunk; it returns false when the response
// closed or the server shut down.
func (w *sseWriter) pause(milliseconds int) bool {
	if milliseconds == 0 {
		return !w.closed()
	}
	timer := time.NewTimer(time.Duration(milliseconds) * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return true
		case <-w.request.Context().Done():
			return false
		case <-w.signal:
			return false
		}
	}
}

// streamText writes the text deltas of text and returns false when the
// client closed mid-stream.
func (w *sseWriter) streamText(text string, delayMs, index int) bool {
	for _, chunk := range splitText(text, w.chunkSize()) {
		writeSSE(w.record, w.response, sseEvent{name: "content_block_delta", payload: blockDeltaEnvelope{
			Type: "content_block_delta", Index: index,
			Delta: textDeltaBody{Type: "text_delta", Text: chunk},
		}})
		w.flush()
		if !w.pause(delayMs) {
			return false
		}
	}
	return true
}

// chunkSize is the configured chunk size for this server.
func (w *sseWriter) chunkSize() int { return w.server.options.chunkSize }

// flush pushes buffered bytes to the client.
func (w *sseWriter) flush() {
	if w.flusher != nil {
		w.flusher.Flush()
	}
}

// open writes the SSE response headers.
func (w *sseWriter) open(contentType string) {
	w.response.Header().Set("content-type", contentType)
	w.response.Header().Set("cache-control", "no-cache")
	w.response.Header().Set("connection", "keep-alive")
	w.response.WriteHeader(http.StatusOK)
	w.flush()
}

// completeText writes a text block, terminal chunk, and message stop.
func (w *sseWriter) completeText(reason string, delayMs, index int) {
	writeSSE(w.record, w.response, startTextEvent(index))
	w.flush()
	if !w.streamText(w.server.options.successText, delayMs, index) {
		w.finish(OutcomeClientClosed)
		return
	}
	writeSSE(w.record, w.response, sseEvent{name: "content_block_stop", payload: blockStop{Type: "content_block_stop", Index: index}})
	writeSSE(w.record, w.response, terminalChunk(reason, len([]rune(w.server.options.successText))))
	writeSSE(w.record, w.response, doneEvent())
	w.flush()
	w.finish(OutcomeCompleted)
}

// disconnect waits the configured delay and resets the socket.
func (w *sseWriter) disconnect() {
	if !w.pause(w.server.options.disconnectDelayMs) {
		w.finish(OutcomeClientClosed)
		return
	}
	w.finish(OutcomeReset)
	w.destroy(false)
}

// destroy closes the underlying connection. abrupt resets it (Node's
// `socket.destroy()` before any HTTP bytes); a graceful close after flushed
// headers lets the client observe the headers and then a truncated body, as
// DSH's post-header disconnects do.
func (w *sseWriter) destroy(abrupt bool) {
	hijacker, ok := w.response.(http.Hijacker)
	if !ok {
		return
	}
	conn, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	_ = buffered.Flush()
	if abrupt {
		destroyConn(conn)
		return
	}
	_ = conn.Close()
}

// finish records the first outcome and emits its telemetry.
func (w *sseWriter) finish(outcome RequestOutcome) {
	w.server.finish(w.record, outcome)
}

// finish records one outcome once and emits the `result` event.
func (s *Server) finish(record *recordState, outcome RequestOutcome) {
	record.mu.Lock()
	if record.Outcome != "" {
		record.mu.Unlock()
		return
	}
	record.Outcome = outcome
	chunks := record.ChunksSent
	record.mu.Unlock()
	s.options.emit(ServerEvent{
		Type: "result", Attempt: record.Attempt, ScriptBehavior: record.ScriptBehavior,
		Behavior: record.Behavior, Outcome: outcome, ChunksSent: chunks,
	})
}

// httpError writes a structured provider error.
func (s *Server) httpError(w *sseWriter, status int, message, code string, errorType string) {
	headers := w.response.Header()
	headers.Set("content-type", "application/json")
	if w.record.Behavior == "rate_limit" {
		headers.Set("retry-after", strconv.Itoa(int(math.Ceil(float64(s.options.retryAfterMs)/1000))))
	}
	if s.options.hasRequestID {
		headers.Set("x-request-id", s.options.requestID)
	}
	w.response.WriteHeader(status)
	encoded, _ := json.Marshal(errorEnvelope{Error: errorBody{Message: message, Type: errorType, Code: code}})
	_, _ = w.response.Write(encoded)
	w.flush()
	s.finish(w.record, OutcomeCompleted)
}

// toolCallEvents builds the `tool_use` block events.
func (s *Server) toolCallEvents() []sseEvent {
	arguments := s.options.toolArguments
	midpoint := len(arguments) / 2
	if midpoint < 1 {
		midpoint = 1
	}
	if midpoint > len(arguments) {
		midpoint = len(arguments)
	}
	parts := []string{arguments[:midpoint], arguments[midpoint:]}
	events := []sseEvent{{name: "content_block_start", payload: toolUseBlockStart{
		Type: "content_block_start", Index: 0,
		ContentBlock: toolUseContentBody{Type: "tool_use", ID: "mock-call-1", Name: s.options.toolName, Input: json.RawMessage("{}")},
	}}}
	for _, partial := range parts {
		events = append(events, sseEvent{name: "content_block_delta", payload: blockDeltaEnvelope{
			Type: "content_block_delta", Index: 0,
			Delta: inputJSONDeltaBody{Type: "input_json_delta", PartialJSON: partial},
		}})
	}
	return append(events, sseEvent{name: "content_block_stop", payload: blockStop{Type: "content_block_stop", Index: 0}})
}

// runBehavior executes one selected behavior.
func (s *Server) runBehavior(w *sseWriter) {
	switch w.record.Behavior {
	case "script_exhausted":
		s.httpError(w, http.StatusInternalServerError, "mock script exhausted", "MOCK_SCRIPT_EXHAUSTED", "mock_error")
	case "connection_reset":
		s.finish(w.record, OutcomeReset)
		w.destroy(true)
	case "stream_disconnect":
		w.open("text/event-stream; charset=utf-8")
		w.disconnect()
	case "empty":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		writeSSE(w.record, w.response, terminalChunk("end_turn", 0))
		writeSSE(w.record, w.response, doneEvent())
		w.flush()
		s.finish(w.record, OutcomeCompleted)
	case "empty_body":
		w.open("text/event-stream; charset=utf-8")
		s.finish(w.record, OutcomeCompleted)
	case "stream_eof":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		w.flush()
		s.finish(w.record, OutcomeCompleted)
	case "partial_eof":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		writeSSE(w.record, w.response, startTextEvent(0))
		w.streamText(s.options.partialText, 0, 0)
		s.finish(w.record, OutcomeCompleted)
	case "partial_disconnect":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		writeSSE(w.record, w.response, startTextEvent(0))
		if !w.streamText(s.options.partialText, s.options.chunkDelayMs, 0) {
			w.finish(OutcomeClientClosed)
			return
		}
		w.disconnect()
	case "stall":
		w.open("text/event-stream; charset=utf-8")
		s.finish(w.record, OutcomeStalled)
		// Hold the stream until the client aborts or the server closes.
		select {
		case <-w.request.Context().Done():
			// DSH keeps the `stalled` outcome; the close handler only fills an
			// outcome that is still undefined.
		case <-w.signal:
		}
	case "malformed_json":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, sseEvent{payload: "{not-json", raw: true})
		writeSSE(w.record, w.response, doneEvent())
		w.flush()
		s.finish(w.record, OutcomeCompleted)
	case "malformed_event":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, sseEvent{name: "content_block_start", payload: rawObject(
			`{"type":"content_block_start","index":0,"content_block":null}`)})
		writeSSE(w.record, w.response, doneEvent())
		w.flush()
		s.finish(w.record, OutcomeCompleted)
	case "wrong_content_type":
		w.open("application/json")
		writeSSE(w.record, w.response, startMessageEvent())
		w.completeText("end_turn", 0, 0)
	case "rate_limit":
		s.httpError(w, http.StatusTooManyRequests, "mock rate limit", "rate_limit", "mock_error")
	case "server_error":
		s.httpError(w, http.StatusInternalServerError, "mock server error", "server_error", "mock_error")
	case "service_unavailable":
		s.httpError(w, http.StatusServiceUnavailable, "mock service unavailable", "service_unavailable", "mock_error")
	case "auth_error":
		s.httpError(w, http.StatusUnauthorized, "mock authentication failed", "invalid_api_key", "mock_error")
	case "invalid_request":
		s.httpError(w, http.StatusBadRequest, "mock invalid request", "invalid_request", "mock_error")
	case "context_overflow":
		s.httpError(w, http.StatusBadRequest, "mock input exceeds the model context window",
			"context_length_exceeded", "invalid_request_error")
	case "quota_exceeded":
		s.httpError(w, http.StatusTooManyRequests, "mock insufficient quota", "insufficient_quota", "mock_error")
	case "success":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		w.completeText("end_turn", 0, 0)
	case "reasoning_success":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		writeSSE(w.record, w.response, sseEvent{name: "content_block_start", payload: thinkingBlockStart{
			Type: "content_block_start", Index: 0, ContentBlock: thinkingContent{Type: "thinking", Thinking: ""},
		}})
		for _, chunk := range splitText(s.options.reasoningText, s.options.chunkSize) {
			writeSSE(w.record, w.response, sseEvent{name: "content_block_delta", payload: blockDeltaEnvelope{
				Type: "content_block_delta", Index: 0,
				Delta: thinkingDeltaBody{Type: "thinking_delta", Thinking: chunk},
			}})
		}
		writeSSE(w.record, w.response, sseEvent{name: "content_block_stop", payload: blockStop{Type: "content_block_stop", Index: 0}})
		w.completeText("end_turn", 0, 1)
	case "tool_call_success":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		for _, event := range s.toolCallEvents() {
			writeSSE(w.record, w.response, event)
		}
		writeSSE(w.record, w.response, terminalChunk("tool_use", 2))
		writeSSE(w.record, w.response, doneEvent())
		w.flush()
		s.finish(w.record, OutcomeCompleted)
	case "max_tokens":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		w.completeText("max_tokens", 0, 0)
	case "slow_success":
		w.open("text/event-stream; charset=utf-8")
		writeSSE(w.record, w.response, startMessageEvent())
		w.completeText("end_turn", s.options.chunkDelayMs, 0)
	}
}

// rawObject is a pre-encoded JSON payload that must be written verbatim.
type rawObject string

// MarshalJSON writes the object bytes.
func (r rawObject) MarshalJSON() ([]byte, error) { return []byte(r), nil }

// seededRandom is DSH's 32-bit mixing PRNG, bit-for-bit (see the package
// comment in PARITY.md).
func seededRandom(seed uint32) func() float64 {
	state := seed
	mix := func(value uint32) uint32 {
		state = value
		mixed := state
		mixed = (mixed ^ (mixed >> 15)) * (mixed | 1)
		mixed ^= mixed + (mixed^(mixed>>7))*(mixed|61)
		return mixed
	}
	return func() float64 {
		next := mix(state + 0x6d2b79f5)
		return float64(next^(next>>14)) / float64(uint64(1)<<32)
	}
}

// chooseRandomBehavior draws one concrete behavior.
func chooseRandomBehavior(weights RandomWeights, random func() float64) string {
	total := 0.0
	for _, entry := range weights {
		total += entry.Weight
	}
	draw := random() * total
	for _, entry := range weights {
		if draw < entry.Weight {
			return entry.Behavior
		}
		draw -= entry.Weight
	}
	// Floating-point subtraction can only leave a rounding residue at the
	// upper boundary.
	return weights[len(weights)-1].Behavior
}

// selectBehavior consumes one script entry and resolves `random`.
func (s *Server) selectBehavior() (scriptBehavior, behavior string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var selected string
	if s.cursor < len(s.options.sequence) {
		selected = s.options.sequence[s.cursor]
	} else if s.options.repeatLast {
		selected = s.options.lastBehavior
	} else {
		selected = "script_exhausted"
	}
	s.cursor++
	behavior = selected
	if selected == BehaviorRandom {
		behavior = chooseRandomBehavior(s.options.randomWeights, s.random)
	}
	return selected, behavior
}

// Start starts a local Messages server that consumes one configured behavior
// per accepted request. Only a `POST` whose path ends in `/v1/messages`
// consumes the script; invalid routes, methods, API keys, and JSON receive
// ordinary 4xx responses. Closing the server terminates stalled connections.
func Start(options Options) (*Server, error) {
	resolved, err := resolveOptions(options)
	if err != nil {
		return nil, err
	}
	server := &Server{
		RandomSeed: resolved.randomSeed,
		closeCh:    make(chan struct{}),
		conns:      map[net.Conn]struct{}{},
		options:    resolved,
		random:     seededRandom(resolved.randomSeed),
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(resolved.host, strconv.Itoa(resolved.port)))
	if err != nil {
		return nil, err
	}
	server.listener = listener
	address, _ := listener.Addr().(*net.TCPAddr)
	server.Port = address.Port
	host := resolved.host
	if parsed := net.ParseIP(host); parsed != nil && parsed.To4() == nil {
		host = "[" + host + "]"
	}
	server.BaseURL = fmt.Sprintf("http://%s:%d", host, server.Port)
	server.http = &http.Server{
		Handler: http.HandlerFunc(server.handle),
		ConnState: func(conn net.Conn, state http.ConnState) {
			server.connMu.Lock()
			defer server.connMu.Unlock()
			switch state {
			case http.StateNew:
				server.conns[conn] = struct{}{}
			case http.StateClosed, http.StateHijacked:
				delete(server.conns, conn)
			}
		},
	}
	go func() { _ = server.http.Serve(listener) }()
	return server, nil
}

// handle serves one request.
func (s *Server) handle(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		response.Header().Set("allow", "POST")
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !strings.HasSuffix(request.URL.Path, "/v1/messages") {
		response.WriteHeader(http.StatusNotFound)
		return
	}
	if s.options.hasAPIKey && request.Header.Get("x-api-key") != s.options.apiKey {
		response.Header().Set("content-type", "application/json")
		response.WriteHeader(http.StatusUnauthorized)
		_, _ = response.Write([]byte(`{"error":{"message":"invalid mock API key","code":"invalid_api_key"}}`))
		return
	}
	body, hasBody, err := readJSONBody(request.Body)
	if err != nil {
		response.Header().Set("content-type", "application/json")
		response.WriteHeader(http.StatusBadRequest)
		_, _ = response.Write([]byte(`{"error":{"message":"request body must be valid JSON","code":"invalid_json"}}`))
		return
	}

	scriptBehavior, behavior := s.selectBehavior()
	record := &recordState{RequestRecord: RequestRecord{
		Attempt:        s.nextAttempt(),
		ScriptBehavior: scriptBehavior,
		Behavior:       behavior,
		Path:           request.URL.Path,
		Headers:        request.Header.Clone(),
		Body:           body,
		HasBody:        hasBody,
	}}
	s.appendRecord(record)
	s.options.emit(ServerEvent{
		Type: "request", Attempt: record.Attempt, ScriptBehavior: scriptBehavior,
		Behavior: behavior, Path: record.Path,
	})

	flusher, _ := response.(http.Flusher)
	writer := &sseWriter{
		record: record, response: response, flusher: flusher,
		signal: s.closeCh, server: s, request: request,
		closed: func() bool {
			select {
			case <-request.Context().Done():
				return true
			case <-s.closeCh:
				return true
			default:
				return false
			}
		},
	}
	s.runBehavior(writer)
	if record.Outcome == "" {
		s.finish(record, OutcomeServerError)
	}
}

// nextAttempt returns the next one-based attempt number.
func (s *Server) nextAttempt() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records) + 1
}

// appendRecord stores one live record.
func (s *Server) appendRecord(record *recordState) {
	s.mu.Lock()
	s.records = append(s.records, record)
	s.mu.Unlock()
}

// destroyConn resets a TCP connection (Node's socket.destroy()).
func destroyConn(conn net.Conn) {
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	_ = conn.Close()
}
