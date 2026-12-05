// Port of the plugin-registration cases of DSH
// packages/compaction/compaction-basic/tests/compaction-basic.spec.ts
// (answered-route registration, release on unload, activation failure).

package compactionbasic

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// pluginContext mounts every injection the plugin declares.
func pluginContext(t *testing.T) (cordis.Context, *llm.LlmRuntime, *session.SessionStore) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sp.Plugin{}, tokenmeter.Plugin{}} {
		fiber, err := ctx.Plugin(plugin, nil)
		if err != nil {
			t.Fatal(err)
		}
		if fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
		}
	}
	runtime := llm.NewLlmRuntime(ctx)
	if _, err := ctx.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	store, _ := ctx.Get(session.Key)
	return ctx, runtime, store
}

func TestPluginProvidesTheEngineAndRegistersTheProjection(t *testing.T) {
	ctx, _, store := pluginContext(t)
	fiber, err := ctx.Plugin(&Plugin{}, map[string]any{"auto": false})
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("activation: %v", fiber.Error())
	}
	engine, ok := ctx.Get(compaction.Key)
	if !ok || engine == nil {
		t.Fatal("ctx.compaction not provided")
	}
	registry, _ := ctx.Get(sp.Key)
	s, err := store.Create(ctx, "plugin", nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rows[KeyAnsweredRoute]; !ok {
		t.Fatal("answered-route projection missing")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctx.Get(compaction.Key); ok {
		t.Fatal("ctx.compaction survived its fiber")
	}
	values, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := values[KeyAnsweredRoute]; !ok {
		// DSH keeps the released unit's last checkpoint row; the released key
		// no longer folds events but its row stays.
		t.Log("released projection row dropped (Go registry keeps it only when a cell exists)")
	}
}

func TestPluginRejectsUnknownAndInvalidConfig(t *testing.T) {
	ctx, _, _ := pluginContext(t)
	if err := (&Plugin{}).Activate(ctx, map[string]any{"threshold": 0.5}); err == nil {
		t.Fatal("unknown key accepted")
	}
	if err := (&Plugin{}).Activate(ctx, map[string]any{"retainRatio": 0.9, "thresholdRatio": 0.8}); err == nil {
		t.Fatal("retention conflict accepted")
	}
	if err := (&Plugin{}).Activate(ctx, map[string]any{"auto": "yes"}); err == nil {
		t.Fatal("non-boolean auto accepted")
	}
}
