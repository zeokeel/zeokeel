// Go-only: the user's Node missing from PATH takes DSH's runtime-unavailable
// error path (PORTING.md §7).

package ptcruntimenode

import (
	"errors"
	"strings"
	"testing"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

func TestNodeUnavailableOnEmptyPath(t *testing.T) {
	t.Setenv("PATH", "")
	if _, err := LocateNode(); !errors.Is(err, ErrNodeUnavailable) || !strings.Contains(err.Error(), "not found on PATH") {
		t.Fatalf("%v", err)
	}
	_, cwd := tempWorkspace(t)
	for _, config := range []map[string]any{
		{"executionMode": ExecutionPerCall},
		{"executionMode": ExecutionPersistentInMemory, "replScoped": false},
	} {
		m := mountConfiguredRuntime(t, config, policyConfig{workspaceRoot: cwd})
		spec, err := m.runtime.Resolve(ptcruntime.PtcRunRequest{Program: "return 1", Cwd: cwd, StateOwner: new(int)})
		if err != nil {
			t.Fatal(err)
		}
		_, err = m.runtime.Run(spec)
		var unavailable *ptcruntime.PtcRuntimeError
		if !errors.As(err, &unavailable) || unavailable.Code != ptcruntime.PTC_RUNTIME_UNAVAILABLE || !errors.Is(err, ErrNodeUnavailable) {
			t.Fatalf("%v", err)
		}
	}
}
