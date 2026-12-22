package dsl_test

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// ADR-512：Restrict 只保留指定对象（遍历只见它们），按名字查找仍在完整应用中进行。
func TestRestrictKeepsLookups(t *testing.T) {
	r := dsl.ValidateSource([]byte(st.RichApp(3)), dsl.Options{AppKey: st.Key, APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	if r.App == nil {
		t.Fatal(r.Diagnostics.Error())
	}
	sub := r.App.Restrict([]string{"o2"})
	if len(sub.Objects) != 1 || sub.Objects[0].Metadata.Name != "o2" {
		t.Fatalf("Objects = %v", sub.Objects)
	}
	if sub.Object("o1") == nil || sub.Object("o0") == nil {
		t.Fatal("按名字查找应在完整应用中进行")
	}
	if len(r.App.Objects) != 3 {
		t.Fatalf("原应用不应被修改：%d", len(r.App.Objects))
	}
	if sub.Key != r.App.Key || sub.Group() != r.App.Group() {
		t.Fatal("应用键与分组应保留")
	}
}
