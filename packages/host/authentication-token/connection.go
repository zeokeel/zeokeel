// Consumer-side slices of the services this plugin injects. The request,
// provider, Peer-option and credential types are aliases of their owning
// packages (packages/client/connection, packages/credentials/credentials);
// Connection, ConnectionAuthentication and CredentialProvider stay narrow
// consumer interfaces that the real services satisfy (the kernel resolves
// typed service keys by type assertion).

package authenticationtoken

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// ConnectPath is the launch-token exchange route for API clients
// (client-connection CONNECT_PATH).
const ConnectPath = connection.ConnectPath

// RemoteMuxPath is the API mux upgrade path owned API Peers attach to.
const RemoteMuxPath = gateway.RemoteStreamMuxPath

// ConnectionTrustRequest carries the HTTP request facts consumed by browser
// trust and authentication.
type ConnectionTrustRequest = connection.ConnectionTrustRequest

// AuthenticationProvider is a credential verifier returning the existing Peer
// this request may represent, or nil to try the next provider.
type AuthenticationProvider = connection.AuthenticationProvider

// AuthenticationProviderFunc adapts a function to AuthenticationProvider.
type AuthenticationProviderFunc = connection.AuthenticationProviderFunc

// PeerOptions are the construction options for one Peer.
type PeerOptions = connection.PeerOptions

// Connection is the slice of the `connection` service this plugin uses.
type Connection interface {
	// CreatePeer creates one in-process Peer owned by owner (DSH: the Context
	// that read the service).
	CreatePeer(owner cordis.Context, options PeerOptions) (webserver.PeerScope, error)
}

// ConnectionAuthentication is the `connection.authentication` credential
// verifier registry.
type ConnectionAuthentication interface {
	// Register adds a verifier after the existing registrations; owner's scope
	// withdraws it on unload, as does the returned func.
	Register(owner cordis.Context, provider AuthenticationProvider) (func(), error)
}

// CredentialRecord is one durable credential record.
type CredentialRecord = credentials.CredentialRecord

// CredentialProvider is the slice of the `credentials` service this plugin
// uses.
type CredentialProvider interface {
	// ModifyRecord is the serialized read-modify-write over one record.
	// mutate returning nil leaves the entry untouched; the result is the
	// record after the write, or the current one when mutate declined.
	ModifyRecord(key credentials.CredentialKey, mutate credentials.RecordMutation) (*CredentialRecord, error)
}

// Service names and keys.
var (
	ConnectionKey               = cordis.NewServiceKey[Connection](connection.ServiceName)
	ConnectionAuthenticationKey = cordis.NewServiceKey[ConnectionAuthentication](connection.AuthenticationServiceName)
	CredentialsKey              = cordis.NewServiceKey[CredentialProvider](credentials.ServiceName)
)

// credentialKey is `<scope>/<id>`.
func credentialKey(scope, id string) credentials.CredentialKey {
	return credentials.MustCredentialKey(scope, id)
}
