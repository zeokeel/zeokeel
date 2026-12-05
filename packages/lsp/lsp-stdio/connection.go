// Port of DSH packages/lsp/lsp-stdio/src/connection.ts.
//
// A JSON-RPC endpoint over one language server spawned through the subprocess
// capability. Owns id correlation, outbound requests/notifications, and
// inbound server→client requests: it answers `workspace/configuration` from
// static config, and rejects `workspace/applyEdit` (this host never applies
// edits or runs commands). It caps stderr, surfaces framing/decoder failures
// as a fatal close, and exposes managed-range termination through the handle
// so the instance owns teardown; platform mechanics live in the subprocess
// Service Provider.

package lspstdio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ConnectionSpec is how to launch the server and answer its config requests.
type ConnectionSpec struct {
	// Command is the resolved absolute executable path (no shell).
	Command string
	// Args are passed to the executable.
	Args []string
	// Cwd is the child's working directory (the canonical workspace).
	Cwd string
	// Env holds explicit child environment overrides; the subprocess provider
	// owns its ambient scrub.
	Env map[string]string
	// MaxMessageBytes is the largest single framed message accepted from the server.
	MaxMessageBytes int
	// MaxStderrBytes is the largest stderr tail retained for diagnostics.
	MaxStderrBytes int
	// KillGraceMs is the subprocess spec's graceMs.
	KillGraceMs int
	// Configuration is the static answer to every `workspace/configuration` item.
	Configuration any
}

// ConnectionWriter writes one JSON-RPC message to the child stdin; tests
// inject failures without relying on OS pipe races.
type ConnectionWriter func(stdin io.Writer, message any) error

// ConnectionSpawner spawns one subprocess for this connection (the provider
// passes `ctx.subprocess.spawn`).
type ConnectionSpawner func(spec subprocess.SpawnSpec) (subprocess.Handle, error)

func writeConnectionMessage(stdin io.Writer, message any) error {
	framed, err := EncodeMessage(message)
	if err != nil {
		return err
	}
	_, err = stdin.Write(framed)
	return err
}

// Wire envelopes in DSH field order.
type requestFrame struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type notificationFrame struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type resultFrame struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Result  any    `json:"result"`
}

type errorFrame struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id"`
	Error   responseErrObj `json:"error"`
}

type responseErrObj struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type pendingRequest struct {
	method string
	result *future
}

type writeJob struct {
	message any
	result  *future
}

// LspConnection is a live JSON-RPC endpoint bound to one child process.
// Request and write failures are LspErrors: `LSP_SERVER_EXITED` when the
// process exits or its stdin fails, `LSP_SPAWN_FAILED` when the subprocess
// provider fails to start or run it (a provider HarnessError keeps its own
// identity), `LSP_PROTOCOL_ERROR` or `LSP_MESSAGE_TOO_LARGE` when its stdout
// breaks framing, and `LSP_SERVER_ERROR` when it answers a request with a
// JSON-RPC error.
type LspConnection struct {
	handle          subprocess.Handle
	stdin           io.Writer
	decoder         *MessageDecoder
	onServerRequest func(method string, params any) (any, error)
	writer          ConnectionWriter

	mu            sync.Mutex
	pending       map[int]*pendingRequest
	nextID        int
	closeReason   error
	launchFailure error
	writes        []writeJob
	wake          chan struct{}

	// closedCh is closed once the process has fully exited.
	closedCh chan struct{}
}

