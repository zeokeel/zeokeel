// Port of DSH packages/experimental/liveshare/src/owner-gateway/relay-refusal.ts.
//
// When a Relay handshake response ends one registration for good. A credential
// the Relay does not accept (401), one it forbids for this share (403), a share
// it no longer serves (404 or 410), or an unsupported protocol (426) ends this
// registration; every other failure is transient and keeps the ordinary
// reconnect schedule.

package liveshare

import (
	"strconv"
	"time"
)

// relayRefusalStatuses are the Relay handshake statuses that end a
// registration for good.
var relayRefusalStatuses = []int{401, 403, 404, 410, 426}

// RelayTransientAttemptLimit is the number of failed dials allowed without an
// intervening admission.
const RelayTransientAttemptLimit = 20

// RelayTransientWindow is the maximum time from the first unadmitted dial,
// including handshakes and backoff delays.
const RelayTransientWindow = time.Hour

// RelayRefusal reads one handshake status as a decision about the
// registration it carried. ok is false when the failure is worth retrying.
func RelayRefusal(status int, answered bool) (string, bool) {
	if !answered {
		return "", false
	}
	for _, refused := range relayRefusalStatuses {
		if status == refused {
			return "relay refused registration status=" + strconv.Itoa(status), true
		}
	}
	return "", false
}
