// Port of DSH packages/lsp/lsp-stdio/src/instance.ts.
//
// One language-server instance: a connection plus the initialize handshake,
// the serialized abortable query queue, the transient didOpen→request→didClose
// lifecycle, and bounded teardown. One instance owns one (provider id,
// canonical workspace) process. Queries serialize through a single queue so a
// cancellation that fails to stop the server can terminate it without killing
// unrelated work; distinct instances run in parallel.

package lspstdio

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// InstanceSpec is everything an instance needs beyond the connection spec.
type InstanceSpec struct {
	ConnectionSpec
	// WorkspaceURI is the canonical workspace file URI supplied by the filesystem provider.
	WorkspaceURI string
	// InitializationOptions are static `initialize` options forwarded to the server.
	InitializationOptions any
	// ShutdownTimeoutMs is the graceful shutdown/exit budget before escalation.
	ShutdownTimeoutMs int
}

// LspInstance is a single initialized server process. The provider
// single-flights and pools these. Query serializes; Dispose rejects queued
// work and tears the process down.
type LspInstance struct {
	spec       InstanceSpec
	connection *LspConnection

	mu             sync.Mutex
	queue          chan struct{}
	disposed       bool
	teardown       *future
	processClosed  bool
	ready          *future
	closedObserved chan struct{}
}

// NewLspInstance spawns the server and starts its initialize handshake.
// writer may be nil (transport conformance tests inject one).
func NewLspInstance(spec InstanceSpec, spawner ConnectionSpawner, writer ConnectionWriter) *LspInstance {
	i := &LspInstance{spec: spec, closedObserved: make(chan struct{})}
	initial := make(chan struct{})
	close(initial)
	i.queue = initial
	i.connection = NewLspConnection(spec.ConnectionSpec, spawner, i.answerServerRequest, writer)
	i.ready = newFuture()
	go func() {
		capabilities, err := i.initialize()
		i.ready.settle(capabilities, err)
	}()
	go func() {
		<-i.connection.Closed()
		i.mu.Lock()
		i.processClosed = true
		i.mu.Unlock()
		close(i.closedObserved)
	}()
	return i
}

// Dead is the synchronous liveness check: true once the process has closed or
// the instance was disposed.
func (i *LspInstance) Dead() bool {
	i.mu.Lock()
	dead := i.processClosed || i.disposed
	i.mu.Unlock()
	return dead || i.connection.Failed()
}

// IsTransportFailure reports whether a caught query error came from this
// instance's transport.
func (i *LspInstance) IsTransportFailure(err error) bool {
	return i.connection.FailedWith(err)
}

// Query runs one query through the serialized queue. source is the
// pre-validated, already-read host source; signal (may be nil) cancels this
// query's full lifecycle.
func (i *LspInstance) Query(signal context.Context, request lsp.LspProviderQuery, source HostSource) (lsp.LspQueryResult, error) {
	// Serialize behind prior work, but observe abort DURING the queue wait too.
	// The tail follows the ACTUAL prior work, so a caller giving up on the wait
	// does not deserialize the queue.
	run := make(chan struct{})
	i.mu.Lock()
	previous := i.queue
	tail := make(chan struct{})
	i.queue = tail
	i.mu.Unlock()
	go func() {
		<-previous
		<-run
		close(tail)
	}()
	result, err := func() (lsp.LspQueryResult, error) {
		if err := waitChan(previous, signal); err != nil {
			return lsp.LspQueryResult{}, err
		}
		return i.runQuery(signal, request, source)
	}()
	close(run)
	if err != nil && i.IsTransportFailure(err) {
		i.awaitTeardownAttempt()
		return lsp.LspQueryResult{}, i.connection.SettledFailure(err)
	}
	return result, err
}

func (i *LspInstance) initialize() (WireServerCapabilities, error) {
	initializeResult, err := i.connection.Request("initialize", initializeParams{
		// A subprocess provider may run in another PID namespace or machine;
		// the host PID would let the server monitor an unrelated process.
		ProcessID:             nil,
		RootURI:               i.spec.WorkspaceURI,
		WorkspaceFolders:      []workspaceFolder{{URI: i.spec.WorkspaceURI, Name: "workspace"}},
		Capabilities:          clientCapabilities,
		InitializationOptions: i.spec.InitializationOptions,
	}).wait(nil)
	if err != nil {
		return nil, err
	}
	capabilities, err := InitializeCapabilities(initializeResult)
	if err != nil {
		return nil, err
	}
	// An omitted encoding defaults to utf-16; any other value is a protocol error we reject here.
	encoding, present := capabilities["positionEncoding"]
	if _, err := NegotiatePositionEncoding(encoding, present); err != nil {
		return nil, err
	}
	if _, err := i.connection.Notify("initialized", map[string]any{}).wait(nil); err != nil {
		return nil, err
	}
	return capabilities, nil
}

