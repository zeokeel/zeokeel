package naming

import (
	"testing"
	"time"
)

func TestFindHold(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	holds := []NameHold{
		{Table: "customer", OwnerID: "obj_A", Until: now.Add(24 * time.Hour), Reason: HoldTrash},
		{Table: "customer", Column: "phone", OwnerID: "fld_B", Until: now.Add(-time.Hour), Reason: HoldAlias},
		{Table: "customer", Column: "mobile", OwnerID: "fld_C", Reason: HoldReleasedInMigration},
	}
	if h := FindHold(holds, "customer", "", "obj_X", now); h == nil || h.Reason != HoldTrash {
		t.Fatalf("回收站中的表名应被占用: %+v", h)
	}
	if h := FindHold(holds, "customer", "", "obj_A", now); h != nil {
		t.Fatal("同一稳定 ID 可以使用自己的旧名")
	}
	if h := FindHold(holds, "customer", "phone", "fld_X", now); h != nil {
		t.Fatal("过期的别名不再占用")
	}
	if h := FindHold(holds, "customer", "mobile", "fld_X", now); h == nil {
		t.Fatal("同一次迁移中释放的名字不得重用")
	}
	if h := FindHold(holds, "lead", "", "obj_X", now); h != nil {
		t.Fatal("无关名字")
	}
}
