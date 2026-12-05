// Port of DSH packages/experimental/inspector/src/shared/bridge/messages/query/*
// and src/shared/bridge/rpc.ts and src/shared/bridge/query-reader.ts.
//
// Correlated non-CDP queries: request/response frames, the shared requester that
// owns one source generation's pending requests, and the Cordis tree reader
// built on top of it.

package inspector

import (
	"fmt"
	"sync"
	"time"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Query operation names.
const (
	// QueryCordisTreeGet reads the latest committed Cordis runtime tree.
	QueryCordisTreeGet = "cordis-tree/get"
)

// Query error codes.
const (
	// QueryErrorInvalidRequest rejects a malformed request.
	QueryErrorInvalidRequest = "invalid-request"
	// QueryErrorStaleSource rejects a request from a replaced generation.
	QueryErrorStaleSource = "stale-source"
	// QueryErrorResultTooLarge rejects an oversized result.
	QueryErrorResultTooLarge = "result-too-large"
	// QueryErrorInternalError reports a Worker-side failure.
	QueryErrorInternalError = "internal-error"
)

// InspectorQuery is one closed typed query command.
type InspectorQuery struct {
	// Op is the operation discriminant.
	Op string
}

// Object renders the query in DSH field order.
func (q InspectorQuery) Object() *sessionformat.Object {
	return sessionformat.NewObject("op", q.Op)
}

// InspectorQueryResult is one successful result with the same discriminant.
type InspectorQueryResult struct {
	// Op is the operation discriminant mirrored from the request.
	Op string
	// Tree is set for `cordis-tree/get`.
	Tree *CordisRuntimeTree
}

// Object renders the result in DSH field order.
func (r InspectorQueryResult) Object() *sessionformat.Object {
	return sessionformat.NewObject("op", r.Op, "tree", r.Tree.Object())
}

// InspectorQueryError is the stable Worker-side failure.
type InspectorQueryError struct {
	// Code is one of the QueryError* codes.
	Code string
	// Message is the human-readable reason.
	Message string
}

// QueryRequestFrame is one source request for a Worker-owned query operation.
type QueryRequestFrame struct {
	// SourceID is the source identity.
	SourceID string
	// Generation is the accepted transport generation.
	Generation string
	// RequestID is the in-flight request identity.
	RequestID string
	// Query is the typed command.
	Query InspectorQuery
}

// Object renders the frame in DSH field order.
func (f QueryRequestFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "query/request",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"requestId", f.RequestID,
		"query", f.Query.Object(),
	)
}

// QueryResponseFrame is one Worker response correlated to a source request.
type QueryResponseFrame struct {
	// SourceID is the source identity.
	SourceID string
	// Generation is the accepted transport generation.
	Generation string
	// RequestID is the in-flight request identity.
	RequestID string
	// OK reports success.
	OK bool
	// Result is set when OK.
	Result *InspectorQueryResult
	// Error is set when !OK.
	Error *InspectorQueryError
}

// Object renders the frame in DSH field order.
func (f QueryResponseFrame) Object() *sessionformat.Object {
	var outcome *sessionformat.Object
	if f.OK {
		outcome = sessionformat.NewObject("ok", true, "result", f.Result.Object())
	} else {
		outcome = sessionformat.NewObject("ok", false, "error",
			sessionformat.NewObject("code", f.Error.Code, "message", f.Error.Message))
	}
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "query/response",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"requestId", f.RequestID,
		"outcome", outcome,
	)
}

// IsQueryRequestEnvelope reports whether a value belongs to the query request
// protocol.
func IsQueryRequestEnvelope(value sessionformat.Value) bool {
	object, ok := plainObject(value)
	if !ok {
		return false
	}
	discriminant, _ := object.Get("t")
	return discriminant == "query/request"
}

// IsQueryResponseEnvelope reports whether a value belongs to the query response
// protocol.
func IsQueryResponseEnvelope(value sessionformat.Value) bool {
	object, ok := plainObject(value)
	if !ok {
		return false
	}
	discriminant, _ := object.Get("t")
	return discriminant == "query/response"
}

// QueryFrameIdentity is the correlation fields recoverable before a query body
// is accepted.
type QueryFrameIdentity struct {
	// SourceID is the source identity.
	SourceID string
	// Generation is the transport generation.
	Generation string
	// RequestID is the request identity.
	RequestID string
}