func (i *LspInstance) runQuery(signal context.Context, request lsp.LspProviderQuery, source HostSource) (result lsp.LspQueryResult, err error) {
	i.mu.Lock()
	disposed := i.disposed
	i.mu.Unlock()
	if disposed {
		return lsp.LspQueryResult{}, lsp.NewLspError("LSP instance was disposed", "LSP_DISPOSED", nil)
	}
	if abort := throwIfAborted(signal); abort != nil {
		return lsp.LspQueryResult{}, abort
	}
	// Observe abort during the handshake wait, and never pool a poisoned
	// instance: if the wait ends in failure, tear the instance down.
	value, err := i.ready.wait(signal)
	if err != nil {
		if !i.Dead() {
			i.awaitTeardownAttempt()
		}
		return lsp.LspQueryResult{}, err
	}
	capabilities := value.(WireServerCapabilities)
	if !SupportsOperation(capabilities, request.Operation) {
		return lsp.LspQueryResult{}, lsp.NewLspError(fmt.Sprintf("server does not support %s", string(request.Operation)), "LSP_UNSUPPORTED_OPERATION", nil)
	}
	sync, present := capabilities["textDocumentSync"]
	if !SupportsTransientOpen(sync, present) {
		return lsp.LspQueryResult{}, lsp.NewLspError("server does not support the transient textDocument/didOpen this host requires", "LSP_UNSUPPORTED_OPERATION", nil)
	}

	uri := source.FileURL
	opened := false
	defer func() {
		// A disposed or closed instance is already tearing down; sending
		// didClose would race that teardown.
		if opened && !i.Dead() {
			if _, closeErr := i.connection.Notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}}).wait(nil); closeErr != nil {
				// A close-write failure does not replace the settled result/error,
				// but the instance can no longer be trusted.
				i.awaitTeardownAttempt()
			}
		}
	}()
	if abort := throwIfAborted(signal); abort != nil {
		return lsp.LspQueryResult{}, abort
	}
	if _, err := i.connection.Notify("textDocument/didOpen", map[string]any{
		"textDocument": didOpenDocument{URI: uri, LanguageID: request.LanguageId, Version: 1, Text: source.Text},
	}).wait(signal); err != nil {
		// A canceled backpressured write or failed stdin leaves the protocol
		// stream unusable before `opened` can arm the didClose cleanup.
		i.awaitTeardownAttempt()
		return lsp.LspQueryResult{}, err
	}
	opened = true
	payload, err := i.sendRequest(signal, request.Operation, uri, request.Position)
	if err != nil {
		return lsp.LspQueryResult{}, err
	}
	return i.normalize(request.Operation, payload)
}

func (i *LspInstance) sendRequest(signal context.Context, operation lsp.LspOperation, uri string, position lsp.LspPosition) (any, error) {
	params := textDocumentPositionParams{
		TextDocument: map[string]any{"uri": uri},
		Position:     position,
	}
	// findReferences always includes declarations: the caller gets no flag and
	// impact analysis never omits the defining site.
	if operation == lsp.FindReferences {
		params.Context = &referenceContext{IncludeDeclaration: true}
	}
	requestID := i.connection.PeekNextID()
	send := i.connection.Request(RequestMethod(operation), params)
	if signal == nil {
		return send.wait(nil)
	}
	return i.raceAbort(send, requestID, signal)
}

// raceAbort races a pending request against abort. On abort, it sends
// `$/cancelRequest` and gives the server a bounded grace to acknowledge; if
// it does not settle in time, it tears the instance down so the still-active
// request cannot overlap the next queued query's document lifecycle.
func (i *LspInstance) raceAbort(send *future, requestID int, signal context.Context) (any, error) {
	value, err := send.wait(signal)
	if err == nil || signal.Err() == nil {
		return value, err
	}
	i.connection.Cancel(requestID)
	grace := time.NewTimer(time.Duration(i.spec.KillGraceMs) * time.Millisecond)
	defer grace.Stop()
	select {
	case <-send.done:
	case <-grace.C:
		i.awaitTeardownAttempt()
	}
	return nil, err
}

func (i *LspInstance) normalize(operation lsp.LspOperation, payload any) (lsp.LspQueryResult, error) {
	if operation == lsp.Hover {
		hover, err := NormalizeHover(payload)
		if err != nil {
			return lsp.LspQueryResult{}, err
		}
		return lsp.HoverResult(hover), nil
	}
	// The filesystem provider owns URI syntax for the execution platform.
	locations, err := NormalizeLocations(payload)
	if err != nil {
		return lsp.LspQueryResult{}, err
	}
	return lsp.LocationsResult(locations, i.spec.WorkspaceURI), nil
}

func (i *LspInstance) answerServerRequest(method string, params any) (any, error) {
	if method == "workspace/configuration" {
		// Answer every requested item with the one static configuration value.
		var items []any
		if record, ok := params.(map[string]any); ok {
			items, _ = record["items"].([]any)
		}
		answers := make([]any, len(items))
		for index := range answers {
			answers[index] = i.spec.Configuration
		}
		return answers, nil
	}
	if lifecycleNoopMethods[method] {
		// Accept lifecycle bookkeeping requests with an empty result.
		return nil, nil
	}
	if method == "workspace/applyEdit" {
		// This host never applies edits or runs commands.
		return nil, errors.New("workspace/applyEdit is not permitted by this host")
	}
	return nil, fmt.Errorf("unsupported server request: %s", method)
}

