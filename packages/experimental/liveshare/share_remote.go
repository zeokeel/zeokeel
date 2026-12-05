// Port of DSH packages/experimental/liveshare/src/host/share-remote.ts.
//
// The owner's share management as one Typert Remote service. Every method
// delegates to the one OwnerShareOperations implementation that owns each
// share-management side effect, so the owner page gains a Remote surface without
// a second copy.
//
// The Gateway decides each call through remote access, so a `share-viewer` Peer
// is refused before a method runs (packages/api/remote-access); the owner Peer
// reaches the implementation. `create` takes its Session as the `sessionId` of
// its single request object.

package liveshare

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// contextOf is the cancellation the operations observe (DSH `this.ctx`'s
// invocation signal).
func contextOf(inv *gateway.Invocation) context.Context {
	if inv != nil && inv.Signal != nil {
		return inv.Signal
	}
	return context.Background()
}

// ServiceName is the Context service and Remote namespace of the share
// management surface.
const ServiceName = "liveshareShares"

// Key is the `liveshareShares` service: the owner share-management Remote.
var Key = cordis.NewServiceKey[*LiveshareShares](ServiceName)

// LiveshareShares is the owner-only Remote surface over the share-management
// operations.
type LiveshareShares struct {
	ctx        cordis.Context
	operations OwnerShareOperations
}

// NewLiveshareShares builds the service over one operations implementation.
func NewLiveshareShares(ctx cordis.Context, operations OwnerShareOperations) *LiveshareShares {
	return &LiveshareShares{ctx: ctx, operations: operations}
}

// Context is the service's owning Cordis context.
func (s *LiveshareShares) Context() cordis.Context { return s.ctx }

// Operations is the implementation the Remote methods delegate to.
func (s *LiveshareShares) Operations() OwnerShareOperations { return s.operations }

type createArgs struct {
	Request CreateShareRequest `remote:"request"`
}

type addSessionsArgs struct {
	Request AddShareSessionsRequest `remote:"request"`
}

type reconnectArgs struct {
	Request ReconnectShareRequest `remote:"request"`
}

type stopArgs struct {
	Request StopShareRequest `remote:"request"`
}

type updatePermissionsArgs struct {
	Request UpdateSharePermissionsRequest `remote:"request"`
}

type setCapabilitiesArgs struct {
	Request SetShareCapabilitiesRequest `remote:"request"`
}

type setRelayArgs struct {
	Request SetRelayRequest `remote:"request"`
}

type identityArgs struct {
	Request OwnerIdentityRequest `remote:"request"`
}

type auditArgs struct {
	Request ShareAuditRequest `remote:"request"`
}

type testPublishArgs struct {
	Request TestPublishRequest `remote:"request"`
}

// Methods are the `liveshareShares` Remote descriptors, in the order
// share-remote.ts declares them.

// liveshareSharesOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func liveshareSharesOf(inv *gateway.Invocation) *LiveshareShares {
	return gateway.MustReceiver[*LiveshareShares](inv)
}

// service is the option every share-management method carries: the Cordis key
// checked (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// liveshareSharesMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var liveshareSharesMethods = []gateway.Method{
	gateway.Unary(ServiceName, "create", func(inv *gateway.Invocation, a createArgs) (CreatedShare, error) {
		return liveshareSharesOf(inv).operations.Create(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "addSessions", func(inv *gateway.Invocation, a addSessionsArgs) (ShareSessions, error) {
		return liveshareSharesOf(inv).operations.AddSessions(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "list", func(inv *gateway.Invocation, _ struct{}) (OwnerShareList, error) {
		return liveshareSharesOf(inv).operations.List(contextOf(inv))
	}, service),
	gateway.Unary(ServiceName, "reconnect", func(inv *gateway.Invocation, a reconnectArgs) (gateway.Void, error) {
		return gateway.Void{}, liveshareSharesOf(inv).operations.Reconnect(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "stop", func(inv *gateway.Invocation, a stopArgs) (StopShareResult, error) {
		return liveshareSharesOf(inv).operations.Stop(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "updatePermissions", func(inv *gateway.Invocation, a updatePermissionsArgs) (SharePermissions, error) {
		return liveshareSharesOf(inv).operations.UpdatePermissions(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "setCapabilities", func(inv *gateway.Invocation, a setCapabilitiesArgs) (ShareCapabilities, error) {
		return liveshareSharesOf(inv).operations.SetCapabilities(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "capabilities", func(inv *gateway.Invocation, _ struct{}) (ShareCapabilityOffers, error) {
		return liveshareSharesOf(inv).operations.Capabilities(), nil
	}, service),
	gateway.Unary(ServiceName, "relay", func(inv *gateway.Invocation, _ struct{}) (OwnerRelayState, error) {
		return liveshareSharesOf(inv).operations.Relay(), nil
	}, service),
	gateway.Unary(ServiceName, "setRelay", func(inv *gateway.Invocation, a setRelayArgs) (OwnerRelayState, error) {
		return liveshareSharesOf(inv).operations.SetRelay(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "identity", func(inv *gateway.Invocation, a identityArgs) (OwnerIdentityStatus, error) {
		return liveshareSharesOf(inv).operations.Identity(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "audit", func(inv *gateway.Invocation, a auditArgs) (ShareAudit, error) {
		return liveshareSharesOf(inv).operations.Audit(contextOf(inv), a.Request)
	}, service),
	gateway.Unary(ServiceName, "testRelay", func(inv *gateway.Invocation, _ struct{}) (RelayConnectivityView, error) {
		return liveshareSharesOf(inv).operations.TestRelay(contextOf(inv)), nil
	}, service),
	gateway.Unary(ServiceName, "testPublish", func(inv *gateway.Invocation, a testPublishArgs) (RelayPublishView, error) {
		return liveshareSharesOf(inv).operations.TestPublish(contextOf(inv), a.Request)
	}, service),
}

func init() { gateway.Declare(PackageName, liveshareSharesMethods...) }
