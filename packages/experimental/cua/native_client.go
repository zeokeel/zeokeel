// Port of DSH packages/experimental/cua/src/native-client.ts (the
// `@deepseek-ai/dsh-cua/native-client` subpath export).
//
// Agent-scoped JSONL requests over a connection to the shared native helper.

package cua

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// NativeError is a native refusal, transport failure, or host-side CUA
// refusal with a stable machine-readable code. The helper supplies its own
// codes, such as `APP_ACCESS_DENIED` or `STALE_SNAPSHOT`, so consumers
// tolerate unknown codes; the host adds `NATIVE_*` transport codes,
// application-access codes, and `MODEL_DOES_NOT_SUPPORT_IMAGES`.
type NativeError struct {
	*dsherror.HarnessError
}

// NewNativeError builds a NativeError whose message is `<code>: <message>`;
// cause may be nil.
func NewNativeError(code, message string, cause error) *NativeError {
	return &NativeError{dsherror.Named("NativeError", code+": "+message, code, cause)}
}

// Unwrap exposes the HarnessError (and through it the cause).
func (e *NativeError) Unwrap() error { return e.HarnessError }

// AsNativeError reports whether err itself is a NativeError (DSH
// `instanceof NativeError`, not searching causes).
func AsNativeError(err error) (*NativeError, bool) {
	native, ok := err.(*NativeError)
	return native, ok
}

// AggregateError is DSH `AggregateError`: several failures under one
// message, with an optional cause.
type AggregateError struct {
	Message string
	Errors  []error
	Cause   error
}

func (e *AggregateError) Error() string { return e.Message }

// Unwrap returns the member failures.
func (e *AggregateError) Unwrap() []error { return e.Errors }

func connectionFailure(code, message string, cause error) *NativeError {
	if native, ok := AsNativeError(cause); ok {
		return native
	}
	return NewNativeError(code, message, cause)
}

// combineFailures preserves the original failure together with any distinct
// cleanup failure.
func combineFailures(original, cleanup error) error {
	if original == cleanup {
		return original
	}
	if aggregate, ok := original.(*AggregateError); ok && containsError(aggregate.Errors, cleanup) {
		return original
	}
	if aggregate, ok := cleanup.(*AggregateError); ok && containsError(aggregate.Errors, original) {
		return cleanup
	}
	return &AggregateError{
		Message: fmt.Sprintf("Native operation and cleanup failed.\nOperation: %s\nCleanup: %s", errorString(original), errorString(cleanup)),
		Errors:  []error{original, cleanup}, Cause: original,
	}
}

func containsError(list []error, target error) bool {
	for _, err := range list {
		if err == target {
			return true
		}
	}
	return false
}

// errorString is JavaScript's String(error): `<name>: <message>`.
func errorString(err error) string {
	if err == nil {
		return "undefined"
	}
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName() + ": " + err.Error()
	}
	if _, ok := err.(*AggregateError); ok {
		return "AggregateError: " + err.Error()
	}
	return "Error: " + err.Error()
}

// NativeClientConfig is the resolved helper executable and bounded
// process/response configuration.
type NativeClientConfig struct {
	HelperPath          string  `json:"helperPath"`
	Cwd                 string  `json:"cwd"`
	TimeoutMs           float64 `json:"timeoutMs"`
	ConnectTimeoutMs    float64 `json:"connectTimeoutMs"`
	ScreenshotTimeoutMs float64 `json:"screenshotTimeoutMs"`
	AxTimeoutMs         float64 `json:"axTimeoutMs"`
	MaxRequestBytes     float64 `json:"maxRequestBytes"`
	MaxResponseBytes    float64 `json:"maxResponseBytes"`
	GraceMs             float64 `json:"graceMs"`
	TextEventIntervalMs float64 `json:"textEventIntervalMs"`
	MaxClickHoldMs      float64 `json:"maxClickHoldMs"`
}

