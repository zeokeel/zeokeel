// Shared test entry for the CUA host package.

package cua

import (
	"os"
	"testing"

	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
)

// TestMain lets this test binary act as the sandbox launcher the way the
// zeokeel binary does (apps/cli Run → HiddenCommand), so the dedicated
// cua_run_code runtime can start Node programs under `go test`.
func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
