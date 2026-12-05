package uisettingsaccount

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

func activate(t *testing.T, config map[string]any) (cordis.Context, *cordis.Fiber) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	return root, fiber
}

func plain(v any) any {
	switch x := v.(type) {
	case *cosmokit.Volatile:
		return plain(x.Get())
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			out[k] = plain(item)
		}
		return out
	}
	return v
}

func effective(t *testing.T, fiber *cordis.Fiber) map[string]any {
	t.Helper()
	m, _ := plain(fiber.Config()).(map[string]any)
	return m
}

func rejects(t *testing.T, configs ...map[string]any) {
	t.Helper()
	for _, c := range configs {
		if _, err := Config.Validate(c); err == nil {
			t.Fatalf("%v accepted", c)
		}
	}
}

func TestConfigAndContactGlobal(t *testing.T) {
	root, fiber := activate(t, map[string]any{})
	got := effective(t, fiber)
	want := map[string]any{"contactFormUrl": "https://trtgsjkv6r.feishu.cn/share/base/form/shrcnlCoGElW7MQznGy9r3YYXcg?hide_uid=1&hide_device_info=1&hide_harness_version=1",
		"contactSource": "", "version": 1.0, "step": "welcome", "usage": "compact", "developerTools": false}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v", k, got[k])
		}
	}
	rejects(t, map[string]any{"contactFormUrl": "http://example.com/"}, map[string]any{"contactFormUrl": "https://example.com"},
		map[string]any{"version": 2.0}, map[string]any{"step": "later"}, map[string]any{"purpose": "games"})
	if _, err := Config.Validate(map[string]any{"purpose": nil, "process": "standard", "completion": "api-key"}); err != nil {
		t.Fatal(err)
	}
	table := &webserver.IndexInjectionTable{}
	root.Emit(webserver.EventIndexInject, table, nil)
	if len(table.Rows) != 1 || table.Rows[0].Kind != webserver.KindGlobal || table.Rows[0].Name != ContactConfigGlobal ||
		!reflect.DeepEqual(table.Rows[0].Value, map[string]any{"contactFormUrl": want["contactFormUrl"], "contactSource": ""}) {
		t.Fatalf("%+v", table.Rows)
	}
	_ = fiber.Dispose()
	table = &webserver.IndexInjectionTable{}
	root.Emit(webserver.EventIndexInject, table, nil)
	if len(table.Rows) != 0 {
		t.Fatal("row survives disposal")
	}
}

// Port of `keeps its own instance off the generated Settings pages`
// (DSH omitsGeneratedPage) against the real `settings` service.
func TestKeepsOffGeneratedSettingsPages(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := dshsettings.New(root)
	if _, err := root.Provide(dshsettings.Key, forms); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	presentation, ok := forms.PresentationOf(fiber)
	if !ok || presentation.Auto == nil || *presentation.Auto {
		t.Fatalf("presentation %+v %v", presentation, ok)
	}
	_ = fiber.Dispose()
	root.WhenIdle()
	if _, ok := forms.PresentationOf(fiber); ok {
		t.Fatal("presentation not withdrawn")
	}
}
