// Shared test entry for the local subprocess port.

package subprocesslocal

import (
	"os"
	"testing"
)

// TestMain lets this test binary act as the Linux scope bootstrap the way the
// shipping binaries do (apps/cli Run / apps/desktop → ScopeBootstrapHiddenCommand),
// so `systemd-run --user --scope … -- <this binary> __subprocess-scope-bootstrap`
// can start real targets under `go test`.
//
// It also clears XDG_RUNTIME_DIR, which is what DSH's Linux CI looks like (a
// container with no user manager): the suite's default containment is then the
// detached process-group fallback with deterministic timing, and the scope
// tests opt back in with t.Setenv once they have verified a user manager.
func TestMain(m *testing.M) {
	if code, handled := ScopeBootstrapHiddenCommand(os.Args[1:], os.Stderr); handled {
		os.Exit(code)
	}
	_ = os.Unsetenv("XDG_RUNTIME_DIR")
	code := m.Run()
	// DSH removes the per-process spill directory at a JavaScript-observable
	// exit; this binary has no such hook, so the suite removes it here. A
	// test that boots the runtime and exits before disposing would otherwise
	// leave an empty `dsh-subprocess-*` directory in TMPDIR.
	RemoveEmptySpillDir()
	os.Exit(code)
}
