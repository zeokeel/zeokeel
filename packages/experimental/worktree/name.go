// Port of DSH packages/experimental/worktree/src/name.ts: generated worktree
// names that lead back to the Session that created them.

package worktree

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

var uuidPattern = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

func randomHex(bytes int) string {
	buffer := make([]byte, bytes)
	_, _ = rand.Read(buffer)
	return hex.EncodeToString(buffer)
}

// GeneratedWorktreeName generates a branch and checkout name: the prefix, the
// first eight hexadecimal digits of the first UUID in the Session id, a
// hyphen, and four random hexadecimal digits. A Session id without a UUID
// gets eight random hexadecimal digits after the prefix instead. The name is
// unique only with high probability, so creation still rejects an existing
// branch.
func GeneratedWorktreeName(prefix string, sessionID session.SessionID) string {
	uuid := uuidPattern.FindString(string(sessionID))
	if uuid == "" {
		return prefix + randomHex(4)
	}
	return prefix + strings.ToLower(uuid[:8]) + "-" + randomHex(2)
}
