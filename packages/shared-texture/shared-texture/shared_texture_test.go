// Port of DSH packages/shared-texture/shared-texture/tests/shared-texture.spec.ts.

package sharedtexture

import (
	"context"
	"errors"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type stubClaim struct{ released int }

func (*stubClaim) Capabilities(context.Context, time.Duration) (SharedTextureCapabilities, error) {
	return SharedTextureCapabilities{Supported: false, Reason: "stub"}, nil
}
func (*stubClaim) NativeSink(context.Context, time.Duration) (SharedTextureNativeSink, error) {
	return SharedTextureNativeSink{}, errors.New("stub")
}
func (*stubClaim) AdapterLUID(context.Context, time.Duration) (string, bool, error) {
	return "", false, nil
}
func (c *stubClaim) Release() { c.released++ }

type stubTexture struct{ claim *stubClaim }

func (s *stubTexture) Claim(cordis.Context) (SharedTextureClaim, error) { return s.claim, nil }

type providerPlugin struct{ texture *stubTexture }

func (providerPlugin) Name() string { return "provider" }
func (p providerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return Provide(ctx, p.texture)
}

func TestProvidedAndWithdrawn(t *testing.T) {
	ctx := cordis.Root()
	defer func() { _ = ctx.DisposeAll() }()
	texture := &stubTexture{&stubClaim{}}
	fiber, err := ctx.Plugin(providerPlugin{texture}, nil)
	if err != nil {
		t.Fatal(err)
	}
	service, ok := ctx.Get(Key)
	if !ok {
		t.Fatal("not provided")
	}
	if claim, _ := service.Claim(ctx); claim != texture.claim {
		t.Fatal("claim")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctx.Get(Key); ok {
		t.Fatal("still provided")
	}
}

func TestLoaderEntryProvidesNothing(t *testing.T) {
	ctx := cordis.Root()
	defer func() { _ = ctx.DisposeAll() }()
	if _, err := ctx.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctx.Get(Key); ok {
		t.Fatal("provided")
	}
}
