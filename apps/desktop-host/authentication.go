// Port of DSH apps/desktop-host/src/authentication.ts.
//
// Receive the Desktop startup credential over the private parent channel. The
// reference implementation reads it from an Electron `child_process` IPC
// EventEmitter; Go has no such channel, so the emitter is an interface the
// caller supplies (a Unix socket, a pipe decoder, or a test double) and the
// receipt state machine below is identical.

package desktophost

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"sync"
)

// Message is one decoded value received on the private parent channel.
type Message map[string]any

// Channel is the owned parent channel: connection state, message delivery,
// and disconnect notification. DSH `AuthenticationChannel` minus Node's
// EventEmitter bookkeeping (Subscribe returns its own detach).
type Channel interface {
	// Connected reports whether the parent channel is still open.
	Connected() bool
	// Subscribe installs the message and disconnect listeners and returns the
	// function that removes them.
	Subscribe(onMessage func(Message), onDisconnect func()) (detach func())
}

// EndKind distinguishes normal parent termination from a real failure.
type EndKind string

// End kinds (DSH `DesktopAuthenticationEnd` kinds).
const (
	EndShutdown     EndKind = "shutdown"
	EndDisconnected EndKind = "disconnected"
)

// DesktopAuthenticationEnd is normal parent termination before or after
// private credential delivery.
type DesktopAuthenticationEnd struct {
	// Kind is the parent termination that ended the receipt.
	Kind EndKind
}

// Error renders the DSH message for the termination kind.
func (e *DesktopAuthenticationEnd) Error() string {
	if e.Kind == EndShutdown {
		return "Desktop authentication cancelled by shutdown"
	}
	return "Desktop authentication channel disconnected"
}

// secretPattern is the accepted credential shape: 32 random bytes in
// unpadded base64url, exactly 43 characters.
var secretPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// SecretReceipt is one private credential receipt and the lifetime of its
// parent channel (DSH `DesktopSecretReceipt`).
type SecretReceipt struct {
	// handlerMu serializes message handling, as the Node event loop does.
	handlerMu sync.Mutex
	mu        sync.Mutex
	delivered bool
	secret    string
	ended     bool
	err       error
	detach    func()
	// resolved closes when the credential is delivered; done closes when the
	// channel lifetime ends (delivery never ends it, as DSH's resolved promise
	// does not abort its signal).
	resolved chan struct{}
	done     chan struct{}
}

// ReceiveSecret installs credential receipt before the Host publishes its
// starting message.
//
// Pending receipt fails with *DesktopAuthenticationEnd for normal parent
// termination; malformed or repeated credentials remain failures.
func ReceiveSecret(channel Channel) *SecretReceipt {
	receipt := &SecretReceipt{resolved: make(chan struct{}), done: make(chan struct{})}
	receipt.detach = channel.Subscribe(receipt.receive, func() {
		receipt.finish(&DesktopAuthenticationEnd{Kind: EndDisconnected})
	})
	if !channel.Connected() {
		receipt.finish(&DesktopAuthenticationEnd{Kind: EndDisconnected})
	}
	return receipt
}

// receive handles one private channel message.
func (r *SecretReceipt) receive(message Message) {
	r.handlerMu.Lock()
	defer r.handlerMu.Unlock()
	kind, ok := message["type"].(string)
	if !ok {
		return
	}
	switch kind {
	case "shutdown":
		r.finish(&DesktopAuthenticationEnd{Kind: EndShutdown})
	case "desktop-auth":
		r.mu.Lock()
		received := r.delivered
		r.mu.Unlock()
		if received {
			r.finish(errors.New("Desktop authentication credential already received"))
			return
		}
		value, valid := parseDesktopAuth(message)
		if !valid {
			// Never echo the received value: it may be a secret in the wrong shape.
			r.finish(errors.New("Desktop authentication message is invalid"))
			return
		}
		r.mu.Lock()
		r.delivered = true
		r.secret = value
		r.mu.Unlock()
		// The listeners stay installed until the lifetime ends: a duplicate
		// credential after delivery is still a channel failure in DSH.
		close(r.resolved)
	}
}

// finish ends the lifetime with err, unless it already ended with a failure.
// A delivered credential keeps its value in Wait; only the lifetime aborts.
func (r *SecretReceipt) finish(err error) {
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	r.ended = true
	r.err = err
	detach := r.detach
	r.detach = nil
	r.mu.Unlock()
	if detach != nil {
		detach()
	}
	close(r.done)
}

// parseDesktopAuth validates the exact two-field credential message. DSH
// rejects an array, a missing or non-string secret, a secret that is not 43
// base64url characters, and any extra field.
func parseDesktopAuth(message Message) (string, bool) {
	if len(message) != 2 {
		return "", false
	}
	raw, ok := message["secret"]
	if !ok {
		return "", false
	}
	value, ok := raw.(string)
	if !ok || !secretPattern.MatchString(value) {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != value {
		return "", false
	}
	return value, true
}

// Wait blocks until the credential arrives or the receipt ends. A delivered
// credential is returned even when the channel ended afterwards, exactly as
// DSH keeps an already-resolved `secret` promise.
func (r *SecretReceipt) Wait(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-r.resolved:
	case <-r.done:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.delivered {
		return r.secret, nil
	}
	if r.err != nil {
		return "", r.err
	}
	return "", errors.New("Desktop authentication ended without a credential")
}

// Done is closed once the channel lifetime has ended: on parent termination,
// on invalid input, on a duplicate delivery, or on Dispose. Delivery alone
// does not close it.
func (r *SecretReceipt) Done() <-chan struct{} { return r.done }

// Resolved is closed once a valid credential has been delivered.
func (r *SecretReceipt) Resolved() <-chan struct{} { return r.resolved }

// Delivered reports whether a valid credential arrived (even if the lifetime
// ended afterwards).
func (r *SecretReceipt) Delivered() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.delivered
}

// Err is the terminal failure, or nil while pending or after plain delivery.
// DSH exposes it as the abort reason; callers distinguish
// *DesktopAuthenticationEnd from real failures with errors.As.
func (r *SecretReceipt) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// Aborted reports whether the lifetime ended, whatever the reason. DSH
// `signal.aborted`.
func (r *SecretReceipt) Aborted() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// Dispose removes the private listeners and ends any pending receipt.
func (r *SecretReceipt) Dispose() {
	r.finish(errors.New("Desktop authentication receiver disposed"))
}
