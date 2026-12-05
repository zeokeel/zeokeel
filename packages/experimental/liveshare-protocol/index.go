// Port of DSH packages/experimental/liveshare-protocol/src/index.ts.
//
// The package's single public entry carries the whole shared contract: the wire
// frames, the identity contract, the viewer carrier, and the viewer states.
// DSH re-exports every module from its root; Go re-exports the identity
// contract it publishes from that root as aliases, while the mock identity
// provider stays out of the published surface (its own spec asserts that).

package liveshareprotocol

import "github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol/identity"

// The identity contract, as the package root publishes it.
type (
	// IdentityTriple is the provider, tenant, and subject triple.
	IdentityTriple = identity.IdentityTriple
	// IdentityActor is a provider-neutral viewer identity.
	IdentityActor = identity.IdentityActor
	// IdentityAuthorizationRequest holds one authorization redirect's facts.
	IdentityAuthorizationRequest = identity.IdentityAuthorizationRequest
	// IdentityExchangeRequest holds one callback exchange's facts.
	IdentityExchangeRequest = identity.IdentityExchangeRequest
	// IdentityProvider is the provider contract a deployment implements.
	IdentityProvider = identity.IdentityProvider
)

// TenantPlaceholder is the tenant recorded for a provider that issues none.
const TenantPlaceholder = identity.TenantPlaceholder

// IdentityKeyOf builds the canonical identity key stored in share ACLs.
func IdentityKeyOf(value IdentityTriple) string { return identity.IdentityKeyOf(value) }

// IdentityFromKey parses a canonical identity key.
func IdentityFromKey(key string) (IdentityTriple, bool) { return identity.IdentityFromKey(key) }

// NormalizeIdentity fills the placeholder tenant for a provider that issued
// none.
func NormalizeIdentity(value IdentityTriple) (IdentityTriple, bool) {
	return identity.NormalizeIdentity(value)
}

// NormalizeIdentityWithTenant fills an explicit tenant fallback.
func NormalizeIdentityWithTenant(value IdentityTriple, tenantFallback string) (IdentityTriple, bool) {
	return identity.NormalizeIdentityWithTenant(value, tenantFallback)
}

// RequireIdentityTenant refuses a triple whose provider issues no tenant.
func RequireIdentityTenant(value IdentityTriple) (IdentityTriple, bool) {
	return identity.RequireIdentityTenant(value)
}