// NativeChannel is one Agent's ordered connection to native operations and
// cleanup acknowledgement (DSH `{stdin, stdout, done, close, waitForClose}`).
//
// Stdout is read until it fails: io.EOF is the stream's end (NATIVE_EOF),
// another error a read failure (NATIVE_IO; a *NativeError is preserved as
// the platform's diagnostic). A Stdin write error invalidates the
// connection the same way. Done is closed when the connection ends; Err is
// then nil for an orderly exit (NATIVE_EXITED) or the failure. Stdin and
// Stdout are closed when they implement io.Closer after WaitForClose.
type NativeChannel interface {
	Stdin() io.Writer
	Stdout() io.Reader
	Done() <-chan struct{}
	Err() error
	// Close stops writes and releases this connection's native state.
	Close()
	// WaitForClose returns after the connection and its owned startup
	// processes close.
	WaitForClose() error
}

// NativeChannelFactory opens the platform connection with the configured
// resource bounds. owner is the provider context whose `subprocess` service
// starts and cleans up managed processes.
type NativeChannelFactory func(owner cordis.Context, config NativeClientConfig) (NativeChannel, error)

const screenshotPrefix = "[cua-screenshot] "

var screenshotDiagnostic = zObject(
	"requestId", zStr(), "stage", zStr(), "elapsedMs", zNum().Nonnegative(), "errorCode", zOptional(zStr()),
)

var wireReply = zUnion(
	zObject("id", zStr(), "result", zJSON()).Strict(),
	zObject("id", zStr(), "error", zObject("code", zStr().Min(1), "message", zStr()).Strict()).Strict(),
	screenshotDiagnostic.Extend("type", zLit("diagnostic")),
)

type activeKind int

const (
	kindRequest activeKind = iota
	kindCleanup
)

type activeOperation struct {
	kind   activeKind
	id     string
	done   chan struct{}
	result json.RawMessage
	err    error
	cancel func()
	// diagnostics is the screenshot diagnostic snapshot taken when the
	// operation settles, before a following dispatch resets the buffer.
	diagnostics string
}

func (a *activeOperation) resolve(result json.RawMessage) {
	select {
	case <-a.done:
	default:
		a.result = result
		close(a.done)
	}
}

func (a *activeOperation) reject(err error) {
	select {
	case <-a.done:
	default:
		a.err = err
		close(a.done)
	}
}

// pendingFrame is one queued stdin frame.
type pendingFrame struct {
	data []byte
	// fail is the transport failure for a write error.
	fail func(err error) *NativeError
}

// once is a settle-once future.
type once struct {
	done chan struct{}
	err  error
}

// NativeClient is one Agent's connection and its native handles; other
// Agents use independent connections.
type NativeClient struct {
	handle           NativeChannel
	config           NativeClientConfig
	reportDiagnostic func(message string)

	mu                  sync.Mutex
	chunks              [][]byte
	bufferedBytes       int
	failure             *NativeError
	disposal            *once
	transportClosed     *once
	cleanups            map[*cleanupRegistration]bool
	cleanupOrder        []*cleanupRegistration
	diagnostics         []string
	diagnosticBytes     int
	discardedDiagnostic bool
	active              *activeOperation
	closeCalled         bool

	writes     []pendingFrame
	writeReady *sync.Cond
	writerDone bool
}

type cleanupRegistration struct {
	run func(canRequest bool) error
}

