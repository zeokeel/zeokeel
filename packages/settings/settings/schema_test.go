// Port of DSH packages/settings/settings/tests/schema.spec.ts.

package settings

import (
	"reflect"
	"strings"
	"testing"

	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

func TestFormExposesNestedLiveFields(t *testing.T) {
	schema := z.Object(
		z.Field("ordinary", z.String()),
		z.Field("nested", z.Object(z.Field("fixed", z.String()), z.Field("live", z.Number().Volatile()))),
		z.Field("enabled", z.Boolean().Volatile()),
	)
	form := VolatileForm(schema)
	if !reflect.DeepEqual(form.DictKeys, []string{"nested", "enabled"}) {
		t.Fatal(form.DictKeys)
	}
	got := PlainConfig(ProjectForm(form, map[string]any{"ordinary": "hidden", "nested": map[string]any{"fixed": "hidden", "live": 3.0}, "enabled": true}))
	if !reflect.DeepEqual(got, map[string]any{"nested": map[string]any{"live": 3.0}, "enabled": true}) {
		t.Fatal(got)
	}
	if !IsVolatilePath(schema, []string{"nested", "live"}) || IsVolatilePath(schema, []string{"nested", "fixed"}) || IsVolatilePath(schema, nil) {
		t.Fatal("volatile paths")
	}
	if VolatileForm(z.Object(z.Field("fixed", z.String()))) != nil {
		t.Fatal("ordinary-only form")
	}
	expr := map[string]any{"nested": map[string]any{"__jsExpr": "ctx.live"}}
	if got := PlainConfig(ProjectForm(form, expr)); !reflect.DeepEqual(got, expr) {
		t.Fatal(got)
	}
}

func TestFormDetachesAndStripsSecretDefaults(t *testing.T) {
	schema := z.Object(
		z.Field("secret", z.String().Role("secret").Default("hidden").Required()),
		z.Field("rows", z.Array(z.Object(z.Field("name", z.String()), z.Field("token", z.String().Role("secret")))).
			Default([]any{map[string]any{"name": "one", "token": "hidden"}})),
		z.Field("mode", z.Union("one", "two").Default("one")),
	).Volatile()
	form := VolatileForm(schema)
	if strings.Contains(string(form.ToJSON()), "hidden") {
		t.Fatal(string(form.ToJSON()))
	}
	if form.Meta().Volatile() || form.Dict["secret"].Meta().Required() {
		t.Fatal("meta not stripped")
	}
	if !schema.Meta().Volatile() || !strings.Contains(string(schema.ToJSON()), "hidden") {
		t.Fatal("source mutated")
	}
	parsed, err := schema.Validate(map[string]any{"secret": "private", "rows": []any{map[string]any{"name": "two", "token": "private"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"secret": "private", "rows": []any{map[string]any{"name": "two", "token": "private"}}, "mode": "one"}
	if got := PlainConfig(parsed); !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
	if !IsVolatilePath(schema, []string{"rows", "0", "token"}) {
		t.Fatal("volatile root")
	}
	if ProjectForm(form, nil) != nil || !reflect.DeepEqual(PlainConfig(ProjectForm(form, map[string]any{})), map[string]any{}) {
		t.Fatal("projection")
	}
}

func TestFormOmitsObjectWithoutFields(t *testing.T) {
	schema := z.Object()
	if VolatileForm(schema) != nil {
		t.Fatal("form")
	}
	if got := PlainConfig(ProjectForm(schema, map[string]any{"undeclared": true})); !reflect.DeepEqual(got, map[string]any{}) {
		t.Fatal(got)
	}
}
