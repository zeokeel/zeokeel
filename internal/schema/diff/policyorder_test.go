package diff_test

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// 组成明细的 RLS 策略引用父表（第 8.10 节，ADR-060）：新建表时，策略引用了另一张新表的表排在被引用表之后。
func TestCreateTableOrderByPolicyRef(t *testing.T) {
	target := physical.Empty("crm")
	target.Tables["o1"] = &physical.Table{ObjectID: "o1", Name: "a_line",
		Policies: []*physical.Policy{{Name: "rls_a", Using: `EXISTS (SELECT 1 FROM "app_crm"."z_order" p WHERE p."id" = "order")`}}}
	target.Tables["o2"] = &physical.Table{ObjectID: "o2", Name: "z_order", Policies: []*physical.Policy{{Name: "rls_z", Using: "true"}}}
	target.Tables["o3"] = &physical.Table{ObjectID: "o3", Name: "b_other", Policies: []*physical.Policy{}}
	ops := diff.Diff(diff.Input{Cur: physical.Empty("crm"), Target: target})
	var got []string
	for _, o := range ops {
		if o.Kind == diff.CreateTable {
			got = append(got, o.Table)
		}
	}
	if len(got) != 3 || got[0] != "b_other" || got[1] != "z_order" || got[2] != "a_line" {
		t.Fatalf("建表顺序 = %v", got)
	}
}