// NewNativeClient opens one Agent's connection. owner is the provider
// context (its `subprocess` service); reportDiagnostic is an optional Host
// diagnostic sink that never receives captured content.
func NewNativeClient(owner cordis.Context, config NativeClientConfig, createChannel NativeChannelFactory, reportDiagnostic func(message string)) (*NativeClient, error) {
	handle, err := createChannel(owner, config)
	if err != nil {
		return nil, err
	}
	c := &NativeClient{handle: handle, config: config, reportDiagnostic: reportDiagnostic, cleanups: map[*cleanupRegistration]bool{}}
	c.writeReady = sync.NewCond(&c.mu)
	go c.readLoop()
	go c.writeLoop()
	go func() {
		<-handle.Done()
		if err := handle.Err(); err != nil {
			c.fail(connectionFailure("NATIVE_EXITED", "Native connection failed", err))
		} else {
			c.fail(NewNativeError("NATIVE_EXITED", "Native connection closed; acquire fresh application handles", nil))
		}
	}()
	return c, nil
}

func (c *NativeClient) readLoop() {
	stdout := c.handle.Stdout()
	buffer := make([]byte, 64*1024)
	for {
		n, err := stdout.Read(buffer)
		if n > 0 {
			chunk := append([]byte(nil), buffer[:n]...)
			c.receive(chunk)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.fail(NewNativeError("NATIVE_EOF", "Native connection ended; acquire fresh application handles", nil))
			} else {
				c.fail(connectionFailure("NATIVE_IO", "Native connection failed: "+err.Error(), err))
			}
			return
		}
	}
}

func (c *NativeClient) writeLoop() {
	stdin := c.handle.Stdin()
	for {
		c.mu.Lock()
		for len(c.writes) == 0 && !c.writerDone {
			c.writeReady.Wait()
		}
		if len(c.writes) == 0 && c.writerDone {
			c.mu.Unlock()
			return
		}
		frame := c.writes[0]
		c.writes = c.writes[1:]
		c.mu.Unlock()
		if _, err := stdin.Write(frame.data); err != nil {
			c.fail(frame.fail(err))
		}
	}
}

