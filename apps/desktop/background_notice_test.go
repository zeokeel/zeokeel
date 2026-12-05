// Port of DSH apps/desktop/tests/main-startup.spec.ts (background notice) — the
// one-time Windows confirmation before closing hides the window in the tray.

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBackgroundNoticeAsksOnceAndRecordsTheAcknowledgement(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "background-close-confirmed")
	asked := 0
	hidden := 0
	notice := &BackgroundNotice{
		MarkerPath: marker,
		Ask: func(Messages) (bool, error) {
			asked++
			return true, nil
		},
	}
	notice.Close(DefaultMessages, func() { hidden++ }, nil)
	if asked != 1 || hidden != 1 {
		t.Fatalf("asked = %d, hidden = %d; want one prompt and one hide", asked, hidden)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("acknowledgement marker missing: %v", err)
	}
	// A later close in the same run hides without asking again.
	notice.Close(DefaultMessages, func() { hidden++ }, nil)
	if asked != 1 || hidden != 2 {
		t.Fatalf("asked = %d, hidden = %d; want the acknowledgement reused", asked, hidden)
	}
}

func TestBackgroundNoticeStaysEligibleAfterADismissedPrompt(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	approved := false
	hidden := 0
	notice := &BackgroundNotice{
		MarkerPath: marker,
		Ask: func(Messages) (bool, error) {
			return approved, nil
		},
	}
	notice.Close(DefaultMessages, func() { hidden++ }, nil)
	if hidden != 0 {
		t.Fatal("a dismissed prompt must not hide the window")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a dismissed prompt must not record an acknowledgement")
	}
	approved = true
	notice.Close(DefaultMessages, func() { hidden++ }, nil)
	if hidden != 1 {
		t.Fatalf("hidden = %d; want the second prompt to hide", hidden)
	}
}

func TestBackgroundNoticeHonorsAnExistingMarkerAndIgnoresLateAnswers(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	asked := false
	hidden := 0
	notice := &BackgroundNotice{MarkerPath: marker, Ask: func(Messages) (bool, error) {
		asked = true
		return true, nil
	}}
	notice.Close(DefaultMessages, func() { hidden++ }, nil)
	if asked || hidden != 1 {
		t.Fatalf("asked = %t, hidden = %d; want the recorded acknowledgement reused", asked, hidden)
	}

	marker = filepath.Join(t.TempDir(), "late")
	notice = &BackgroundNotice{MarkerPath: marker, Ask: func(Messages) (bool, error) {
		notice.Dispose()
		return true, errors.New("dialog went away")
	}}
	hidden = 0
	notice.Close(DefaultMessages, func() { hidden++ }, nil)
	if hidden != 0 {
		t.Fatal("a disposed notice must not hide the window")
	}
	notice.Close(DefaultMessages, func() { hidden++ }, nil)
	if hidden != 0 {
		t.Fatal("a disposed notice ignores later requests")
	}
}

func TestBackgroundNoticeNeedsAPathToRecord(t *testing.T) {
	if err := writeMarker(""); err == nil {
		t.Fatal("an empty marker path must be reported")
	}
}
