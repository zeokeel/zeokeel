package sandboxlocal

import (
	"os"
	"testing"
)

// TestMain lets the test binary act as the launcher / windows-acl runner the
// way the zeokeel binary does (apps/cli Run → HiddenCommand), so LauncherPath()
// — this executable plus `__dsh-landlock-run` — works under `go test`.
func TestMain(m *testing.M) {
	if code, handled := HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
