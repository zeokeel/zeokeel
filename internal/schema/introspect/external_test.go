package introspect_test

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// 外部对象不在应用 schema 中，漂移检测不检查它（第 10.9.6 节）。
func TestCompareIgnoresExternalObjects(t *testing.T) {
	m := compile(t)
	actual := clone(t, m)
	m.External["obj_x"] = &physical.ExternalTable{ObjectID: "obj_x", Name: "legacy", Connection: "local", Schema: "erp", Table: "t", Key: "k"}
	if d := introspect.Compare(m, actual); len(d) != 0 {
		t.Fatalf("differences: %v", d)
	}
	if d := introspect.Compare(m, introspect.Align(m, actual)); len(d) != 0 {
		t.Fatalf("aligned differences: %v", d)
	}
}
