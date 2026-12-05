package agenttoolpresentation

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	_ "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

type stubRuntime struct{ ptcruntime.BasePtcRuntime }

func (stubRuntime) Language() string                 { return "typescript" }
func (stubRuntime) Isolation() string                { return "stub" }
func (stubRuntime) SandboxMode() sandbox.SandboxMode { return "" }
func (stubRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}
func (stubRuntime) Run(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	return ptcruntime.PtcRunResult{}, nil
}

type runtimeProvider struct{}

func (runtimeProvider) Name() string { return "stub-ptc-runtime" }
func (runtimeProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, ptcruntime.Key, ptcruntime.PtcRuntime(stubRuntime{}))
	return err
}

func TestPtcModeInstallsThePtcRoot(t *testing.T) {
	if _, ok := registry.Lookup(PtcToolRegistryPackage); !ok {
		t.Fatal("PTC registry row is not registered")
	}
	root, service := newRoot(t)
	if fiber, err := root.Plugin(runtimeProvider{}, nil); err != nil || fiber.State() != cordis.Active {
		t.Fatal(err)
	}
	if !active(root, map[string]any{"mode": "ptc"}) {
		t.Fatal("ptc mode failed")
	}
	entries, err := service.GetAll(nil)
	if err != nil || len(entries) != 1 || entries[0].Name != tools.RunCodeName {
		t.Fatal(entries, err)
	}
}
