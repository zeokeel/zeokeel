// Port of DSH packages/experimental/liveshare/src/host/relay-h2-idle.ts.
//
// Consume the HTTP client's idle-session teardown for Relay requests only.
//
// DSH patches an undici diagnostics-channel listener because undici reports an
// idle HTTP/2 close as `InformationalError('socket idle timeout')` on a socket
// no request owns, which would otherwise reach the fail-loud process handler.
// Go's net/http closes idle HTTP/2 connections without surfacing them: an idle
// session teardown is never an error a caller sees, and a request on a closed
// connection is transparently retried on a new one. So the scope marker is
// unnecessary here and `RunRelayH2Scoped` is the identity function; the
// classification helper is kept because tests and logs name the event.

package liveshare

import (
	"errors"
	"strings"
	"sync"
)

// relayH2GuardArmed records whether the (no-op) guard was armed, so a test can
// observe that the module's single arm step is idempotent.
var (
	relayH2GuardMu    sync.Mutex
	relayH2GuardArmed bool
)

// RunRelayH2Scoped runs one Relay request inside the guard's scope.
//
// Go's transport owns idle-teardown failures internally, so the scope carries
// nothing and the operation runs unchanged.
func RunRelayH2Scoped(operation func() error) error { return operation() }

// IsRelayH2IdleTimeout reports whether a value is the HTTP client's idle
// HTTP/2 timeout notification, keeping the DSH predicate available to
// diagnostics.
func IsRelayH2IdleTimeout(err error) bool {
	if err == nil {
		return false
	}
	var candidate interface {
		Name() string
		Code() string
	}
	if !errors.As(err, &candidate) {
		message := err.Error()
		return strings.Contains(message, "socket idle timeout")
	}
	return candidate.Name() == "InformationalError" && candidate.Code() == "UND_ERR_INFO" &&
		strings.Contains(err.Error(), "socket idle timeout")
}

// ArmRelayH2Guard installs the guard once. Go needs no listener; the call is
// kept so the transport construction reads exactly as DSH's does.
func ArmRelayH2Guard() {
	relayH2GuardMu.Lock()
	relayH2GuardArmed = true
	relayH2GuardMu.Unlock()
}

// relayH2GuardWasArmed reports the arm state for tests.
func relayH2GuardWasArmed() bool {
	relayH2GuardMu.Lock()
	defer relayH2GuardMu.Unlock()
	return relayH2GuardArmed
}
