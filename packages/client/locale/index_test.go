// Port of DSH packages/client/locale/tests/config.host.spec.ts (Host cases).

package locale

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// dshConfigJSON is `Config.toJSON()` of the published
// @deepseek-ai/dsh-client-locale@0.2.3-alpha.3 build.
const dshConfigJSON = `{"uid":5,"refs":{"4":{"type":"string","meta":{"pattern":{"source":"^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8})*$","flags":"u"},"required":false,"volatile":true}},"5":{"type":"object","meta":{"default":{}},"dict":{"preference":4}}}}`

func normalizeRefs(t *testing.T, raw []byte) any {
	t.Helper()
	var doc struct {
		UID  int64                      `json:"uid"`
		Refs map[string]json.RawMessage `json:"refs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("toJSON: %v: %s", err, raw)
	}
	uids := make([]int64, 0, len(doc.Refs))
	for key := range doc.Refs {
		uid, _ := strconv.ParseInt(key, 10, 64)
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	rank := map[float64]float64{}
	for i, uid := range uids {
		rank[float64(uid)] = float64(i)
	}
	refs := make([]any, len(uids))
	for i, uid := range uids {
		var node map[string]any
		_ = json.Unmarshal(doc.Refs[strconv.FormatInt(uid, 10)], &node)
		if v, ok := node["inner"].(float64); ok {
			node["inner"] = rank[v]
		}
		if dict, ok := node["dict"].(map[string]any); ok {
			for k, v := range dict {
				dict[k] = rank[v.(float64)]
			}
		}
		refs[i] = node
	}
	return map[string]any{"root": rank[float64(doc.UID)], "refs": refs}
}

func TestConfigSchemaMatchesDSH(t *testing.T) {
	if got, want := normalizeRefs(t, ConfigSchema.ToJSON()), normalizeRefs(t, []byte(dshConfigJSON)); !reflect.DeepEqual(got, want) {
		t.Fatalf("toJSON = %s", ConfigSchema.ToJSON())
	}
}

func plain(v any) any {
	switch x := v.(type) {
	case *cosmokit.Volatile:
		return plain(x.Get())
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			if p := plain(item); p != nil {
				out[k] = p
			}
		}
		return out
	}
	return v
}

// registers an open locale preference with the Host settings lifecycle
func TestOpenLocalePreference(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(&Plugin{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if got := plain(fiber.Config()); !reflect.DeepEqual(got, map[string]any{}) {
		t.Fatalf("effective = %#v", got)
	}
	for _, preference := range []string{"en", "pt-BR"} {
		if err := fiber.Update(map[string]any{"preference": preference}); err != nil {
			t.Fatal(err)
		}
		if got := plain(fiber.Config()); !reflect.DeepEqual(got, map[string]any{"preference": preference}) {
			t.Fatalf("effective = %#v", got)
		}
	}
	for _, bad := range []string{"bad locale", "123"} {
		if err := fiber.Update(map[string]any{"preference": bad}); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// Port of `keeps its own instance off the generated Settings pages`
// (DSH omitsGeneratedPage) against the real `settings` service.
func TestSettingsPresentation(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := dshsettings.New(root)
	if _, err := root.Provide(dshsettings.Key, forms); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, nil)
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
