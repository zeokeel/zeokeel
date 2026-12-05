// Port of DSH packages/test-support/remote-mock/src/remote-mock.ts (dispatch,
// open, stream control, log, and the `$events` ready stream).
//
// DSH's `mock.remote.<namespace>.<method>` dynamic proxy is a JavaScript
// property-magic surface over vitest spies; the Go counterpart is the same
// endpoint table reached through Dispatch/Open directly (see PARITY.md).

package remotemock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// EventsEndpoint is the Gateway client's opening stream.
const EventsEndpoint = "$events"

// Request modes.
const (
	ModeUnary  = "unary"
	ModeStream = "stream"
)

// Envelope is the Client's Remote result envelope.
type Envelope struct {
	OK    bool           `json:"ok"`
	Value any            `json:"value,omitempty"`
	Error *EnvelopeError `json:"error,omitempty"`
}

// EnvelopeError is a failure envelope's error.
type EnvelopeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// Ok builds `{ ok: true, value }`.
func Ok(value any) Envelope { return Envelope{OK: true, Value: value} }

// Fail builds `{ ok: false, error }`.
func Fail(code, message string, details any) Envelope {
	return Envelope{Error: &EnvelopeError{Code: code, Message: message, Details: details}}
}

// Table registers endpoint defaults.
type Table struct {
	// Unary maps endpoint → value or UnaryHandler.
	Unary map[string]any
	// Stream maps endpoint → script.
	Stream map[string]StreamScript
	// Streams declares endpoints as streams without a script, so an open finds
	// a stream miss rather than a unary one.
	Streams []string
}

// UnaryHandler answers one call from the caller's positional arguments.
type UnaryHandler func(args []any) any

// MockOptions configure one mock.
type MockOptions struct {
	// Host is the `$events` ready frame's host facts (nil = {home: /home/mock}).
	Host map[string]any
}

// RpcCall is one Remote call or stream open.
type RpcCall struct {
	// Endpoint is the Gateway wire name (`session/page`, `settings/describe`).
	Endpoint string
	// Args are the caller's positional arguments without a trailing signal.
	Args []any
	// Signal cancels the call or the whole stream.
	Signal context.Context
}

// RemoteMock is an endpoint-named Remote mock.
type RemoteMock struct {
	mu          sync.Mutex
	unary       map[string]any
	scripts     map[string]StreamScript
	streamOnly  map[string]bool
	log         *logStore
	live        []*mockStream
	openWaiters []openWaiter
	opens       map[string]int
	generation  int
	host        map[string]any
}

// openWaiter waits for an endpoint's Nth open.
type openWaiter struct {
	endpoint string
	count    int
	ready    chan struct{}
}

// Create creates a mock whose `$events` stream answers the Gateway client's
// opening with one ready frame and then stays open.
func Create(options MockOptions) *RemoteMock {
	host := options.Host
	if host == nil {
		host = map[string]any{"home": "/home/mock"}
	}
	mock := &RemoteMock{
		unary:      map[string]any{},
		scripts:    map[string]StreamScript{},
		streamOnly: map[string]bool{},
		log:        newLogStore(),
		opens:      map[string]int{},
		host:       host,
	}
	mock.Stream(EventsEndpoint, func(_ []any, stream *StreamHandle) {
		mock.mu.Lock()
		mock.generation++
		generation := mock.generation
		mock.mu.Unlock()
		stream.Push(map[string]any{
			"type": "ready", "clientId": fmt.Sprintf("mock-client-%d", generation), "host": mock.host,
		})
	})
	return mock
}

// New creates a mock without the built-in `$events` stream.
func New() *RemoteMock {
	return &RemoteMock{
		unary: map[string]any{}, scripts: map[string]StreamScript{}, streamOnly: map[string]bool{},
		log: newLogStore(), opens: map[string]int{},
	}
}

// Load installs reusable defaults.
func (m *RemoteMock) Load(table Table) *RemoteMock {
	for endpoint, value := range table.Unary {
		m.Unary(endpoint, value)
	}
	for endpoint, script := range table.Stream {
		m.Stream(endpoint, script)
	}
	for _, endpoint := range table.Streams {
		m.mu.Lock()
		m.streamOnly[endpoint] = true
		m.mu.Unlock()
	}
	return m
}

// Unary registers one endpoint default: a value answered unchanged, or a
// UnaryHandler. Each endpoint holds only its latest default.
func (m *RemoteMock) Unary(endpoint string, value any) *RemoteMock {
	m.mu.Lock()
	m.unary[endpoint] = value
	delete(m.streamOnly, endpoint)
	m.mu.Unlock()
	return m
}