// ParseQueryRequestFrame decodes one source-to-Worker query request.
func ParseQueryRequestFrame(value sessionformat.Value) (QueryRequestFrame, error) {
	record, err := ExactObject(value, []string{"v", "t", "sourceId", "generation", "requestId", "query"}, "query request")
	if err != nil {
		return QueryRequestFrame{}, err
	}
	version, _ := record.Get("v")
	if version != float64(InspectorProtocolVersion) || record.At("t") != "query/request" {
		return QueryRequestFrame{}, protocolError("invalid query request envelope")
	}
	identity, err := parseQueryIdentity(record)
	if err != nil {
		return QueryRequestFrame{}, err
	}
	query, err := parseQuery(record.At("query"))
	if err != nil {
		return QueryRequestFrame{}, err
	}
	return QueryRequestFrame{SourceID: identity.SourceID, Generation: identity.Generation,
		RequestID: identity.RequestID, Query: query}, nil
}

// ParseQueryFrameIdentity decodes correlation fields used to reject a malformed
// request without timing out its caller.
func ParseQueryFrameIdentity(value sessionformat.Value) (QueryFrameIdentity, error) {
	record, ok := plainObject(value)
	if !ok {
		return QueryFrameIdentity{}, protocolError("invalid query request envelope")
	}
	version, _ := record.Get("v")
	if version != float64(InspectorProtocolVersion) || record.At("t") != "query/request" {
		return QueryFrameIdentity{}, protocolError("invalid query request envelope")
	}
	return parseQueryIdentity(record)
}

// ParseQueryResponseFrame decodes one Worker-to-source query response.
func ParseQueryResponseFrame(value sessionformat.Value) (QueryResponseFrame, error) {
	record, err := ExactObject(value, []string{"v", "t", "sourceId", "generation", "requestId", "outcome"}, "query response")
	if err != nil {
		return QueryResponseFrame{}, err
	}
	version, _ := record.Get("v")
	if version != float64(InspectorProtocolVersion) || record.At("t") != "query/response" {
		return QueryResponseFrame{}, protocolError("invalid query response envelope")
	}
	identity, err := parseQueryIdentity(record)
	if err != nil {
		return QueryResponseFrame{}, err
	}
	frame := QueryResponseFrame{SourceID: identity.SourceID, Generation: identity.Generation, RequestID: identity.RequestID}
	outcome, ok := plainObject(record.At("outcome"))
	if !ok {
		return QueryResponseFrame{}, protocolError("invalid query outcome")
	}
	okValue, _ := outcome.Get("ok")
	success, successOK := okValue.(bool)
	if !successOK {
		return QueryResponseFrame{}, protocolError("invalid query outcome")
	}
	frame.OK = success
	if success {
		if err := ExactKeys(outcome, []string{"ok", "result"}, "successful query outcome"); err != nil {
			return QueryResponseFrame{}, err
		}
		result, err := parseQueryResult(outcome.At("result"))
		if err != nil {
			return QueryResponseFrame{}, err
		}
		frame.Result = &result
		return frame, nil
	}
	if err := ExactKeys(outcome, []string{"ok", "error"}, "failed query outcome"); err != nil {
		return QueryResponseFrame{}, err
	}
	failure, err := ExactObject(outcome.At("error"), []string{"code", "message"}, "query error")
	if err != nil {
		return QueryResponseFrame{}, err
	}
	code, _ := failure.Get("code")
	codeText, codeOK := code.(string)
	message, _ := failure.Get("message")
	messageText, messageOK := message.(string)
	if !codeOK || !messageOK || !knownQueryErrorCode(codeText) {
		return QueryResponseFrame{}, protocolError("invalid query error")
	}
	frame.Error = &InspectorQueryError{Code: codeText, Message: messageText}
	return frame, nil
}

func parseQueryIdentity(record *sessionformat.Object) (QueryFrameIdentity, error) {
	sourceID, err := WireID[struct{ SourceID string }](record.At("sourceId"), "sourceId")
	if err != nil {
		return QueryFrameIdentity{}, err
	}
	generation, err := WireID[struct{ Generation string }](record.At("generation"), "generation")
	if err != nil {
		return QueryFrameIdentity{}, err
	}
	requestID, err := WireID[struct{ RequestID string }](record.At("requestId"), "requestId")
	if err != nil {
		return QueryFrameIdentity{}, err
	}
	return QueryFrameIdentity{SourceID: sourceID, Generation: generation, RequestID: requestID}, nil
}

func parseQuery(value sessionformat.Value) (InspectorQuery, error) {
	record, err := ExactObject(value, []string{"op"}, "Inspector query")
	if err != nil {
		return InspectorQuery{}, err
	}
	op, _ := record.Get("op")
	if op != QueryCordisTreeGet {
		return InspectorQuery{}, protocolError(fmt.Sprintf("unknown query operation %s", quoteJSONStringValue(op)))
	}
	return InspectorQuery{Op: QueryCordisTreeGet}, nil
}

