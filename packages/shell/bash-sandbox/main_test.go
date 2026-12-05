package bashsandbox

import (
	"os"
	"testing"

	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
)

// TestMain lets the test binary act as the Landlock launcher the way the
// zeokeel binary does (apps/cli Run → HiddenCommand), so the real provider's
// launcher invocation works under `go test`.
func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