// Stream registers one stream script, selecting stream mode for the endpoint.
func (m *RemoteMock) Stream(endpoint string, script StreamScript) *RemoteMock {
	m.mu.Lock()
	m.scripts[endpoint] = script
	m.streamOnly[endpoint] = true
	m.mu.Unlock()
	return m
}

// ModeOf reports the endpoint's explicit registration.
func (m *RemoteMock) ModeOf(endpoint string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.scripts[endpoint]; ok {
		return ModeStream, true
	}
	if m.streamOnly[endpoint] {
		return ModeStream, true
	}
	if _, ok := m.unary[endpoint]; ok {
		return ModeUnary, true
	}
	return "", false
}

// Endpoints lists every registered endpoint.
func (m *RemoteMock) Endpoints() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for endpoint := range m.unary {
		seen[endpoint] = true
	}
	for endpoint := range m.scripts {
		seen[endpoint] = true
	}
	for endpoint := range m.streamOnly {
		seen[endpoint] = true
	}
	out := make([]string, 0, len(seen))
	for endpoint := range seen {
		out = append(out, endpoint)
	}
	sort.Strings(out)
	return out
}

// Dispatch answers one unary call. It returns the registered value unchanged,
// or the handler's result. A missing rule logs a miss and fails the call.
func (m *RemoteMock) Dispatch(call RpcCall) (any, error) {
	if call.Signal != nil && call.Signal.Err() != nil {
		return nil, context.Cause(call.Signal)
	}
	m.mu.Lock()
	value, hasValue := m.unary[call.Endpoint]
	_, hasScript := m.scripts[call.Endpoint]
	m.mu.Unlock()
	if hasScript {
		return nil, fmt.Errorf("remote-mock: no rule for %s; registered: %s (the endpoint is a stream)",
			call.Endpoint, joinEndpoints(m.Endpoints()))
	}
	if !hasValue {
		m.log.recordMiss(call.Endpoint, ModeUnary)
		return nil, fmt.Errorf("remote-mock: no rule for %s; registered: %s", call.Endpoint, joinEndpoints(m.Endpoints()))
	}
	record := m.log.recordCall(call.Endpoint, call.Args)
	result, err := resolveUnary(value, call.Args)
	if err != nil {
		m.settleCall(record, nil, err)
		return nil, err
	}
	m.settleCall(record, result, nil)
	return result, nil
}

// resolveUnary evaluates one registered default.
func resolveUnary(value any, args []any) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("remote-mock: handler panicked: %v", recovered)
		}
	}()
	if handler, ok := value.(UnaryHandler); ok {
		return handler(args), nil
	}
	return value, nil
}

// settleCall records one call's outcome.
func (m *RemoteMock) settleCall(record *LoggedCall, result any, err error) {
	m.log.mu.Lock()
	defer m.log.mu.Unlock()
	if err != nil {
		record.State = CallFailed
		record.Result = err
		return
	}
	record.State = CallAnswered
	record.Result = result
}

// Open answers one stream open. The returned stream stays open after the
// script returns until the handle ends or fails it.
func (m *RemoteMock) Open(call RpcCall) (*mockStream, error) {
	if call.Signal != nil && call.Signal.Err() != nil {
		return nil, context.Cause(call.Signal)
	}
	m.mu.Lock()
	script, hasScript := m.scripts[call.Endpoint]
	declared := m.streamOnly[call.Endpoint]
	m.mu.Unlock()
	if !declared && !hasScript {
		m.log.recordMiss(call.Endpoint, ModeStream)
		return nil, fmt.Errorf("remote-mock: no rule for %s; registered: %s", call.Endpoint, joinEndpoints(m.Endpoints()))
	}
	parent := call.Signal
	if parent == nil {
		parent = context.Background()
	}
	record := m.log.recordStream(call.Endpoint, call.Args)
	var stream *mockStream
	stream = newMockStream(parent, record, func() { m.forget(stream) })
	handle := &StreamHandle{stream: stream}
	m.mu.Lock()
	m.live = append(m.live, stream)
	m.opens[call.Endpoint]++
	for _, waiter := range m.openWaiters {
		if waiter.endpoint == call.Endpoint && m.opens[call.Endpoint] >= waiter.count {
			close(waiter.ready)
		}
	}
	m.openWaiters = pruneWaiters(m.openWaiters)
	m.mu.Unlock()
	if hasScript && script != nil {
		if err := runScript(script, call.Args, handle); err != nil {
			stream.fail(err)
		}
	}
	return stream, nil
}