func parseQueryResult(value sessionformat.Value) (InspectorQueryResult, error) {
	record, ok := plainObject(value)
	if !ok {
		return InspectorQueryResult{}, protocolError("query result must have an op")
	}
	op, _ := record.Get("op")
	opText, opOK := op.(string)
	if !opOK {
		return InspectorQueryResult{}, protocolError("query result must have an op")
	}
	if opText != QueryCordisTreeGet {
		return InspectorQueryResult{}, protocolError(fmt.Sprintf("unknown query result %s", quoteJSONString(opText)))
	}
	if err := ExactKeys(record, []string{"op", "tree"}, "Cordis tree query result"); err != nil {
		return InspectorQueryResult{}, err
	}
	tree, err := ParseCordisRuntimeTree(record.At("tree"))
	if err != nil {
		return InspectorQueryResult{}, err
	}
	return InspectorQueryResult{Op: opText, Tree: &tree}, nil
}

func knownQueryErrorCode(code string) bool {
	switch code {
	case QueryErrorInvalidRequest, QueryErrorStaleSource, QueryErrorResultTooLarge, QueryErrorInternalError:
		return true
	}
	return false
}

// CordisRuntimeTreeReader is read-only access to the latest committed
// consumer-neutral Cordis tree.
type CordisRuntimeTreeReader interface {
	// GetTree reads the latest Worker snapshot without activating CDP domains.
	GetTree() (CordisRuntimeTree, error)
}

// QuerySender writes one validated query request frame for the active
// generation.
type QuerySender func(frame QueryRequestFrame) error

// QueryConnectionOptions are the bounds applied by one Host or Client query
// connection.
type QueryConnectionOptions struct {
	// TimeoutMs bounds one request.
	TimeoutMs int
	// MaxFrameBytes bounds one request and one response.
	MaxFrameBytes int
}

type pendingQuery struct {
	op      string
	resolve func(InspectorQueryResult)
	reject  func(error)
	timer   *time.Timer
}

type queryGeneration struct {
	sourceID   string
	generation string
	sender     QuerySender
}

// QueryConnection correlates requests for one reconnecting Host or Client
// source.
type QueryConnection struct {
	mutex   sync.Mutex
	options QueryConnectionOptions
	pending map[string]*pendingQuery
	active  *queryGeneration
	nextID  int
	closed  bool
}

// NewQueryConnection creates a disconnected requester.
func NewQueryConnection(options QueryConnectionOptions) *QueryConnection {
	return &QueryConnection{options: options, pending: map[string]*pendingQuery{}}
}

// Connect admits the source generation acknowledged by the Worker.
func (c *QueryConnection) Connect(sourceID string, generation string, sender QuerySender) error {
	c.mutex.Lock()
	if c.closed {
		c.mutex.Unlock()
		return fmt.Errorf("inspector query connection is closed")
	}
	c.mutex.Unlock()
	c.Disconnect("Inspector source generation replaced")
	c.mutex.Lock()
	c.active = &queryGeneration{sourceID: sourceID, generation: generation, sender: sender}
	c.mutex.Unlock()
	return nil
}

// Request executes a query against the currently accepted source generation.
func (c *QueryConnection) Request(query InspectorQuery) (InspectorQueryResult, error) {
	c.mutex.Lock()
	active := c.active
	if c.closed || active == nil {
		c.mutex.Unlock()
		return InspectorQueryResult{}, fmt.Errorf("Inspector query transport is not connected")
	}
	c.nextID++
	requestID := fmt.Sprintf("query-%d", c.nextID)
	frame := QueryRequestFrame{
		SourceID: active.sourceID, Generation: active.generation, RequestID: requestID, Query: query,
	}
	if size := JSONByteLength(frame.Object()); size > c.options.MaxFrameBytes {
		c.mutex.Unlock()
		return InspectorQueryResult{}, fmt.Errorf("Inspector query request exceeds %d bytes", c.options.MaxFrameBytes)
	}
	results := make(chan inspectorQuerySettlement, 1)
	entry := &pendingQuery{op: query.Op}
	entry.resolve = func(result InspectorQueryResult) {
		select {
		case results <- inspectorQuerySettlement{result: &result}:
		default:
		}
	}
	entry.reject = func(err error) {
		select {
		case results <- inspectorQuerySettlement{err: err}:
		default:
		}
	}
	entry.timer = time.AfterFunc(time.Duration(c.options.TimeoutMs)*time.Millisecond, func() {
		c.mutex.Lock()
		if current, ok := c.pending[requestID]; ok && current == entry {
			delete(c.pending, requestID)
			c.mutex.Unlock()
			entry.reject(fmt.Errorf("Inspector query %s timed out after %dms", query.Op, c.options.TimeoutMs))
			return
		}
		c.mutex.Unlock()
	})
	c.pending[requestID] = entry
	sender := active.sender
	c.mutex.Unlock()
	if err := sender(frame); err != nil {
		c.rejectPending(requestID, err)
	}
	settlement := <-results
	if settlement.err != nil {
		return InspectorQueryResult{}, settlement.err
	}
	return *settlement.result, nil
}