// enqueueLocked queues one frame; c.mu is held.
func (c *NativeClient) enqueueLocked(frame pendingFrame) {
	if c.writerDone {
		return
	}
	c.writes = append(c.writes, frame)
	c.writeReady.Signal()
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Request sends one operation after any active native cleanup acknowledges
// completion. Native refusals preserve this connection; transport failures
// invalidate its handles. signal cancels this request; the connection
// survives when native cleanup acknowledges it. callID is the logged tool
// invocation ID ("" = a fresh UUID).
func (c *NativeClient) Request(signal context.Context, method string, params map[string]any, callID string) (json.RawMessage, error) {
	if signal == nil {
		signal = context.Background()
	}
	for {
		c.mu.Lock()
		active := c.active
		c.mu.Unlock()
		if signal.Err() != nil || active == nil || active.kind != kindCleanup {
			break
		}
		select {
		case <-active.done:
			// DSH awaits the cleanup's outcome: its rejection refuses this
			// waiting request too.
			if active.err != nil {
				return nil, active.err
			}
		case <-signal.Done():
		}
	}
	if signal.Err() != nil {
		return nil, NewNativeError("NATIVE_CANCELLED", "Operation was cancelled before dispatch", nil)
	}
	if c.Disposed() {
		_ = c.Dispose()
		c.mu.Lock()
		failure := c.failure
		c.mu.Unlock()
		var cause error
		if failure != nil {
			cause = failure
		}
		return nil, NewNativeError("NATIVE_CLOSED", "Helper is closed; acquire fresh application handles", cause)
	}
	return c.send(kindRequest, method, params, signal, callID)
}

func elapsedMs(started time.Time) float64 {
	return float64(time.Since(started).Nanoseconds()) / 1e6
}

func (c *NativeClient) send(kind activeKind, method string, params map[string]any, signal context.Context, callID string) (result json.RawMessage, err error) {
	c.mu.Lock()
	for {
		if c.failure != nil {
			failure := c.failure
			c.mu.Unlock()
			return nil, failure
		}
		if c.active == nil {
			break
		}
		if kind != kindCleanup {
			c.mu.Unlock()
			return nil, NewNativeError("NATIVE_BUSY", "Await native operations sequentially", nil)
		}
		// Concurrent cleanups (Dispose runs registrations in parallel
		// goroutines) queue here; DSH's single-threaded admission never
		// lets one observe another's dispatch between its wait and send.
		active := c.active
		c.mu.Unlock()
		<-active.done
		c.mu.Lock()
	}
	id := callID
	if id == "" {
		id = randomUUID()
	}
	capture := method == "screenshot"
	c.diagnostics = nil
	c.diagnosticBytes = 0
	c.discardedDiagnostic = false
	started := time.Now()
	if params == nil {
		params = map[string]any{}
	}
	frame, encodeErr := encodeFrame(newObject("id", id, "method", method, "params", fromPlain(params)))
	if encodeErr != nil {
		c.mu.Unlock()
		return nil, encodeErr
	}
	if float64(len(frame)) > c.config.MaxRequestBytes {
		limit := NewNativeError("NATIVE_REQUEST_LIMIT", "Request exceeded the configured byte limit before dispatch", nil)
		closeNow := false
		if kind == kindCleanup {
			closeNow = c.failLocked(limit)
		}
		c.mu.Unlock()
		if closeNow {
			c.handle.Close()
		}
		return nil, limit
	}
	active := &activeOperation{kind: kind, id: id, done: make(chan struct{})}
	var interruption *NativeError
	var cancellationTimer *time.Timer
	interrupt := func(reason *NativeError) {
		c.mu.Lock()
		if interruption != nil || c.active == nil || c.active.id != id {
			c.mu.Unlock()
			return
		}
		if kind == kindCleanup {
			closeNow := c.failLocked(reason)
			c.mu.Unlock()
			if closeNow {
				c.handle.Close()
			}
			return
		}
		interruption = reason
		grace := time.Duration(c.config.GraceMs * float64(time.Millisecond))
		cancellationTimer = time.AfterFunc(grace, func() {
			c.fail(NewNativeError("NATIVE_CLEANUP", "Native operation did not acknowledge cancellation; acquire fresh application handles", reason))
		})
		cancel, _ := encodeFrame(newObject("type", "cancel", "id", id))
		c.enqueueLocked(pendingFrame{data: cancel, fail: func(err error) *NativeError {
			return connectionFailure("NATIVE_IO", "Sending native cancellation failed", err)
		}})
		c.mu.Unlock()
	}
	abort := func() {
		interrupt(NewNativeError("NATIVE_CANCELLED", "Operation cancelled; inspect fresh state before retrying input", nil))
	}
	if kind == kindRequest {
		active.cancel = abort
	}
	c.active = active
	timeoutMs := c.config.TimeoutMs
	if capture {
		timeoutMs = min(c.config.TimeoutMs, c.config.ScreenshotTimeoutMs)
	}
	c.enqueueLocked(pendingFrame{data: frame, fail: func(err error) *NativeError {
		return connectionFailure("NATIVE_IO", "Writing a helper request failed", err)
	}})
	c.mu.Unlock()
	stopSignal := context.AfterFunc(signal, abort)
	timer := time.AfterFunc(time.Duration(timeoutMs*float64(time.Millisecond)), func() {
		interrupt(NewNativeError("NATIVE_TIMEOUT", fmt.Sprintf("Operation exceeded %sms", jsNumber(timeoutMs)), nil))
	})
	if capture {
		c.diagnostic(screenshotPrefix + stringifyJS(newObject("requestId", id, "stage", "host.dispatch", "elapsedMs", 0.0)))
	}
	diagnostics := ""
	defer func() {
		if capture {
			if diagnostics != "" {
				c.diagnostic(diagnostics)
			}
			c.diagnostic(screenshotPrefix + stringifyJS(newObject("requestId", id, "stage", "host.settled", "elapsedMs", elapsedMs(started))))
		}
	}()
	operationErr := func() error {
		defer func() {
			timer.Stop()
			stopSignal()
			c.mu.Lock()
			if cancellationTimer != nil {
				cancellationTimer.Stop()
			}
			c.mu.Unlock()
			if capture {
				diagnostics = active.diagnostics
			}
		}()
		<-active.done
		c.mu.Lock()
		failure := c.failure
		interrupted := interruption
		c.mu.Unlock()
		if active.err != nil {
			return active.err
		}
		if failure != nil {
			return failure
		}
		if interrupted != nil {
			return interrupted
		}
		result = active.result
		if capture {
			c.diagnostic(screenshotPrefix + stringifyJS(newObject("requestId", id, "stage", "host.reply", "elapsedMs", elapsedMs(started))))
		}
		return nil
	}()
	if operationErr == nil {
		return result, nil
	}
	c.mu.Lock()
	failure := operationErr
	if interruption != nil && c.failure == nil {
		failure = interruption
	}
	c.mu.Unlock()
	if capture && diagnostics != "" {
		if native, ok := AsNativeError(failure); ok {
			native.Message += "\nScreenshot diagnostics:\n" + diagnostics
		}
	}
	if kind == kindCleanup {
		c.fail(connectionFailure("NATIVE_CLEANUP", "Native resource cleanup failed; acquire fresh application handles", failure))
		return nil, rejectAfterCleanup(failure, c.waitForTransportClose())
	}
	if c.Disposed() {
		return nil, rejectAfterCleanup(failure, c.Dispose())
	}
	return nil, failure
}

func encodeFrame(value *jsonObject) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeJS(&buf, value); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// RequestCleanup dispatches cleanup after any active request acknowledges
// completion or cancellation. Available during graceful disposal. A refusal
// or timeout invalidates the connection; cleanup awaits its closure before
// returning. Distinct operation and close failures are aggregated.
func (c *NativeClient) RequestCleanup(method string, params map[string]any) (json.RawMessage, error) {
	result, err := func() (json.RawMessage, error) {
		for {
			c.mu.Lock()
			active := c.active
			c.mu.Unlock()
			if active == nil {
				break
			}
			<-active.done
		}
		return c.send(kindCleanup, method, params, context.Background(), "")
	}()
	if err == nil {
		return result, nil
	}
	c.fail(connectionFailure("NATIVE_CLEANUP", "Native resource cleanup failed; acquire fresh application handles", err))
	return nil, rejectAfterCleanup(err, c.waitForTransportClose())
}

// rejectAfterCleanup awaits owned cleanup while retaining the operation's
// original failure.
func rejectAfterCleanup(original error, cleanup error) error {
	if cleanup != nil {
		return combineFailures(original, cleanup)
	}
	return original
}

// RegisterCleanup registers resource cleanup before graceful connection
// closure. cleanup stops resource admission and releases native state
// through RequestCleanup; canRequest is false after forced closure, when
// only local cleanup is possible. Never call Request or Dispose from it. It
// returns the removal for after the resource's normal cleanup settles, and
// fails with NATIVE_CLOSED when the connection failed or disposal began.
func (c *NativeClient) RegisterCleanup(cleanup func(canRequest bool) error) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != nil || c.disposal != nil {
		var cause error
		if c.failure != nil {
			cause = c.failure
		}
		return nil, NewNativeError("NATIVE_CLOSED", "Cannot register cleanup on a closing helper", cause)
	}
	registration := &cleanupRegistration{run: cleanup}
	c.cleanups[registration] = true
	c.cleanupOrder = append(c.cleanupOrder, registration)
	return func() {
		c.mu.Lock()
		delete(c.cleanups, registration)
		c.mu.Unlock()
	}, nil
}