// NewLspConnection spawns the server and starts its protocol pumps.
// onServerRequest answers a server→client request (an error sends an error
// response); writer may be nil for the default framed writer.
func NewLspConnection(spec ConnectionSpec, spawner ConnectionSpawner, onServerRequest func(method string, params any) (any, error), writer ConnectionWriter) *LspConnection {
	if writer == nil {
		writer = writeConnectionMessage
	}
	c := &LspConnection{
		decoder:         NewMessageDecoder(spec.MaxMessageBytes),
		onServerRequest: onServerRequest,
		writer:          writer,
		pending:         map[int]*pendingRequest{},
		nextID:          1,
		wake:            make(chan struct{}, 1),
		closedCh:        make(chan struct{}),
	}
	env := make(map[string]*string, len(spec.Env))
	for key, value := range spec.Env {
		env[key] = subprocess.Str(value)
	}
	// stdin/stdout are piped protocol streams this endpoint frames itself;
	// stderr is a collected diagnostic tail (no spill — the bounded tail IS
	// the contract). The seam owns managed-range signalling and observation.
	handle, err := spawner(subprocess.SpawnSpec{
		Argv: append([]string{spec.Command}, spec.Args...),
		Cwd:  spec.Cwd,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: int64(spec.MaxStderrBytes)}),
		},
		GraceMs: float64(spec.KillGraceMs),
		// The seam merges explicit config entries after its ambient scrub, so a
		// configured credential or DSH_* fact reaches the child deliberately.
		Env: env,
	})
	if err != nil {
		// Go spawn is synchronous: a spawn failure is DSH's rejected `done`.
		handle = &failedHandle{err: err}
	}
	if handle.Stdin() == nil || handle.Stdout() == nil {
		panic("lsp-stdio: subprocess implementation dropped a piped protocol stream")
	}
	c.handle = handle
	c.stdin = handle.Stdin()
	go c.watchDone()
	go c.pumpWrites()
	go c.pumpStdout(handle.Stdout())
	return c
}

func (c *LspConnection) watchDone() {
	_, err := c.handle.Done()
	if err != nil {
		// A spawn-level failure never produces a close event; the rejection is
		// the fatal cause and the close boundary at once.
		failure := spawnFailure(err)
		c.mu.Lock()
		c.launchFailure = failure
		c.mu.Unlock()
		c.fail(failure)
	}
	c.mu.Lock()
	reason := c.closeReason
	c.mu.Unlock()
	if reason == nil {
		reason = lsp.NewLspError(c.exitMessage(), "LSP_SERVER_EXITED", nil)
	}
	// Record the reason so any request issued AFTER close rejects immediately
	// instead of hanging (a closed process sends no further responses).
	c.mu.Lock()
	c.closeReason = reason
	c.mu.Unlock()
	c.failAll(reason)
	close(c.closedCh)
	c.signalWriter()
}

// Closed is closed once the process has fully exited; the instance awaits it
// during teardown.
func (c *LspConnection) Closed() <-chan struct{} { return c.closedCh }

// StderrTail is the retained stderr tail, for diagnostics on a failed server.
func (c *LspConnection) StderrTail() string {
	reader := c.handle.Collected().Stderr
	if reader == nil {
		return ""
	}
	return reader.ReadFromByte(0).Text
}

// Failed reports whether the transport has failed even if the child close
// event has not arrived yet.
func (c *LspConnection) Failed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeReason != nil
}

// FailedWith reports whether err is this connection's retained fatal
// transport cause.
func (c *LspConnection) FailedWith(err error) bool {
	if err == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeReason == err || (c.launchFailure != nil && c.launchFailure == err)
}

// SettledFailure reports a transport failure by its authoritative cause once
// the process has settled: a launch failure supersedes the stdin failure it
// causes.
func (c *LspConnection) SettledFailure(err error) error {
	c.mu.Lock()
	launch := c.launchFailure
	c.mu.Unlock()
	if launch != nil && c.FailedWith(err) {
		return launch
	}
	return err
}

