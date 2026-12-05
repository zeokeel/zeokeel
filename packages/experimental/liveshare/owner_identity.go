// Port of DSH packages/experimental/liveshare/src/owner-identity.ts.

package liveshare

import "strings"

// Error code the owner host answers with when a creation request arrives
// without a verified identity (DSH OWNER_LOGIN_REQUIRED). The browser turns this
// into the same "go verify" affordance as an `expired` state.
const OwnerLoginRequired = "owner-login-required"

// Error code the owner host answers with when the Relay at the effective
// address does not bind owner identity (DSH RELAY_UPGRADE_REQUIRED).
const RelayUpgradeRequired = "relay-upgrade-required"

// IdentitySubjectLabel labels a verified subject that carries no display name.
//
// The label comes from the identity itself, so no surface borrows the signed-in
// viewer's name and none invents one from an unverified display name.
func IdentitySubjectLabel(subjectID string) string {
	trimmed := strings.TrimSpace(subjectID)
	tail := trimmed[strings.LastIndexByte(trimmed, ':')+1:]
	if tail == "" {
		return trimmed
	}
	return tail
}