// Dispose rejects queued work, attempts graceful shutdown/exit, then
// escalates SIGTERM→SIGKILL, awaiting process close so nothing outlives
// disposal.
func (i *LspInstance) Dispose() error {
	_, err := i.startTeardown().wait(nil)
	return err
}

// startTeardown publishes disposal once and makes every caller await the
// same quiescence boundary.
func (i *LspInstance) startTeardown() *future {
	i.mu.Lock()
	i.disposed = true
	if i.teardown == nil {
		i.teardown = newFuture()
		go func(f *future) { f.settle(nil, i.tearDown()) }(i.teardown)
	}
	teardown := i.teardown
	i.mu.Unlock()
	return teardown
}

// awaitTeardownAttempt awaits teardown while leaving its memoized failure for
// provider-level finalization.
func (i *LspInstance) awaitTeardownAttempt() {
	_, _ = i.startTeardown().wait(nil)
}

func (i *LspInstance) tearDown() error {
	shutdownDeadline, err := timeout.NewDeadline(nil, float64(i.spec.ShutdownTimeoutMs), "LSP_SHUTDOWN")
	if err == nil {
		// Graceful shutdown failure is ignored; managed-range cleanup below remains authoritative.
		_ = i.gracefulShutdown(shutdownDeadline.Signal)
		shutdownDeadline.Dispose()
	}
	return i.forceTerminate()
}

// gracefulShutdown is a best-effort LSP shutdown/exit, including process
// close, bounded by signal.
func (i *LspInstance) gracefulShutdown(signal context.Context) error {
	if _, err := i.connection.Request("shutdown", nil).wait(signal); err != nil {
		return err
	}
	if _, err := i.connection.Notify("exit", nil).wait(signal); err != nil {
		return err
	}
	return waitChan(i.connection.Closed(), signal)
}

// forceTerminate terminates the provider-managed range, then awaits the
// direct server result and whole-range quiescence. The awaits are unbounded
// on purpose because quiescence is the postcondition disposal owes callers.
func (i *LspInstance) forceTerminate() error {
	i.connection.Terminate()
	<-i.connection.Closed()
	_, err := i.connection.WaitForManagedRangeExit(nil)
	return err
}

// lifecycleNoopMethods are server→client request methods this host
// acknowledges with an empty result (no dynamic registration).
var lifecycleNoopMethods = map[string]bool{
	"window/workDoneProgress/create": true,
	"client/registerCapability":      true,
	"client/unregisterCapability":    true,
}

type initializeParams struct {
	ProcessID             any               `json:"processId"`
	RootURI               string            `json:"rootUri"`
	WorkspaceFolders      []workspaceFolder `json:"workspaceFolders"`
	Capabilities          any               `json:"capabilities"`
	InitializationOptions any               `json:"initializationOptions"`
}

type workspaceFolder struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

type didOpenDocument struct {
	URI        string `json:"uri"`
	LanguageID string `json:"languageId"`
	Version    int    `json:"version"`
	Text       string `json:"text"`
}

type textDocumentPositionParams struct {
	TextDocument map[string]any    `json:"textDocument"`
	Position     lsp.LspPosition   `json:"position"`
	Context      *referenceContext `json:"context,omitempty"`
}

type referenceContext struct {
	IncludeDeclaration bool `json:"includeDeclaration"`
}

// clientCapabilities are advertised at `initialize`: UTF-16 positions,
// workspace folders and configuration, markdown/plaintext hover, and link
// support for definition/implementation. No dynamic registration.
var clientCapabilities = struct {
	General struct {
		PositionEncodings []string `json:"positionEncodings"`
	} `json:"general"`
	Workspace struct {
		WorkspaceFolders bool `json:"workspaceFolders"`
		Configuration    bool `json:"configuration"`
	} `json:"workspace"`
	TextDocument struct {
		Synchronization struct {
			DynamicRegistration bool `json:"dynamicRegistration"`
		} `json:"synchronization"`
		Hover struct {
			ContentFormat []string `json:"contentFormat"`
		} `json:"hover"`
		Definition struct {
			LinkSupport bool `json:"linkSupport"`
		} `json:"definition"`
		Implementation struct {
			LinkSupport bool `json:"linkSupport"`
		} `json:"implementation"`
		References struct{} `json:"references"`
	} `json:"textDocument"`
}{}

func init() {
	clientCapabilities.General.PositionEncodings = []string{"utf-16"}
	clientCapabilities.Workspace.WorkspaceFolders = true
	clientCapabilities.Workspace.Configuration = true
	clientCapabilities.TextDocument.Hover.ContentFormat = []string{"markdown", "plaintext"}
	clientCapabilities.TextDocument.Definition.LinkSupport = true
	clientCapabilities.TextDocument.Implementation.LinkSupport = true
}
