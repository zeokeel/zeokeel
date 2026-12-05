// Shared test helpers for the local subprocess port.

package subprocesslocal

import (
	"testing"
	"time"
)

// intPtr returns a pointer to value (an exit code that was reported).
func intPtr(value int) *int { return &value }

// waitUntil polls condition for up to five seconds.
func waitUntil(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition never became true")
}
