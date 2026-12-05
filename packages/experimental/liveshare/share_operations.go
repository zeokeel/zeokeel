// Port of DSH packages/experimental/liveshare/src/host/share-operations.ts.
//
// The owner operations behind the share-management surface. The implementation
// stays inside the Host's apply() closure, where it reads the same share map,
// Relay authority, worker channel, and persistence queue the sign-in routes and
// the viewer reader use; this interface is the one surface the Remote service
// calls, so no surface owns a second copy of a side effect.
//
// DSH returns Promises and throws RemoteError; Go returns the value and the
// error (gateway.RemoteError via gateway.NewRemoteError).

package liveshare

import "context"

// OwnerShareOperations are the owner operations behind the `liveshareShares`
// Remote.
type OwnerShareOperations interface {
	// Create publishes one Session and stores the share.
	Create(ctx context.Context, request CreateShareRequest) (CreatedShare, error)
	// AddSessions adds source Sessions to one share this host publishes.
	AddSessions(ctx context.Context, request AddShareSessionsRequest) (ShareSessions, error)
	// List refreshes titles and Relay authority, then lists this host's shares.
	List(ctx context.Context) (OwnerShareList, error)
	// Reconnect reconnects an unexpired owner share at its original address.
	Reconnect(ctx context.Context, request ReconnectShareRequest) error
	// Stop stops one share locally, revokes its forks, and deletes its Relay
	// row when reachable.
	Stop(ctx context.Context, request StopShareRequest) (StopShareResult, error)
	// UpdatePermissions changes one share's tier, fork switch, lifetime, or all.
	UpdatePermissions(ctx context.Context, request UpdateSharePermissionsRequest) (SharePermissions, error)
	// SetCapabilities replaces one share's exposed plugin endpoints.
	SetCapabilities(ctx context.Context, request SetShareCapabilitiesRequest) (ShareCapabilities, error)
	// Capabilities reads the endpoints plugins currently offer.
	Capabilities() ShareCapabilityOffers
	// Relay reads the Liveshare server address the owner saved.
	Relay() OwnerRelayState
	// SetRelay chooses the address later shares publish to.
	SetRelay(ctx context.Context, request SetRelayRequest) (OwnerRelayState, error)
	// Identity reports this host's owner identity for one address.
	Identity(ctx context.Context, request OwnerIdentityRequest) (OwnerIdentityStatus, error)
	// Audit reads the Relay's durable audit trail for one share.
	Audit(ctx context.Context, request ShareAuditRequest) (ShareAudit, error)
	// TestRelay checks that the effective Relay answers at all.
	TestRelay(ctx context.Context) RelayConnectivityView
	// TestPublish asks the Relay whether this host may publish one Session's
	// share.
	TestPublish(ctx context.Context, request TestPublishRequest) (RelayPublishView, error)
}
