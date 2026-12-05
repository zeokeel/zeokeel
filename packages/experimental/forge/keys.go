// Port of DSH packages/experimental/forge/src/keys.ts.
//
// Canonical identities for change requests.

package forge

import (
	"strconv"
	"strings"
)

// ChangeRequestKeyOf builds the canonical identity of a change request: host,
// owner, and name compare case-insensitively, as they do on the hosts this
// vocabulary serves.
//
// The result is `<forge>:<host>/<owner>/<name>#<number>` in lowercase.
func ChangeRequestKeyOf(ref ChangeRequestRef) ChangeRequestKey {
	repo := ref.Repository
	key := repo.Forge + ":" + repo.Host + "/" + repo.Owner + "/" + repo.Name + "#" + strconv.Itoa(ref.Number)
	return ChangeRequestKey(strings.ToLower(key))
}
