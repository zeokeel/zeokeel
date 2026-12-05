// Port of DSH packages/experimental/worktree/tests/settings.spec.ts: the
// service's Plugins page is the Forge panel's row page, not a generated
// Settings page.

package worktree

import (
	"os"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

func TestKeepsItsOwnInstanceOffTheGeneratedSettingsPages(t *testing.T) {
	requireTools(t)
	root, err := os.MkdirTemp("", "dsh-worktree-settings-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	w := base(t, root, "danger-full-access")
	forms := dshsettings.New(w.root)
	_, err = w.root.Provide(dshsettings.Key, forms)
	must(t, err)
	fiber := mount(t, w.root, &Plugin{}, nil)
	w.root.WhenIdle()
	presentation, ok := forms.PresentationOf(fiber)
	if !ok || presentation.Auto == nil || *presentation.Auto {
		t.Fatalf("presentation %+v %v", presentation, ok)
	}
	must(t, fiber.Dispose())
	w.root.WhenIdle()
	if _, ok := forms.PresentationOf(fiber); ok {
		t.Fatal("presentation not withdrawn")
	}
	if _, ok := cordis.Get(w.root, Key); ok {
		t.Fatal("service still provided")
	}
}
