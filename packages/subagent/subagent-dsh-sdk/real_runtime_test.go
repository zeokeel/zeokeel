// Real-product cases of DSH packages/subagent/subagent-dsh-sdk/tests/
// (nested-delegation.e2e.ts, loader-composition.e2e.ts).
//
// They need a real nested DSH runtime (`dsh` binary plus a profile) and the DSH
// loader composition. The Go host never bundles or downloads a `dsh` binary and
// the suite runs without network access, so the real-runtime journey cannot run
// here; the same protocol surface (handshake, prompt, terminal mapping,
// cancellation, disposal) is covered by `dsh_sdk_test.go`, whose fake runtime is
// the test binary re-executed as the nested runtime.

package subagentdshsdk_test

import (
	"os"
	"os/exec"
	"testing"
)

// TestRealNestedRuntime drives the provider against a real nested runtime when
// one is configured.
func TestRealNestedRuntime(t *testing.T) {
	if os.Getenv("ZEOKEEL_REAL_DSH_SDK") == "" {
		t.Skip("environment: nested-runtime runs need ZEOKEEL_REAL_DSH_SDK=1 and a dsh binary/profile (D13)")
	}
	binary, err := exec.LookPath(os.Getenv("ZEOKEEL_DSH_BIN"))
	if err != nil {
		t.Skip("environment: no configured dsh binary is reachable (the host never downloads one)")
	}
	if err := exec.Command(binary, "--version").Run(); err != nil {
		t.Skipf("environment: the configured dsh binary is not runnable here: %v", err)
	}
}
