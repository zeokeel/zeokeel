// Port of the `settings` presentation case in DSH
// packages/experimental/client-ui-cot-translation/tests/activation.host.spec.ts:
// the bundle's preferences belong to the Plugins page, so the controller keeps
// its own instance off the generated Settings pages. DSH mounts `settings`
// after the plugin (`ctx.inject(['settings'], ...)`); this test provides the
// real service afterwards to pin the same late-mount path.

package cottranslation

import (
	"testing"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

func TestKeepsOwnInstanceOffTheGeneratedSettingsPages(t *testing.T) {
	b := activationFixture(t, false)
	forms := dshsettings.New(b.host.Root)
	if _, err := b.host.Root.Provide(dshsettings.Key, forms); err != nil {
		t.Fatal(err)
	}
	b.host.Root.WhenIdle()
	presentation, ok := forms.PresentationOf(b.ui)
	if !ok || presentation.Auto == nil || *presentation.Auto {
		t.Fatalf("presentation %+v %v", presentation, ok)
	}
	// Disabling the bundle withdraws its presentation with the fiber.
	if err := b.ui.Dispose(); err != nil {
		t.Fatal(err)
	}
	b.host.Root.WhenIdle()
	if _, ok := forms.PresentationOf(b.ui); ok {
		t.Fatal("presentation not withdrawn")
	}
}