// runScript invokes one stream script, converting a panic into a failure.
func runScript(script StreamScript, args []any, handle *StreamHandle) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("remote-mock: stream script panicked: %v", recovered)
		}
	}()
	script(args, handle)
	return nil
}

// pruneWaiters drops settled waiters.
func pruneWaiters(waiters []openWaiter) []openWaiter {
	out := waiters[:0]
	for _, waiter := range waiters {
		select {
		case <-waiter.ready:
		default:
			out = append(out, waiter)
		}
	}
	return out
}

// forget removes a settled stream from the live set.
func (m *RemoteMock) forget(stream *mockStream) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for index, candidate := range m.live {
		if candidate == stream {
			m.live = append(m.live[:index], m.live[index+1:]...)
			return
		}
	}
}

// liveStreams snapshots the open streams for one endpoint.
func (m *RemoteMock) liveStreams(endpoint string, where func(args []any) bool) []*mockStream {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*mockStream, 0, len(m.live))
	for _, stream := range m.live {
		if stream.record.Endpoint != endpoint {
			continue
		}
		if where != nil && !where(stream.record.Args) {
			continue
		}
		out = append(out, stream)
	}
	return out
}

// Push pushes one item into every open stream on endpoint (optionally
// filtered) and returns how many received it.
func (m *RemoteMock) Push(endpoint string, item any, where func(args []any) bool) int {
	streams := m.liveStreams(endpoint, where)
	for _, stream := range streams {
		stream.push(item)
	}
	return len(streams)
}

// End ends every matching open stream and returns how many ended.
func (m *RemoteMock) End(endpoint string, where func(args []any) bool) int {
	streams := m.liveStreams(endpoint, where)
	for _, stream := range streams {
		stream.end()
	}
	return len(streams)
}

// Fail fails every matching open stream with err and returns how many failed.
func (m *RemoteMock) Fail(endpoint string, err error, where func(args []any) bool) int {
	streams := m.liveStreams(endpoint, where)
	for _, stream := range streams {
		stream.fail(err)
	}
	return len(streams)
}

// Opened resolves once registered scripts have opened endpoint at least count
// times in total.
func (m *RemoteMock) Opened(ctx context.Context, endpoint string, count int) error {
	m.mu.Lock()
	if m.opens[endpoint] >= count {
		m.mu.Unlock()
		return nil
	}
	ready := make(chan struct{})
	m.openWaiters = append(m.openWaiters, openWaiter{endpoint: endpoint, count: count, ready: ready})
	m.mu.Unlock()
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// Drained resolves once the consumer of every matching stream pulled
// everything pushed so far.
func (m *RemoteMock) Drained(ctx context.Context, endpoint string, where func(args []any) bool) error {
	for {
		streams := m.liveStreams(endpoint, where)
		all := true
		for _, stream := range streams {
			if !stream.drained(true) {
				all = false
				break
			}
		}
		if all && len(streams) > 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// Log is the mock's read side.
func (m *RemoteMock) Log() *logStore { return m.log }

// AssertNoUnmatched reports requests that found no rule.
func (m *RemoteMock) AssertNoUnmatched() error {
	misses := m.log.Unmatched()
	if len(misses) == 0 {
		return nil
	}
	parts := make([]string, 0, len(misses))
	for _, miss := range misses {
		parts = append(parts, fmt.Sprintf("%s (%s)", miss.Endpoint, miss.Mode))
	}
	return fmt.Errorf("remote-mock: %d request(s) had no rule: %s", len(misses), joinEndpoints(parts))
}

// joinEndpoints renders a sorted endpoint list for diagnostics.
func joinEndpoints(endpoints []string) string {
	if len(endpoints) == 0 {
		return "(none)"
	}
	sorted := append([]string{}, endpoints...)
	sort.Strings(sorted)
	encoded := make([]string, 0, len(sorted))
	for _, endpoint := range sorted {
		encoded = append(encoded, endpoint)
	}
	return fmt.Sprintf("%v", encoded)
}

// ErrStreamSettled marks a push after the stream settled.
var ErrStreamSettled = errors.New("remote-mock: the stream already settled")

// IsJSONLossless reports whether one item survives a JSON round trip.
func IsJSONLossless(item any) bool {
	encoded, err := json.Marshal(item)
	if err != nil {
		return false
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return false
	}
	return true
}
