// Port of the window-close half of DSH apps/desktop/tests/main-startup.spec.ts:
// closing a window hides it and never quits the application.

package main

import "testing"

func TestWindowCloseHidesUntilTheQuitIsDecided(t *testing.T) {
	if !WindowCloseHides(false) {
		t.Fatal("closing the window must hide it, not quit")
	}
	if WindowCloseHides(true) {
		t.Fatal("a close during an approved quit must let the window close")
	}
}
