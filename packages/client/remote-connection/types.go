// Port of DSH packages/client/remote-connection/src/types.ts.
//
// Browser login invitations and deployment availability.

package remoteconnection

// RemoteLoginID identifies an invitation for inspection or cancellation; it
// cannot authorize login.
type RemoteLoginID = string

// Deployment availability values ('available' | RemoteConnectionUnavailable).
const (
	Available       = "available"
	UnreachableHost = "unreachable-host"
	UntrustedHost   = "untrusted-host"
)

// RemoteLoginState values.
const (
	StateNone      = "none"
	StatePending   = "pending"
	StateUsed      = "used"
	StateExpired   = "expired"
	StateCancelled = "cancelled"
	StateReplaced  = "replaced"
)

// RemoteConnectionStatus is the settings projection; it never contains an
// invitation's secret.
type RemoteConnectionStatus struct {
	// URL is the clean advertised application URL.
	URL string `json:"url"`
	// Availability is whether the advertised URL is reachable and trusted for QR login.
	Availability string `json:"availability"`
	// LoginURLAllowed is whether the owner may request a login link from the
	// Host's optional Token provider for this address.
	LoginURLAllowed bool `json:"loginUrlAllowed"`
	// Ticket is the state of the requested invitation, or none.
	Ticket string `json:"ticket"`
	// PollIntervalMs is the interval between settings-panel status reads.
	PollIntervalMs int64 `json:"pollIntervalMs"`
}

// RemoteLoginTicket is one short-lived bearer invitation, returned only when
// created.
type RemoteLoginTicket struct {
	ID         RemoteLoginID `json:"id"`
	URL        string        `json:"url"`
	LifetimeMs int64         `json:"lifetimeMs"`
}

// RemoteError codes of this package.
const (
	CodeOwnerRequired    = "remote-connection/owner-required"
	CodeDisposed         = "remote-connection/disposed"
	CodeUnavailable      = "remote-connection/unavailable"
	CodeTokenUnavailable = "remote-connection/token-unavailable"
	CodeURLTooLong       = "remote-connection/url-too-long"
)
