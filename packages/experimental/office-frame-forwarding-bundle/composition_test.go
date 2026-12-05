// Go-only acceptance test: the bundle's two rows mounted through the real
// Loader over a composed Host transport (gateway, fs, sandbox policy) resolve
// to the Go implementations in patch order and provide their services.

package officeframeforwardingbundle

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/registry"
	officepreview "github.com/zeokeel/zeokeel/packages/experimental/client-ui-office-frame-forwarding"
	frameforwarding "github.com/zeokeel/zeokeel/packages/experimental/frame-forwarding"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// hostServices provides the sandbox policy the Office preview row injects.
type hostServices struct{}

// Name implements cordis.Plugin.
func (hostServices) Name() string { return "test-host-services" }

// Activate provides the sandbox policy.
func (hostServices) Activate(ctx cordis.Context, value cordis.Value) error {
	workspace := "/workspace"
	if config, ok := value.(map[string]any); ok {
		if directory, _ := config["workspaceRoot"].(string); directory != "" {
			workspace = directory
		}
	}
	_, err := cordis.Provide(ctx, sandboxpolicy.Key, &sandboxpolicy.SandboxPolicyService{WorkspaceRoot: workspace})
	return err
}

func TestTheBundleRowsMountThroughTheRealLoader(t *testing.T) {
	workspace := t.TempDir()
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: fslocal.Plugin{}, Config: map[string]any{"cwd": workspace}},
		gatewaytest.Step{Plugin: hostServices{}, Config: map[string]any{"workspaceRoot": workspace}},
	)
	l, _, err := loader.Start(h.Root, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]loader.EntryOptions, 0, len(Rows))
	for _, row := range Rows {
		entries = append(entries, loader.EntryOptions{"id": row.ID, "name": row.Name})
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	h.Root.WhenIdle()
	for _, row := range Rows {
		entry, err := l.Resolve(row.ID)
		if err != nil || !entry.Active() {
			t.Fatalf("row %s did not activate: %v", row.ID, err)
		}
	}
	if _, ok := cordis.Get(h.Root, frameforwarding.Key); !ok {
		t.Fatal("the frameForwarding service is not mounted")
	}
	if _, ok := cordis.Get(h.Root, officepreview.Key); !ok {
		t.Fatal("the officePreview service is not mounted")
	}
}