type inspectorQuerySettlement struct {
	result *InspectorQueryResult
	err    error
}

// Receive consumes a decoded carrier value when it is a query response.
func (c *QueryConnection) Receive(value sessionformat.Value) (bool, error) {
	if !IsQueryResponseEnvelope(value) {
		return false, nil
	}
	frame, err := ParseQueryResponseFrame(value)
	if err != nil {
		c.Disconnect(fmt.Sprintf("Invalid Inspector query response: %s", err.Error()))
		return true, err
	}
	if size := JSONByteLength(frame.Object()); size > c.options.MaxFrameBytes {
		err := protocolError(fmt.Sprintf("query response exceeds %d bytes", c.options.MaxFrameBytes))
		c.Disconnect(fmt.Sprintf("Invalid Inspector query response: %s", err.Error()))
		return true, err
	}
	c.mutex.Lock()
	pending, ok := c.pending[frame.RequestID]
	active := c.active
	c.mutex.Unlock()
	if !ok {
		return true, nil
	}
	if active == nil || frame.SourceID != active.sourceID || frame.Generation != active.generation {
		c.rejectPending(frame.RequestID, fmt.Errorf("Inspector query response source generation does not match"))
		return true, nil
	}
	if !frame.OK {
		c.rejectPending(frame.RequestID, &QueryRemoteError{Code: frame.Error.Code, Message: frame.Error.Message})
		return true, nil
	}
	if frame.Result.Op != pending.op {
		c.rejectPending(frame.RequestID, fmt.Errorf(
			"Inspector query response op %s does not match %s", frame.Result.Op, pending.op))
		return true, nil
	}
	c.mutex.Lock()
	if current, ok := c.pending[frame.RequestID]; ok {
		current.timer.Stop()
		delete(c.pending, frame.RequestID)
	}
	c.mutex.Unlock()
	pending.resolve(*frame.Result)
	return true, nil
}

// Disconnect rejects active requests while permitting a later source
// generation.
func (c *QueryConnection) Disconnect(reason string) {
	c.mutex.Lock()
	c.active = nil
	requestIDs := make([]string, 0, len(c.pending))
	for requestID := range c.pending {
		requestIDs = append(requestIDs, requestID)
	}
	c.mutex.Unlock()
	for _, requestID := range requestIDs {
		c.rejectPending(requestID, fmt.Errorf("%s", reason))
	}
}

// Close permanently rejects requests and prevents later reconnection.
func (c *QueryConnection) Close(reason string) {
	if reason == "" {
		reason = "Inspector query connection closed"
	}
	c.mutex.Lock()
	if c.closed {
		c.mutex.Unlock()
		return
	}
	c.closed = true
	c.mutex.Unlock()
	c.Disconnect(reason)
}

func (c *QueryConnection) rejectPending(requestID string, err error) {
	c.mutex.Lock()
	pending, ok := c.pending[requestID]
	if ok {
		delete(c.pending, requestID)
	}
	c.mutex.Unlock()
	if !ok {
		return
	}
	pending.timer.Stop()
	pending.reject(err)
}

// QueryRemoteError is the failure deliberately returned by the Worker query
// handler.
type QueryRemoteError struct {
	// Code is the Worker-supplied query error code.
	Code string
	// Message is the Worker-supplied message.
	Message string
}

// Error implements error.
func (e *QueryRemoteError) Error() string { return e.Message }

// StaticCordisRuntimeTreeReader adapts a local committed-tree projection.
type StaticCordisRuntimeTreeReader struct {
	// Read returns the latest committed tree.
	Read func() (CordisRuntimeTree, error)
}

// GetTree implements CordisRuntimeTreeReader.
func (r StaticCordisRuntimeTreeReader) GetTree() (CordisRuntimeTree, error) { return r.Read() }
