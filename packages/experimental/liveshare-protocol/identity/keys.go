// Port of DSH packages/experimental/liveshare-protocol/src/identity/keys.ts.
//
// The canonical ACL key for one identity triple, and the normalization every
// adapter applies first.
//
// JavaScript's encodeURIComponent/decodeURIComponent are the reference codecs
// here: Go's url.PathEscape leaves extra characters unescaped and
// url.PathUnescape accepts byte sequences decodeURIComponent rejects, so both
// directions are implemented over the exact ECMAScript rules.

package identity

import (
	"strings"
	"unicode/utf8"
)

// TenantPlaceholder is the tenant id recorded for a provider that issues no
// tenant of its own (DSH IDENTITY_TENANT_PLACEHOLDER).
//
// An account adapter whose provider issues no tenant must reject an empty
// tenant instead of using this placeholder; see RequireIdentityTenant.
const TenantPlaceholder = "default"

// unreserved reports whether one byte is left unescaped by
// encodeURIComponent: A-Z a-z 0-9 and - _ . ! ~ * ' ( ) .
func unreserved(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	}
	switch b {
	case '-', '_', '.', '!', '~', '*', '\'', '(', ')':
		return true
	}
	return false
}

const upperHex = "0123456789ABCDEF"

// encodeURIComponent is the ECMAScript encoder: every byte outside the
// unreserved set is written as uppercase %XX.
func encodeURIComponent(value string) string {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if unreserved(b) {
			out.WriteByte(b)
			continue
		}
		out.WriteByte('%')
		out.WriteByte(upperHex[b>>4])
		out.WriteByte(upperHex[b&0x0f])
	}
	return out.String()
}

// decodeURIComponent is the ECMAScript decoder. ok is false for the input a
// JavaScript decodeURIComponent rejects with a URIError (a '%' that starts no
// complete escape, or an escape sequence that does not spell valid UTF-8).
func decodeURIComponent(value string) (string, bool) {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b != '%' {
			out.WriteByte(b)
			continue
		}
		if i+2 >= len(value) {
			return "", false
		}
		high, okHigh := fromHex(value[i+1])
		low, okLow := fromHex(value[i+2])
		if !okHigh || !okLow {
			return "", false
		}
		out.WriteByte(high<<4 | low)
		i += 2
	}
	decoded := out.String()
	if !utf8.ValidString(decoded) {
		return "", false
	}
	return decoded, true
}

func fromHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}

// IdentityKeyOf builds the canonical identity key stored in share ACLs
// (DSH identityKeyOf).
//
// The caller normalizes the identity first: NormalizeIdentity fills the
// documented tenant placeholder, while an unnormalized empty tenant renders an
// empty segment that IdentityFromKey cannot parse.
func IdentityKeyOf(identity IdentityTriple) string {
	return strings.Join([]string{
		encodeURIComponent(identity.ProviderID),
		encodeURIComponent(identity.TenantID),
		encodeURIComponent(identity.SubjectID),
	}, ":")
}

// IdentityFromKey parses a canonical identity key created by IdentityKeyOf.
// ok is false when the key is not canonical.
func IdentityFromKey(key string) (IdentityTriple, bool) {
	parts := strings.Split(key, ":")
	if len(parts) != 3 {
		return IdentityTriple{}, false
	}
	decoded := make([]string, 3)
	for i, part := range parts {
		value, ok := decodeURIComponent(part)
		if !ok {
			return IdentityTriple{}, false
		}
		decoded[i] = value
	}
	if decoded[0] == "" || decoded[1] == "" || decoded[2] == "" {
		return IdentityTriple{}, false
	}
	return IdentityTriple{ProviderID: decoded[0], TenantID: decoded[1], SubjectID: decoded[2]}, true
}

// NormalizeIdentity normalizes one adapter-produced identity before Relay
// state stores it, filling TenantPlaceholder for a provider that issued no
// tenant (DSH normalizeIdentity with its default fallback).
// ok is false when the provider or subject id is empty.
func NormalizeIdentity(identity IdentityTriple) (IdentityTriple, bool) {
	return NormalizeIdentityWithTenant(identity, TenantPlaceholder)
}

// NormalizeIdentityWithTenant is NormalizeIdentity with an explicit tenant
// fallback; an empty fallback refuses an empty tenant.
func NormalizeIdentityWithTenant(identity IdentityTriple, tenantFallback string) (IdentityTriple, bool) {
	if identity.ProviderID == "" || identity.SubjectID == "" {
		return IdentityTriple{}, false
	}
	if identity.TenantID != "" {
		return identity, true
	}
	if tenantFallback == "" {
		return IdentityTriple{}, false
	}
	identity.TenantID = tenantFallback
	return identity, true
}

// NormalizeActor normalizes one adapter-produced actor, keeping the display
// name and avatar the provider issued (the generic spread of DSH
// normalizeIdentity).
func NormalizeActor(actor IdentityActor, tenantFallback string) (IdentityActor, bool) {
	triple, ok := NormalizeIdentityWithTenant(actor.IdentityTriple, tenantFallback)
	if !ok {
		return IdentityActor{}, false
	}
	actor.IdentityTriple = triple
	return actor, true
}

// RequireIdentityTenant validates one adapter-produced identity whose provider
// must issue a tenant id. ok is false when the provider, tenant, or subject id
// is empty.
func RequireIdentityTenant(identity IdentityTriple) (IdentityTriple, bool) {
	if identity.ProviderID == "" || identity.TenantID == "" || identity.SubjectID == "" {
		return IdentityTriple{}, false
	}
	return identity, true
}