// screenshotDiagnosticsLocked renders the retained records; c.mu is held.
func (c *NativeClient) screenshotDiagnosticsLocked() string {
	records := append([]string(nil), c.diagnostics...)
	if c.discardedDiagnostic {
		records = append([]string{"[Earlier screenshot diagnostic records were discarded from the bounded diagnostic buffer.]"}, records...)
	}
	out := ""
	for i, record := range records {
		if i > 0 {
			out += "\n"
		}
		out += record
	}
	return out
}

// retainDiagnosticLocked keeps one helper diagnostic for the active request.
func (c *NativeClient) retainDiagnosticLocked(value *jsonObject) {
	requestID, _ := value.Get("requestId")
	if c.active == nil || requestID != c.active.id {
		return
	}
	parsed, issues := screenshotDiagnostic.parse(value, nil)
	if len(issues) > 0 {
		return
	}
	line := screenshotPrefix + stringifyJS(parsed)
	c.diagnostics = append(c.diagnostics, line)
	c.diagnosticBytes += len(line)
	for c.diagnosticBytes > 8192 && len(c.diagnostics) > 0 {
		discarded := c.diagnostics[0]
		c.diagnostics = c.diagnostics[1:]
		c.diagnosticBytes -= len(discarded)
		c.discardedDiagnostic = true
	}
}

