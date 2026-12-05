// Port of DSH packages/experimental/environment/src/types.ts.
//
// Types shared by tool authors, the host service and the daemon.

package environment

import (
	"context"
	"sync"
)

// Limits are the bounds that apply to every connection of one registry
// (DSH `EnvironmentLimits`).
type Limits struct {
	// MaxMessageBytes is the largest encoding of one message: a run's source,
	// arguments and method names, a run's result, or one `origin` call or its
	// result.
	MaxMessageBytes int
}

// Info is public environment metadata; providers keep connection settings
// private (DSH `EnvironmentInfo`).
type Info struct {
	// Handle is the stable identifier chosen by the contributing provider.
	Handle Handle
	// DisplayName is the user-facing name; it need not be unique.
	DisplayName string
}

// ExecResult is the outcome of one daemon-side child process; a non-zero exit
// is not an error (DSH `EnvironmentExecResult`).
type ExecResult struct {
	// ExitCode is the exit code; nil when a signal ended the process.
	ExitCode *int
	// Signal is the terminating signal; nil after a normal exit.
	Signal *string
	// Stdout is the complete standard output decoded as UTF-8.
	Stdout string
	// Stderr is the complete standard error decoded as UTF-8.
	Stderr string
}

// ExecOptions are the inputs of one `env.exec` call (DSH `options`).
type ExecOptions struct {
	// Cwd is the working directory; "" uses the daemon's own.
	Cwd string
	// Input is the complete standard input.
	Input string
}

// HostHandler is the host-side handler a remote function reaches through
// `env.origin` (DSH `EnvironmentHostHandler`).
type HostHandler func(ctx context.Context, params Value) (Value, error)

// ChannelSecurityKind is the only security fact a transport reports today
// (DSH `EnvironmentChannelSecurity`).
const ChannelSecurityKind = "authenticated-transport"

// ChannelSecurity is what the transport guarantees about one channel.
type ChannelSecurity struct {
	// Kind is ChannelSecurityKind for an authenticated transport.
	Kind string
}

// HostKey is a host key a server presented, as `ssh-keygen -l` describes it.
type HostKey struct {
	// Type is the key type, such as `ED25519`.
	Type string
	// Fingerprint is the `SHA256:` fingerprint.
	Fingerprint string
}

// Confirmation is a question a transport asks a person before trusting the
// host keys a server presented (DSH `EnvironmentConfirmation`).
type Confirmation struct {
	// Hostname is the host name the transport connects to.
	Hostname string
	// Port is the TCP port the transport connects to.
	Port int
	// Keys are the keys to compare with the host's own key files.
	Keys []HostKey
	// Detail is the same facts as English text, naming the host and every
	// fingerprint; equal text asks the same question.
	Detail string
}

// OpenContext are the inputs of one Transport.Open (DSH
// `EnvironmentOpenContext`).
type OpenContext struct {
	// Signal aborts opening; an opened channel is ended with Close.
	Signal context.Context
	// KillGraceMs is the grace negotiated for exec process groups.
	KillGraceMs int
	// Confirm asks a person to agree, when the run that opens the channel can
	// reach one; nil means nobody can be asked. It returns false when the
	// person declined.
	Confirm func(question Confirmation) (bool, error)
}

// Channel is one open byte channel to a daemon (DSH `EnvironmentChannel`).
type Channel struct {
	// Input carries frames from the daemon, as bytes.
	Input ReadCloser
	// Output carries frames to the daemon.
	Output WriteCloser
	// Security is what the transport guarantees about this channel.
	Security ChannelSecurity
	// Ended blocks until the channel has ended and returns why, such as an exit
	// status and stderr. Safe to call more than once and from several
	// goroutines; a cancelled ctx returns its cause instead.
	Ended func(ctx context.Context) error
	// Close ends the channel; Ended returns once its resources are released.
	// Idempotent.
	Close func()
}

// ReadCloser is the byte input of a channel.
type ReadCloser interface {
	Read(p []byte) (int, error)
}

// WriteCloser is the byte output of a channel.
type WriteCloser interface {
	Write(p []byte) (int, error)
}

// Transport supplies authenticated byte channels for one environment (DSH
// `EnvironmentTransport`).
type Transport interface {
	// Open opens a channel to the daemon, starting it when the transport can.
	Open(ctx OpenContext) (*Channel, error)
}

// TransportFunc adapts a function to Transport.
type TransportFunc func(ctx OpenContext) (*Channel, error)

// Open implements Transport.
func (f TransportFunc) Open(ctx OpenContext) (*Channel, error) { return f(ctx) }

// EndReason is a one-shot end reason usable as Channel.Ended: the first
// Resolve wins and every waiter observes it.
type EndReason struct {
	once  sync.Once
	ready chan struct{}
	err   error
}

// NewEndReason builds a pending end reason.
func NewEndReason() *EndReason {
	return &EndReason{ready: make(chan struct{})}
}

// Resolve settles the reason; later calls do nothing.
func (r *EndReason) Resolve(err error) {
	r.once.Do(func() {
		if err == nil {
			err = &RpcDisconnectedError{}
		}
		r.err = err
		close(r.ready)
	})
}

// Wait blocks until the reason settles, returning the signal's cause first
// when it is cancelled.
func (r *EndReason) Wait(ctx context.Context) error {
	select {
	case <-r.ready:
		return r.err
	case <-ctx.Done():
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return ctx.Err()
	}
}

// Ended adapts the reason to Channel.Ended.
func (r *EndReason) Ended(ctx context.Context) error { return r.Wait(ctx) }
