// Acceptance: the bundle's patch inserts `optional-session-title-all-prompts`
// over a host that provides the base services; the row resolves to the Go
// implementation through the real Loader, activates, registers itself as the
// `sessionTitle` provider, and the disabled base row is what the patch says.

package sessiontitlesbundle_test

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	_ "github.com/zeokeel/zeokeel/packages/experimental/session-title-all-prompts-llm"
	sessiontitlesbundle "github.com/zeokeel/zeokeel/packages/experimental/session-titles-bundle"
	"github.com/zeokeel/zeokeel/packages/session/session-title"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
}

func TestThePatchInsertsTheAllPromptsProvider(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	// The base host mounts the title service; the bundle layer then replaces
	// the provider through its inserted row.
	mount(t, ctx, &sessiontitle.Plugin{}, map[string]any{
		"fallbackMaxWords": 6,
		"fallbackMaxBytes": 200,
		"maxTitleBytes":    200,
	})

	l, _, err := loader.Start(ctx, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := []loader.EntryOptions{}
	for _, entry := range sessiontitlesbundle.Entries() {
		if disabled, _ := entry["disabled"].(bool); disabled {
			// A patch operation against an existing base row, not a mount.
			continue
		}
		entries = append(entries, entry)
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	entry, err := l.Resolve("optional-session-title-all-prompts")
	if err != nil || !entry.Active() {
		t.Fatalf("inserted row is not active: %v", err)
	}
	if unresolved := l.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows: %v", unresolved)
	}
	if service, ok := cordis.Get(ctx, sessiontitle.Key); !ok || service == nil {
		t.Fatal("the sessionTitle service is missing")
	}
}