func (c *NativeClient) diagnostic(message string) {
	if c.reportDiagnostic == nil {
		return
	}
	// Diagnostic consumers must not replace the native result or prevent
	// process cleanup.
	defer func() { _ = recover() }()
	c.reportDiagnostic(message)
}

// Disposed reports whether this connection rejects new operations because it
// failed or is closing.
func (c *NativeClient) Disposed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failure != nil || c.disposal != nil
}

// Invalidate invalidates this Agent's handles and closes its connection;
// await Dispose for native cleanup.
func (c *NativeClient) Invalidate() {
	c.fail(NewNativeError("NATIVE_DISPOSED", "Helper disposed", nil))
}

// Dispose stops new operations, settles registered resources, and awaits
// connection closure even when cleanup fails. Every caller joins the same
// disposal.
func (c *NativeClient) Dispose() error {
	c.mu.Lock()
	if c.disposal != nil {
		disposal := c.disposal
		c.mu.Unlock()
		<-disposal.done
		return disposal.err
	}
	disposal := &once{done: make(chan struct{})}
	c.disposal = disposal
	var cancel func()
	if c.active != nil {
		cancel = c.active.cancel
	}
	canRequest := c.failure == nil
	var cleanups []*cleanupRegistration
	for _, registration := range c.cleanupOrder {
		if c.cleanups[registration] {
			cleanups = append(cleanups, registration)
		}
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	results := make([]error, len(cleanups))
	var wg sync.WaitGroup
	for i, registration := range cleanups {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					results[i] = fmt.Errorf("%v", r)
				}
			}()
			results[i] = registration.run(canRequest)
		}()
	}
	wg.Wait()
	c.mu.Lock()
	c.cleanups = map[*cleanupRegistration]bool{}
	c.cleanupOrder = nil
	c.mu.Unlock()
	var errs []error
	seen := map[error]bool{}
	for _, err := range results {
		if err != nil && !seen[err] {
			seen[err] = true
			errs = append(errs, err)
		}
	}
	c.Invalidate()
	if err := c.waitForTransportClose(); err != nil && !seen[err] {
		errs = append(errs, err)
	}
	var result error
	for i, err := range errs {
		if i == 0 {
			result = err
		} else {
			result = combineFailures(result, err)
		}
	}
	disposal.err = result
	close(disposal.done)
	return result
}

// waitForTransportClose joins transport closure without invoking resource
// callbacks or waiting on their disposal.
func (c *NativeClient) waitForTransportClose() error {
	c.mu.Lock()
	if c.transportClosed != nil {
		closed := c.transportClosed
		c.mu.Unlock()
		<-closed.done
		return closed.err
	}
	closed := &once{done: make(chan struct{})}
	c.transportClosed = closed
	c.mu.Unlock()
	err := c.handle.WaitForClose()
	c.mu.Lock()
	c.writerDone = true
	c.writes = nil
	c.writeReady.Broadcast()
	c.mu.Unlock()
	if closer, ok := c.handle.Stdout().(io.Closer); ok {
		_ = closer.Close()
	}
	if closer, ok := c.handle.Stdin().(io.Closer); ok {
		_ = closer.Close()
	}
	closed.err = err
	close(closed.done)
	return err
}

