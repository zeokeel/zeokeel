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

// A session with no tray must not hide the window: nothing can bring it back,
// so the close button quits instead (the state that made the button look dead).
func TestCloseQuitsWhenNothingCanReopenTheWindow(t *testing.T) {
	cases := []struct {
		goos     string
		quitting bool
		want     bool
	}{
		{"linux", false, false}, // no tray, no dock: closing quits
		{"windows", false, false},
		{"darwin", false, true}, // the dock icon reopens it
		{"linux", true, false},  // a quit in progress never hides
	}
	for _, testCase := range cases {
		if got := WindowCloseHidesWithoutTray(testCase.goos, testCase.quitting); got != testCase.want {
			t.Errorf("%s quitting=%v: hides=%v want %v", testCase.goos, testCase.quitting, got, testCase.want)
		}
	}
}
