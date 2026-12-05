// Port of DSH packages/account/deepseek-auth/src/types.ts.
//
// Types of DeepSeek request authentication. Host-only: an authorization
// carries a secret, so none of these values crosses a Remote boundary or
// enters a log.

package deepseekauth

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// DeepSeekAuthKind is a way to authenticate a DeepSeek API request: the API
// key, or the account sign-in.
type DeepSeekAuthKind = string

// Credential kinds.
const (
	KindAPIKey  DeepSeekAuthKind = "api-key"
	KindAccount DeepSeekAuthKind = "account"
)

// DeepSeekAuthBilling says which credential pays for an operation: one kind
// only, or `auto`, which follows the conversation's model route.
type DeepSeekAuthBilling = string

// BillingAuto follows the conversation's model route.
const BillingAuto DeepSeekAuthBilling = "auto"

// DeepSeekAPIKeyHeader is a request header an API key is sent in:
// `authorization` as `Bearer <key>`, `x-api-key` as the bare key.
type DeepSeekAPIKeyHeader = string

// DeepSeekAuthConnection is the deployment the credential of one kind
// belongs to and, for the API key, where the key is read.
type DeepSeekAuthConnection struct {
	// BaseURL of the deployment; the credential is sent only to destinations
	// under its origin.
	BaseURL string
	// Reference (API key only) is the credential reference the key is read
	// under; `DEEPSEEK_API_KEY` when empty.
	Reference credentials.CredentialRef
	// Owner (API key only) is prefixed to the diagnostic of an unusable key;
	// the request's Consumer when empty.
	Owner string
}

// DeepSeekAuthDestination is where one request goes: Path appended to the
// origin of the chosen kind's deployment, or one absolute URL, which a kind
// serves only when it is under the origin of that kind's deployment and
// embeds no credentials. Exactly one is set.
type DeepSeekAuthDestination struct {
	Path string
	URL  string
}

// DeepSeekAuthRequest is one DeepSeek API request that needs authentication.
type DeepSeekAuthRequest struct {
	// Consumer is the requesting plugin, prefixed to the diagnostic of an
	// unusable key whose connection names no owner.
	Consumer string
	// Accepts are the kinds the destination API accepts.
	Accepts []DeepSeekAuthKind
	// Billing says which credential pays; `auto` when empty.
	Billing DeepSeekAuthBilling
	// Route is the provider route of the model request this operation
	// serves; only `auto` billing reads it.
	Route string
	// Destination is where the request goes.
	Destination DeepSeekAuthDestination
	// Connections are the caller's own connection of a kind, used in place
	// of the connected or default one.
	Connections map[DeepSeekAuthKind]DeepSeekAuthConnection
	// APIKeyHeaders are the headers an API key is sent in; `authorization`
	// when empty.
	APIKeyHeaders []DeepSeekAPIKeyHeader
}

// DeepSeekAuthorization is the credential of one kind released for one
// request, ready to send.
type DeepSeekAuthorization struct {
	Kind DeepSeekAuthKind
	// Endpoint is the absolute URL the request is sent to.
	Endpoint string
	// Headers are the request headers carrying the credential.
	Headers map[string]string
	// Reference (API key only) is the reference the key was read under.
	Reference credentials.CredentialRef
	// Reject invalidates this exact credential after the destination
	// rejected it with HTTP 401; nil for kinds without invalidation.
	Reject func()
	// Revoked is done when the owner withdraws the credential while requests
	// may carry it; nil for kinds that are never withdrawn.
	Revoked context.Context
}

// Unresolved reasons (DeepSeekAuthCandidate.Unresolved).
const (
	UnresolvedConnection = "connection"
	UnresolvedDeployment = "deployment"
)

// DeepSeekAuthCandidate is one kind a request can authenticate with, in the
// order the billing chose. It is DSH's `DeepSeekAuthCandidate |
// DeepSeekAuthUnresolved` union: Unresolved is set ("connection" |
// "deployment", with Error) for a kind whose connection does not resolve;
// otherwise Configured and Resolve read the credential on demand.
type DeepSeekAuthCandidate struct {
	Kind DeepSeekAuthKind
	// Endpoint is the absolute URL a request authenticated with this kind is
	// sent to.
	Endpoint string
	// Reference (API key only) is the reference the key is read under.
	Reference credentials.CredentialRef
	// Unresolved names what did not resolve; empty for a candidate.
	Unresolved string
	// Error is the failure of an unresolved kind.
	Error error

	configured func() (bool, error)
	resolve    func(ctx context.Context) (*DeepSeekAuthorization, error)
}

// Configured reports whether Resolve would release a credential, checked
// without validating it or contacting the destination.
func (c DeepSeekAuthCandidate) Configured() (bool, error) {
	if c.configured == nil {
		return false, nil
	}
	return c.configured()
}

// Resolve releases the credential, or nil when none is configured. Store
// failures and an unusable key fail.
func (c DeepSeekAuthCandidate) Resolve(ctx context.Context) (*DeepSeekAuthorization, error) {
	if c.resolve == nil {
		return nil, nil
	}
	return c.resolve(ctx)
}
