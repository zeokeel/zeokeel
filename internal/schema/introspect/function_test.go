package introspect_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// 汇总函数也是托管对象（第 6.14 节）：缺失或函数体不同阻止迁移；多出的 rollup_ 函数只报告。
func TestCompareFunctions(t *testing.T) {
	m := physical.Empty("crm")
	m.Functions = []*physical.Function{{Name: "rollup_a_b", Kind: physical.FunctionRollup, Definition: "UPDATE x SET y = 1 WHERE id = $1"}}
	act := physical.Empty("crm")
	ds := introspect.Differences(introspect.Compare(m, act))
	if !ds.Blocking() || !strings.Contains(ds.String(), "缺少函数 rollup_a_b") {
		t.Fatalf("缺失: %s", ds)
	}
	act.Functions = []*physical.Function{{Name: "rollup_a_b", Definition: " UPDATE x SET y = 1 WHERE id = $1\n"}}
	if ds := introspect.Compare(m, act); len(ds) != 0 {
		t.Fatalf("相同（忽略首尾空白）: %v", ds)
	}
	act.Functions = []*physical.Function{{Name: "rollup_a_b", Definition: "UPDATE x SET y = 2 WHERE id = $1"}, {Name: "rollup_z", Definition: "x"}}
	ds = introspect.Differences(introspect.Compare(m, act))
	if !ds.Blocking() || !strings.Contains(ds.String(), "函数 rollup_a_b 定义不同") || !strings.Contains(ds.String(), "多出函数 rollup_z") {
		t.Fatalf("不同: %s", ds)
	}
	// Align 保留定义相同的函数（diff 不重建），缺失或不同的不出现（diff 会 CREATE OR REPLACE）。
	act.Functions = []*physical.Function{{Name: "rollup_a_b", Definition: "UPDATE x SET y = 1 WHERE id = $1"}}
	if a := introspect.Align(m, act); len(a.Functions) != 1 || a.Functions[0] != m.Functions[0] {
		t.Fatalf("对齐 = %+v", a.Functions)
	}
	act.Functions[0].Definition = "other"
	if a := introspect.Align(m, act); len(a.Functions) != 0 {
		t.Fatalf("不同的函数不应对齐: %+v", a.Functions)
	}
}
