// Port of DSH packages/computer-use/computer-use/tests/registry.spec.ts.

package computeruse

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

const (
	mcp    = ComputerUseProviderName("playwright-mcp")
	native = ComputerUseProviderName("stagehand")
)

func mount(t *testing.T) (cordis.Context, *ComputerUseRegistry) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("computerUse not provided")
	}
	return root, service
}

func name(r *ComputerUseRegistry) string {
	n, ok := r.ProviderName()
	if !ok {
		return "<undefined>"
	}
	return string(n)
}

func TestRejectsASecondProviderAndPermitsRegistrationAfterDisposal(t *testing.T) {
	ctx, r := mount(t)
	if got := name(r); got != "<undefined>" {
		t.Fatal(got)
	}
	dispose, err := r.Register(ctx, mcp)
	if err != nil {
		t.Fatal(err)
	}
	if got := name(r); got != string(mcp) {
		t.Fatal(got)
	}
	if _, err := r.Register(ctx, mcp); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatal(err)
	}
	if _, err := r.Register(ctx, native); err == nil || !strings.Contains(err.Error(), "playwright-mcp") {
		t.Fatal(err)
	}
	dispose()
	if got := name(r); got != "<undefined>" {
		t.Fatal(got)
	}
	disposeNative, err := r.Register(ctx, native)
	if err != nil {
		t.Fatal(err)
	}
	dispose()
	if got := name(r); got != string(native) {
		t.Fatal(got)
	}
	disposeNative()
	if got := name(r); got != "<undefined>" {
		t.Fatal(got)
	}
}

type provider struct{}

func (provider) Name() string     { return "test-computer-use-provider" }
func (provider) Inject() []string { return []string{ServiceName} }
func (provider) Activate(ctx cordis.Context, _ cordis.Value) error {
	r, _ := cordis.Get(ctx, Key)
	_, err := r.Register(ctx, mcp)
	return err
}

func TestReleasesAProviderContributionWhenItsPluginUnloads(t *testing.T) {
	ctx, r := mount(t)
	fiber, err := ctx.Plugin(provider{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := name(r); got != string(mcp) {
		t.Fatal(got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := name(r); got != "<undefined>" {
		t.Fatal(got)
	}
	if _, err := r.Register(ctx, native); err != nil {
		t.Fatal(err)
	}
	if got := name(r); got != string(native) {
		t.Fatal(got)
	}
}
