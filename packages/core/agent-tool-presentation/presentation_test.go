package agenttoolpresentation

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func newRoot(t *testing.T) (cordis.Context, *tools.ToolsService) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []struct {
		p cordis.Plugin
		c cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
	} {
		if fiber, err := root.Plugin(plugin.p, plugin.c); err != nil || fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", plugin.p.Name(), err)
		}
	}
	service, _ := cordis.Get(root, tools.Key)
	return root, service
}

func active(root cordis.Context, config cordis.Value) bool {
	fiber, err := root.Plugin(Plugin{}, config)
	return err == nil && fiber.State() == cordis.Active
}

func TestNativeModeInstallsTheNativeRoot(t *testing.T) {
	root, service := newRoot(t)
	if !active(root, map[string]any{"mode": "native"}) {
		t.Fatal("native mode failed")
	}
	if _, err := service.GetAll(nil); err != nil {
		t.Fatal(err)
	}
}

func TestModeIsRequiredAndClosed(t *testing.T) {
	root, _ := newRoot(t)
	if active(root, map[string]any{}) || active(root, map[string]any{"mode": "other"}) {
		t.Fatal("invalid config accepted")
	}
}

func TestPtcModeNeedsThePtcRegistryRow(t *testing.T) {
	if _, ok := registry.Lookup(PtcToolRegistryPackage); ok {
		t.Skip("PTC registry row is linked into this build")
	}
	root, _ := newRoot(t)
	if active(root, map[string]any{"mode": "ptc"}) {
		t.Fatal("ptc mode without its registry must fail")
	}
}
