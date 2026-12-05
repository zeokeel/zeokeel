// Port of DSH packages/experimental/liveshare-protocol/src/identity/types.ts.

// Package identity is the provider-neutral identity contract the Liveshare
// protocol publishes: the triple that identifies one person, the actor a Relay
// resolves it to, and the OAuth shape a deployment's identity adapter
// implements.
package identity

// IdentityTriple is the provider, tenant, and subject triple that identifies
// one person across providers.
type IdentityTriple struct {
	// ProviderID is the identity provider that owns the subject.
	ProviderID string
	// TenantID is the provider tenant that contains the subject.
	TenantID string
	// SubjectID is the provider-scoped subject id.
	SubjectID string
}

// IdentityActor is a provider-neutral viewer identity resolved by a Relay.
//
// DisplayName and AvatarURL are presentation data: an avatar URL carries no
// credential, and a provider that issues none leaves it absent (nil) rather
// than inventing a value.
type IdentityActor struct {
	IdentityTriple
	DisplayName string
	AvatarURL   *string
}

// IdentityAuthorizationRequest holds the request facts needed to build one
// provider authorization redirect.
type IdentityAuthorizationRequest struct {
	State       string
	RedirectURI string
	Scopes      []string
	// LoginHint is optional: nil means the caller hinted no subject.
	LoginHint *string
}

// IdentityExchangeRequest holds the request facts needed to exchange a
// provider callback code.
type IdentityExchangeRequest struct {
	Code        string
	RedirectURI string
}

// IdentityProvider is the generic browser OAuth contract a deployment's
// identity adapter implements; the protocol's mock implements it for local
// runs. DSH returns a URL and a Promise; Go returns the URL and an error.
type IdentityProvider interface {
	// ID is the provider id.
	ID() string
	// Scopes are the scopes the provider issues.
	Scopes() []string
	// AuthorizationURL builds the redirect URL for one authorization.
	AuthorizationURL(request IdentityAuthorizationRequest) (string, error)
	// Exchange redeems a callback code for the actor it names.
	Exchange(request IdentityExchangeRequest) (IdentityActor, error)
}
