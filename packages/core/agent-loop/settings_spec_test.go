// Port of DSH packages/core/agent-loop/tests/settings.spec.ts: the `agentLoop`
// settings section layered over the composition entry.
//
// DSH's `liveConfig` mounts the plugin behind Loader and edits the entry's raw
// config; its `update`/`replace` resolve the candidate through the plugin
// schema (a rejection throws before anything changes) and then commit it, which
// for a volatile field updates the running fiber's reference without a
// remount. Go's loader has the same two halves — `Entry.ResolveConfig` and
// `EntryTree.Update`/`Entry.commitVolatile` — so this file drives them directly
// (see PARITY.md).

package agentloop

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// liveEntry is one loop mounted behind the Loader (DSH `liveConfig`'s entry,
// fiber and update/replace pair).
type liveEntry struct {
	loader *loader.Loader
	entry  *loader.Entry
	id     string
	loop   *AgentLoop
}

// bootLive mounts the real services and the loop plugin behind the Loader.
func bootLive(t *testing.T, maxParallelToolCalls any) *liveEntry {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root,
		pluginEntry{llm.Plugin{}, nil},
		pluginEntry{session.Plugin{}, nil},
		pluginEntry{sp.Plugin{}, nil},
		pluginEntry{&systemprompt.Plugin{}, nil},
		pluginEntry{&tools.Plugin{}, nil},
		pluginEntry{toolregistrynative.Plugin{}, nil},
		pluginEntry{&agent.Plugin{}, nil},
	)
	l, _, err := loader.Start(root, loader.Options{
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	l.SetBuiltin("agent-loop", func() cordis.Plugin { return &Plugin{} })
	config := map[string]any{"agents": []any{}}
	if maxParallelToolCalls != nil {
		config["maxParallelToolCalls"] = maxParallelToolCalls
	}
	id, err := l.Create(loader.EntryOptions{"id": "agentloop", "name": "cordis:agent-loop", "config": config}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := l.Store(id)
	if !ok {
		t.Fatalf("entry %s missing", id)
	}
	loop, _ := cordis.Get(root, Key)
	if loop == nil {
		t.Fatalf("agentLoop service missing: %v", entry.Fiber().Error())
	}
	return &liveEntry{loader: l, entry: entry, id: id, loop: loop}
}

// replace applies a complete raw config as the settings editor does.
func (e *liveEntry) replace(next map[string]any) error {
	// DSH `fiber.resolveConfig(next)`: validation and defaults first, so a
	// rejected candidate never reaches the entry.
	if _, err := e.entry.ResolveConfig(next); err != nil {
		return err
	}
	return e.loader.Update(e.id, loader.EntryOptions{"config": next})
}

// update merges a patch over the retained raw config (DSH `liveConfig.update`).
func (e *liveEntry) update(patch map[string]any) error {
	next := map[string]any{}
	raw, _ := e.entry.Config().(map[string]any)
	for key, value := range raw {
		next[key] = value
	}
	for key, value := range patch {
		next[key] = value
	}
	return e.replace(next)
}

func (e *liveEntry) fiber() *cordis.Fiber { return e.entry.Fiber() }

func (e *liveEntry) budget() any {
	if e.loop.Config.MaxParallelToolCalls == nil {
		return nil
	}
	return e.loop.Config.MaxParallelToolCalls.Get()
}

// "updates future scheduler budgets while preserving composed agents and the
// running loop".
func TestSettingsUpdatesSchedulerBudgetsInPlace(t *testing.T) {
	live := bootLive(t, float64(4))
	before := live.fiber()
	if err := live.update(map[string]any{"maxParallelToolCalls": float64(1)}); err != nil {
		t.Fatal(err)
	}
	if live.fiber() != before {
		t.Fatal("the loop was remounted")
	}
	if got := live.budget(); got != float64(1) {
		t.Fatalf("budget %#v", got)
	}
	if live.loop.Config.Agents == nil || len(live.loop.Config.Agents) != 0 {
		t.Fatalf("composed agents %#v", live.loop.Config.Agents)
	}
	if err := live.update(map[string]any{"maxParallelToolCalls": float64(0)}); err == nil {
		t.Fatal("a zero budget was accepted")
	}
	if got := live.budget(); got != float64(1) {
		t.Fatalf("a rejected update changed the budget to %#v", got)
	}
}

// "defaults to ten and restores that default without remounting the loop".
func TestSettingsDefaultsAndRestoresWithoutRemounting(t *testing.T) {
	live := bootLive(t, nil)
	if got := live.budget(); got != float64(DefaultMaxParallelToolCalls) {
		t.Fatalf("initial budget %#v", got)
	}
	if DefaultMaxParallelToolCalls != 10 {
		t.Fatalf("DefaultMaxParallelToolCalls = %d", DefaultMaxParallelToolCalls)
	}
	if err := live.update(map[string]any{"maxParallelToolCalls": float64(2)}); err != nil {
		t.Fatal(err)
	}
	if got := live.budget(); got != float64(2) {
		t.Fatalf("budget %#v", got)
	}
	for _, invalid := range []float64{0, 1.5} {
		if err := live.update(map[string]any{"maxParallelToolCalls": invalid}); err == nil {
			t.Fatalf("budget %v was accepted", invalid)
		}
	}
	if got := live.budget(); got != float64(2) {
		t.Fatalf("a rejected update changed the budget to %#v", got)
	}
	fiber := live.fiber()
	if err := live.replace(map[string]any{"agents": []any{}}); err != nil {
		t.Fatal(err)
	}
	if got := live.budget(); got != float64(DefaultMaxParallelToolCalls) {
		t.Fatalf("restored budget %#v", got)
	}
	if live.loop.Config.MaxParallelToolCalls == nil || live.loop.Config.MaxParallelToolCalls.Get() != float64(DefaultMaxParallelToolCalls) {
		t.Fatalf("service budget %#v", live.loop.Config.MaxParallelToolCalls)
	}
	if live.fiber() != fiber {
		t.Fatal("the replace remounted the loop")
	}
}
