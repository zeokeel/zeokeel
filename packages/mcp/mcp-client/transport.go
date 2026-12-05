// Port of DSH packages/mcp/mcp-client/src/transport.ts: the transport factory
// (stdio child process with credential scrubbing, or Streamable HTTP), plus
// the Transport seam that stands in for @modelcontextprotocol/client's
// transport interface.

package mcpclient

import (
	"context"
	"sync"

	subprocess "github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// observers holds the callbacks one transport reports through.
//
// A transport's owner wires them before Start, but the wiring is not private to
// that goroutine: a supervisor closes the generation while the connect
// goroutine is still inside `client.connect`, so `onClose` is installed while
// another goroutine may already be emitting closure (Close -> emitClose). Every
// field is therefore mutex-guarded, and each emit takes a snapshot and calls it
// after releasing the lock: an observer re-enters the transport (onClose closes
// the client, which may close the transport again), so the lock must never be
// held across the call.
type observers struct {
	mu      sync.RWMutex
	message func([]byte)
	diag    func(string)
	failure func(error)

	// closed is the closure observer; closureFired records that closure was
	// emitted, and closureDelivered that the observer now installed has seen
	// it. Together they give the DSH invariant: closure is emitted once, and
	// every observer installed for it is told exactly once -- including one
	// installed after the emission (the connect path wires `onClose` while a
	// concurrent Close may already have emitted).
	closed           func()
	closureFired     bool
	closureDelivered bool
}

// setMessage installs the incoming-frame receiver.
func (o *observers) setMessage(receiver func([]byte)) {
	o.mu.Lock()
	o.message = receiver
	o.mu.Unlock()
}

// messageSnapshot returns the current frame receiver.
func (o *observers) messageSnapshot() func([]byte) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.message
}

// setDiag installs the stderr diagnostics observer.
func (o *observers) setDiag(observer func(string)) {
	o.mu.Lock()
	o.diag = observer
	o.mu.Unlock()
}

// diagSnapshot returns the current diagnostics observer.
func (o *observers) diagSnapshot() func(string) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.diag
}

// setClosed installs the closure observer and returns the pending delivery when
// closure was already emitted before the installation.
func (o *observers) setClosed(observer func()) func() {
	o.mu.Lock()
	o.closed = observer
	o.closureDelivered = false
	pending := o.claimClosure()
	o.mu.Unlock()
	return pending
}

// takeClosed marks closure emitted and returns the observer to notify, or nil
// when closure was already emitted (it is emitted once).
func (o *observers) takeClosed() func() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closureFired {
		return nil
	}
	o.closureFired = true
	return o.claimClosure()
}

// claimClosure returns the installed observer when it has not seen closure yet.
// The caller holds mu.
func (o *observers) claimClosure() func() {
	if !o.closureFired || o.closureDelivered {
		return nil
	}
	o.closureDelivered = true
	return o.closed
}

// setFailure installs the failure observer.
func (o *observers) setFailure(observer func(error)) {
	o.mu.Lock()
	o.failure = observer
	o.mu.Unlock()
}

// failureSnapshot returns the current failure observer.
func (o *observers) failureSnapshot() func(error) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.failure
}

// Transport is one unstarted MCP transport.
type Transport interface {
	// Start opens the transport; it must observe ctx cancellation.
	Start(ctx context.Context) error
	// Send writes one JSON-RPC frame.
	Send(ctx context.Context, frame []byte) error
	// Close()s the transport and releases its process/socket.
	Close() error
	// SessionID is the Streamable HTTP session id ("" for stdio).
	SessionID() string
	// SetProtocolVersion records the negotiated revision (sent as the
	// `MCP-Protocol-Version` header by HTTP transports).
	SetProtocolVersion(version string)
	// OnMessage installs the incoming-frame receiver.
	OnMessage(receiver func([]byte))
	// OnClose installs the closure observer.
	OnClose(observer func())
	// OnError installs the failure observer.
	OnError(observer func(error))
}

// buildChildEnv is the subprocess seam's scrubbed parent env (credential-shaped
// and stale `DSH_*` names dropped) plus the config's explicit env.
func buildChildEnv(extra map[string]string) map[string]string {
	env := subprocess.ScrubbedParentEnv()
	for key, value := range extra {
		env[key] = value
	}
	return env
}

// createTransport builds the transport the resolved config selects.
func createTransport(config Config, send func(ctx context.Context, req *httpRequest) (*httpResponse, error)) (Transport, error) {
	switch config.Transport {
	case TransportStdio:
		return newStdioTransport(config.Command, config.Args, buildChildEnv(config.Env), config.Cwd), nil
	case TransportHTTP:
		return newHTTPTransport(config.URL, config.Headers, send), nil
	}
	return nil, config.requireTransport()
}
