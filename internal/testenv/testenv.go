// Package testenv is Go-only test glue for environment-dependent tests.
//
// Several tests need something the developer machine may lack: Node for the DSH
// golden/interop comparators, a real ripgrep, git, a non-root user for
// permission fixtures. Locally those skip so the suite stays runnable; in CI
// they must *fail* instead, because a silently skipped interop test is exactly
// the gap the 2026-12-03 audit called out (HANDOFF §7 D21, audit #9): a missing
// dependency has to break the build, not shrink the coverage.
//
// Set ZEOKEEL_REQUIRE_INTEROP=1 (the CI workflows do) to turn every
// SkipDependency into a failure.
package testenv

import (
	"os"
	"testing"
)

// RequireInterop reports whether the run must treat missing interop dependencies
// as failures.
func RequireInterop() bool { return os.Getenv("ZEOKEEL_REQUIRE_INTEROP") != "" }

// SkipDependency skips the calling test when what names is unavailable, and
// fails instead when ZEOKEEL_REQUIRE_INTEROP is set. reason carries the
// underlying error or lookup result so the failure explains itself.
func SkipDependency(t testing.TB, what string, reason error) {
	t.Helper()
	if RequireInterop() {
		if reason != nil {
			t.Fatalf("%s is required by this test (ZEOKEEL_REQUIRE_INTEROP is set): %v", what, reason)
		}
		t.Fatalf("%s is required by this test (ZEOKEEL_REQUIRE_INTEROP is set)", what)
	}
	if reason != nil {
		t.Skipf("%s unavailable: %v", what, reason)
	}
	t.Skipf("%s unavailable", what)
}