// Request sends a request; the returned future settles with the response
// result, or rejects on an error response, write failure, or close.
func (c *LspConnection) Request(method string, params any) *future {
	result := newFuture()
	c.mu.Lock()
	id := c.nextID
	c.nextID++
	if c.closeReason != nil {
		reason := c.closeReason
		c.mu.Unlock()
		result.settle(nil, reason)
		return result
	}
	c.pending[id] = &pendingRequest{method: method, result: result}
	c.mu.Unlock()
	// write() records failures on the connection and rejects every pending request.
	c.write(requestFrame{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	return result
}

// Notify sends a notification; the future settles when it has been written.
func (c *LspConnection) Notify(method string, params any) *future {
	return c.write(notificationFrame{JSONRPC: "2.0", Method: method, Params: params})
}

// Cancel sends a best-effort `$/cancelRequest` for an in-flight request id.
func (c *LspConnection) Cancel(requestID int) {
	c.write(notificationFrame{JSONRPC: "2.0", Method: "$/cancelRequest", Params: map[string]any{"id": requestID}})
}

// PeekNextID is the id the NEXT Request will use, so the instance can pre-arm a cancel.
func (c *LspConnection) PeekNextID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nextID
}

// Terminate terminates the server's provider-managed range (idempotent).
func (c *LspConnection) Terminate() { c.handle.Terminate() }

// WaitForManagedRangeExit waits until the owned managed range is empty; it
// returns false when signal (nil = unbounded) ended first.
func (c *LspConnection) WaitForManagedRangeExit(signal context.Context) (bool, error) {
	return c.handle.WaitForExit(signal)
}

func (c *LspConnection) pumpStdout(stdout io.Reader) {
	buf := make([]byte, 64*1024)
	broken := false
	for {
		n, err := stdout.Read(buf)
		if n > 0 && !broken {
			messages, decodeErr := c.decoder.Push(buf[:n])
			for _, message := range messages {
				c.dispatch(message)
			}
			if decodeErr != nil {
				// A framing/JSON failure corrupts the stream position irrecoverably:
				// fail the instance and terminate the managed range so helper
				// processes do not outlive the leader.
				broken = true
				c.fail(decodeErr)
				c.handle.Terminate()
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *LspConnection) dispatch(message any) {
	frame, ok := message.(map[string]any)
	if !ok {
		return
	}
	id, hasID := frame["id"]
	method, isMethod := frame["method"].(string)
	_, numericID := id.(float64)
	_, stringID := id.(string)
	if isMethod && hasID && (numericID || stringID) {
		go c.handleServerRequest(id, method, frame["params"])
		return
	}
	if isMethod {
		// A server→client notification (e.g. diagnostics, logs): ignored by this MVP host.
		return
	}
	if n, ok := id.(float64); ok && n == float64(int(n)) {
		c.handleResponse(int(n), frame)
	}
}

func (c *LspConnection) handleServerRequest(id any, method string, params any) {
	result, err := c.onServerRequest(method, params)
	if err != nil {
		c.write(errorFrame{JSONRPC: "2.0", ID: id, Error: responseErrObj{Code: -32601, Message: err.Error()}})
		return
	}
	c.write(resultFrame{JSONRPC: "2.0", ID: id, Result: result})
}

func (c *LspConnection) handleResponse(id int, frame map[string]any) {
	c.mu.Lock()
	pending, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	if errObj, isObj := frame["error"].(map[string]any); isObj {
		pending.result.settle(nil, responseError(pending.method, errObj))
		return
	}
	result, present := frame["result"]
	if !present {
		result = undefined
	}
	pending.result.settle(result, nil)
}

// write enqueues one message on the FIFO writer; the future settles when the
// framed message has been written (or the write failed).
func (c *LspConnection) write(message any) *future {
	result := newFuture()
	c.mu.Lock()
	if c.closeReason != nil {
		reason := c.closeReason
		c.mu.Unlock()
		result.settle(nil, reason)
		return result
	}
	c.writes = append(c.writes, writeJob{message: message, result: result})
	c.mu.Unlock()
	c.signalWriter()
	return result
}

func (c *LspConnection) signalWriter() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// pumpWrites drains the write queue in order (Node's stream write ordering).
func (c *LspConnection) pumpWrites() {
	for {
		c.mu.Lock()
		if len(c.writes) == 0 {
			closed := c.closeReason != nil
			c.mu.Unlock()
			select {
			case <-c.closedCh:
				c.rejectQueuedWrites()
				return
			default:
			}
			if closed {
				c.rejectQueuedWrites()
			}
			select {
			case <-c.wake:
			case <-c.closedCh:
			}
			continue
		}
		job := c.writes[0]
		c.writes = c.writes[1:]
		reason := c.closeReason
		c.mu.Unlock()
		if reason != nil {
			job.result.settle(nil, reason)
			continue
		}
		if err := c.writer(c.stdin, job.message); err != nil {
			c.fail(c.stdinFailure(err))
			c.mu.Lock()
			reason := c.closeReason
			c.mu.Unlock()
			job.result.settle(nil, reason)
			continue
		}
		job.result.settle(nil, nil)
	}
}

func (c *LspConnection) rejectQueuedWrites() {
	c.mu.Lock()
	jobs := c.writes
	c.writes = nil
	reason := c.closeReason
	c.mu.Unlock()
	for _, job := range jobs {
		job.result.settle(nil, reason)
	}
}

// exitMessage is the exit-close error message, appending the retained stderr
// tail when the server wrote any.
func (c *LspConnection) exitMessage() string {
	tail := strings.TrimSpace(c.StderrTail())
	if tail == "" {
		return "language server exited"
	}
	return "language server exited; stderr: " + tail
}

// stdinFailure converts a stdin failure to `LSP_SERVER_EXITED`; a repeated
// report of the same failure reuses the first conversion.
func (c *LspConnection) stdinFailure(err error) error {
	c.mu.Lock()
	current := c.closeReason
	c.mu.Unlock()
	var lspErr *lsp.LspError
	if current != nil && errors.As(current, &lspErr) && error(lspErr) == current && lspErr.Cause == err {
		return current
	}
	return lsp.NewLspError("language server stopped accepting input: "+err.Error(), "LSP_SERVER_EXITED", err)
}

func (c *LspConnection) fail(err error) {
	c.mu.Lock()
	if c.closeReason == nil {
		c.closeReason = err
	}
	// Reject with the retained cause: a spawn failure and the stdin failure it
	// causes arrive in either order here (DSH notes the provider does not fix
	// it), and FailedWith/SettledFailure recognise only the retained cause.
	reason := c.closeReason
	c.mu.Unlock()
	c.failAll(reason)
	c.signalWriter()
}

func (c *LspConnection) failAll(err error) {
	c.mu.Lock()
	waiting := make([]*pendingRequest, 0, len(c.pending))
	for _, p := range c.pending {
		waiting = append(waiting, p)
	}
	c.pending = map[int]*pendingRequest{}
	c.mu.Unlock()
	for _, p := range waiting {
		p.result.settle(nil, err)
	}
}

// spawnFailure converts a subprocess `done` failure to `LSP_SPAWN_FAILED`; a
// provider HarnessError already carries the classification and propagates
// unchanged.
func spawnFailure(err error) error {
	if _, coded := err.(dsherror.Coded); coded {
		return err
	}
	return lsp.NewLspError("language server process failed: "+err.Error(), "LSP_SPAWN_FAILED", err)
}

// responseError converts a JSON-RPC error response, keeping its numeric code
// and message in the message.
func responseError(method string, errObj map[string]any) *lsp.LspError {
	code := ""
	if n, ok := errObj["code"].(float64); ok {
		code = " " + jsString(n)
	}
	detail := "no message"
	if message, ok := errObj["message"].(string); ok {
		detail = message
	}
	return lsp.NewLspError(fmt.Sprintf("language server rejected %s with JSON-RPC error%s: %s", method, code, detail), "LSP_SERVER_ERROR", nil)
}

// failedHandle stands in for a handle whose spawn failed synchronously.
type failedHandle struct{ err error }

type failedPipe struct{ err error }

func (p failedPipe) Write([]byte) (int, error) { return 0, p.err }
func (p failedPipe) Read([]byte) (int, error)  { return 0, io.EOF }
func (p failedPipe) Close() error              { return nil }

func (h *failedHandle) Stdin() io.WriteCloser                  { return failedPipe{h.err} }
func (h *failedHandle) Stdout() io.ReadCloser                  { return failedPipe{h.err} }
func (h *failedHandle) Stderr() io.ReadCloser                  { return nil }
func (h *failedHandle) Control() io.ReadWriteCloser            { return nil }
func (h *failedHandle) Collected() subprocess.CollectedOutputs { return subprocess.CollectedOutputs{} }
func (h *failedHandle) Done() (subprocess.Outcome, error)      { return subprocess.Outcome{}, h.err }
func (h *failedHandle) Terminate()                             {}
func (h *failedHandle) WaitForExit(context.Context) (bool, error) {
	return true, nil
}
func (h *failedHandle) Settled() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}