// fail invalidates the connection with its first failure.
func (c *NativeClient) fail(err *NativeError) {
	c.mu.Lock()
	closeNow := c.failLocked(err)
	c.mu.Unlock()
	if closeNow {
		c.handle.Close()
	}
}

// failLocked records the failure; it reports whether the caller must close
// the channel after unlocking.
func (c *NativeClient) failLocked(err *NativeError) bool {
	if c.failure != nil {
		return false
	}
	c.failure = err
	c.chunks = nil
	c.bufferedBytes = 0
	if c.active != nil {
		c.active.diagnostics = c.screenshotDiagnosticsLocked()
		c.active.reject(err)
		c.active = nil
	}
	if c.closeCalled {
		return false
	}
	c.closeCalled = true
	return true
}

func (c *NativeClient) receive(chunk []byte) {
	c.mu.Lock()
	closeNow := false
	offset := 0
	for offset < len(chunk) && c.failure == nil {
		newline := bytes.IndexByte(chunk[offset:], '\n')
		end := len(chunk)
		if newline >= 0 {
			end = offset + newline + 1
		}
		piece := chunk[offset:end]
		if float64(c.bufferedBytes+len(piece)) > c.config.MaxResponseBytes {
			closeNow = c.failLocked(NewNativeError("NATIVE_RESPONSE_LIMIT", "Helper response exceeded the configured byte limit", nil))
			break
		}
		c.chunks = append(c.chunks, piece)
		c.bufferedBytes += len(piece)
		if newline >= 0 {
			if c.receiveFrameLocked() {
				closeNow = true
			}
		}
		offset = end
	}
	c.mu.Unlock()
	if closeNow {
		c.handle.Close()
	}
}

// receiveFrameLocked handles one complete frame; it reports whether the
// channel must be closed.
func (c *NativeClient) receiveFrameLocked() bool {
	frame := bytes.Join(c.chunks, nil)
	protocolErr := func(cause error) bool {
		return c.failLocked(NewNativeError("NATIVE_PROTOCOL", "Helper returned an invalid response; acquire fresh application handles", cause))
	}
	line := frame[:len(frame)-1]
	if !utf8.Valid(line) {
		return protocolErr(errors.New("The encoded data was not valid for encoding utf-8"))
	}
	decoded, err := decodeJSON(line)
	if err != nil {
		return protocolErr(err)
	}
	parsed, issues := wireReply.parse(decoded, nil)
	if len(issues) > 0 {
		return protocolErr(&ZodError{Issues: issues})
	}
	c.chunks = nil
	c.bufferedBytes = 0
	reply := parsed.(*jsonObject)
	if reply.Has("type") {
		c.retainDiagnosticLocked(reply)
		return false
	}
	active := c.active
	id, _ := reply.Get("id")
	if active == nil || id != active.id {
		return protocolErr(errors.New("Helper reply has no matching request"))
	}
	c.active = nil
	active.diagnostics = c.screenshotDiagnosticsLocked()
	if failure, ok := reply.Get("error"); ok {
		object := failure.(*jsonObject)
		code, _ := object.Get("code")
		message, _ := object.Get("message")
		native := NewNativeError(code.(string), message.(string), nil)
		closeNow := false
		if active.kind == kindCleanup || code == "NATIVE_RESPONSE_LIMIT" {
			closeNow = c.failLocked(native)
		}
		active.reject(native)
		return closeNow
	}
	value, _ := reply.Get("result")
	active.resolve(json.RawMessage(stringifyJS(value)))
	return false
}
