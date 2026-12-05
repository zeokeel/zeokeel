// Port of DSH packages/experimental/webhook/tests/loader-composition.spec.ts.
//
// DSH's spec writes a cordis.yml, mounts the Loader with module stubs, and
// asserts the default Service export plus an effect-scoped rule activate. Go has
// no YAML document loader in third_party/loader, so the same row list is mounted
// as entry options (the way the shipping loader composes a patch list), and the
// six stubbed host services come from the package's Go-only Deps seam instead of
// `ctx.provide` (see deps.go).

package webhook_test

import (
	"context"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/experimental/webhook"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// namedStub is an empty named service: enough for `inject` availability.
type namedStub struct{ name string }

func (s namedStub) Name() string { return s.name }

// fixtureRulePlugin is the spec's second fixture: a row that injects
// `webhookRuntime` and registers one rule.
type fixtureRulePlugin struct {
	called chan struct{}
}

func (*fixtureRulePlugin) Name() string { return "fixture-rule" }

func (*fixtureRulePlugin) Inject() []string { return []string{webhook.ServiceName} }

func (p *fixtureRulePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	runtime, err := ctx.Require(webhook.Key)
	if err != nil {
		return err
	}
	_, err = runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("loader-rule"), Kind: "fixture",
		Run: func(context.Context, webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			select {
			case p.called <- struct{}{}:
			default:
			}
			return nil, nil
		},
	})
	return err
}

func TestLoadsTheDefaultServiceExportAndAnEffectScopedRule(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })

	called := make(chan struct{}, 1)
	rule := &fixtureRulePlugin{called: called}
	deps := webhook.Deps{}

	// The spec's `fixture-dependencies` row provides the six host services the
	// runtime injects; Go's Deps seam supplies their behavior, so named stubs are
	// enough to satisfy `inject` here.
	for _, service := range webhook.Inject {
		if _, err := cordis.ProvideService(root, namedStub{name: service}); err != nil {
			t.Fatalf("provide %s: %v", service, err)
		}
	}

	l, _, err := loader.Start(root, loader.Options{
		Lookup: func(name string) (registry.Factory, bool) {
			switch name {
			case webhook.PackageName:
				return func() cordis.Plugin { return &webhook.Plugin{Deps: &deps} }, true
			case "fixture-rule":
				return func() cordis.Plugin { return rule }, true
			}
			return nil, false
		},
	})
	if err != nil {
		t.Fatalf("start loader: %v", err)
	}
	if err := l.Mount([]loader.EntryOptions{
		{"id": "webhook", "name": webhook.PackageName},
		{"id": "fixture-rule", "name": "fixture-rule"},
	}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	for _, entry := range l.Entries() {
		if !entry.Active() {
			t.Fatalf("row %s did not activate: %v", entry.LocalID(), entry.ActivationError())
		}
	}

	runtime, ok := root.Get(webhook.Key)
	if !ok || runtime == nil {
		t.Fatal("ctx.webhookRuntime is not provided")
	}
	if err := runtime.Dispatch(webhook.VerifiedWebhookDelivery{
		Kind:       "fixture",
		Source:     webhook.NewWebhookSourceID("loader"),
		DeliveryID: webhook.NewWebhookDeliveryID("loader-delivery"),
		Event:      map[string]any{},
		ReceivedAt: 1,
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("the loader-registered rule was not invoked")
	}

	// Unloading the composition disposes the effect-scoped registration: the
	// runtime refuses later work.
	if err := root.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if err := runtime.Dispatch(webhook.VerifiedWebhookDelivery{
		Kind: "fixture", Source: "loader", DeliveryID: "after", Event: map[string]any{}, ReceivedAt: 1,
	}); err == nil {
		t.Fatal("dispatch after disposal succeeded")
	}
}
