package introspect

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// 回收站中的列（_trash_<字段短码>）由回收站登记管理，不是漂移（第 6.12、6.14 节）。
func TestCompareIgnoresTrashColumns(t *testing.T) {
	exp := physical.Empty("crm")
	exp.Tables["o"] = &physical.Table{Name: "t", Columns: []*physical.Column{{Name: "a", PGType: "text"}}}
	act := physical.Empty("crm")
	act.Tables["t"] = &physical.Table{Name: "t", Columns: []*physical.Column{{Name: "a", PGType: "text"}, {Name: "_trash_abc", PGType: "text"}, {Name: "x", PGType: "text"}}}
	ds := Compare(exp, act)
	if len(ds) != 1 || ds[0].Name != "t.x" || ds[0].Blocking {
		t.Fatalf("差异 = %v", ds)
	}
}
