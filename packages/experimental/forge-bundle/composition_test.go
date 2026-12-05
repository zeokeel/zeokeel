// Go-only acceptance test: the bundle's seven rows mounted through the real
// Loader over a host that provides the services they inject resolve to the Go
// implementations in patch order and activate.

package forgebundle_test

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	_ "github.com/zeokeel/zeokeel/packages/experimental/client-ui-forge"
	_ "github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgebundle "github.com/zeokeel/zeokeel/packages/experimental/forge-bundle"
	_ "github.com/zeokeel/zeokeel/packages/experimental/forge-github"
	_ "github.com/zeokeel/zeokeel/packages/experimental/forge-gitlab"
	_ "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	_ "github.com/zeokeel/zeokeel/packages/experimental/tool-worktree"
	_ "github.com/zeokeel/zeokeel/packages/experimental/worktree"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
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

func TestTheSevenRowsMountThroughTheRealLoader(t *testing.T) {
	root := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })

	mount(t, ctx, &session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &agent.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, &toolregistrynative.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, map[string]any{"cwd": root})
	mount(t, ctx, subprocesslocal.Plugin{}, nil)
	mount(t, ctx, &sandboxlocal.Plugin{}, nil)
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access", "workspaceRoot": root})
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": root})
	mount(t, ctx, typertregistry.Plugin{}, nil)
	mount(t, ctx, gateway.Plugin{}, nil)

	l, _, err := loader.Start(ctx, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := []loader.EntryOptions{}
	for _, entry := range forgebundle.Entries() {
		entries = append(entries, entry)
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	for _, row := range forgebundle.Rows {
		entry, err := l.Resolve(row.ID)
		if err != nil || !entry.Active() {
			t.Fatalf("row %s is not active: %v", row.ID, err)
		}
	}
	if unresolved := l.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows: %v", unresolved)
	}
}
