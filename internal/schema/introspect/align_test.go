package introspect

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

func strp(s string) *string { return &s }

// Align 把实际结构按名字对齐到期望模型的稳定 ID（漂移修复用 diff 计算修复操作，第 6.14 节）：
// 定义等价（规范化后相同）的对象取期望值；多出的列、表与非托管索引不出现（只报告，不修复）；多出的托管索引与外键带 extra: ID。
func TestAlign(t *testing.T) {
	exp := physical.Empty("crm")
	exp.Tables["obj_1"] = &physical.Table{ObjectID: "obj_1", Name: "t", RLS: true,
		Columns: []*physical.Column{{FieldID: "sys:id", Name: "id", PGType: "uuid", NotNull: true, Default: strp("uuidv7()")},
			{FieldID: "fld_a", Name: "a", PGType: "text", Default: strp("'x'::text")}, {FieldID: "fld_b", Name: "b", PGType: "text"}},
		Indexes:  []*physical.Index{{ID: "auto:pk:obj_1", Name: "pk_t", Columns: []string{"id"}, Unique: true, Primary: true, Method: "btree"}},
		Policies: []*physical.Policy{{Name: "rls_t", Command: "ALL", Roles: []string{"r"}, Using: "(owner_id = U)", WithCheck: "true"}}}
	act := physical.Empty("crm")
	act.Tables["t"] = &physical.Table{Name: "t", RLS: true,
		Columns: []*physical.Column{{Name: "id", PGType: "uuid", NotNull: true, Default: strp("uuidv7()"), NotNullConstraint: "t_id_not_null"},
			{Name: "a", PGType: "text", Default: strp("'y'::text")}, {Name: "extra", PGType: "text"}},
		Indexes: []*physical.Index{{Name: "pk_t", Columns: []string{"id"}, Unique: true, Primary: true, Method: "btree"},
			{Name: "ix_bogus", Columns: []string{"a"}, Method: "btree"}, {Name: "my_idx", Columns: []string{"a"}, Method: "btree"}},
		Policies: []*physical.Policy{{Name: "rls_t", Command: "ALL", Roles: []string{"r"}, Using: "owner_id = U", WithCheck: "true"}}}
	al := Align(exp, act)
	at := al.Tables["obj_1"]
	if at == nil || len(al.Tables) != 1 {
		t.Fatalf("表 = %+v", al.Tables)
	}
	if len(at.Columns) != 2 || at.Columns[0].FieldID != "sys:id" || at.Columns[0].NotNullConstraint != "" || *at.Columns[1].Default != "'y'::text" {
		t.Fatalf("列 = %+v %+v", at.Columns[0], at.Columns[1])
	}
	if len(at.Indexes) != 2 || at.Indexes[0].ID != "auto:pk:obj_1" || at.Indexes[1].ID != "extra:ix_bogus" {
		t.Fatalf("索引 = %+v", at.Indexes)
	}
	if at.Policies[0] != exp.Tables["obj_1"].Policies[0] {
		t.Fatal("等价的策略应取期望值")
	}
	// 缺失的表不出现。
	exp.Tables["obj_2"] = &physical.Table{ObjectID: "obj_2", Name: "u"}
	if Align(exp, act).Tables["obj_2"] != nil {
		t.Fatal("缺失的表不应出现")
	}
}
