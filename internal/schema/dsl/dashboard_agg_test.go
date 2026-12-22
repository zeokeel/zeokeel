package dsl

import (
	"encoding/json"
	"testing"
)

// 单对象部件的 aggregate 与多来源一样检查分组与指标字段，并按 aggregate 能力的参数定义检查（ADR-509）。
func TestDashboardSingleAggregate(t *testing.T) {
	cases := []struct{ old, new, path, msg string }{
		{"aggregate: {metrics: [{fn: count, as: n}]}}", "aggregate: {metrics: [{fn: sum, field: nope, as: n}]}}", "/spec/dashboard/widgets/0/aggregate/metrics/0/field", "nope"},
		{"aggregate: {metrics: [{fn: count, as: n}]}}", "aggregate: {groupBy: [zz], metrics: [{fn: count, as: n}]}}", "/spec/dashboard/widgets/0/aggregate/groupBy/0", "zz"},
		{"aggregate: {metrics: [{fn: count, as: n}]}}", "aggregate: {metrics: [{fn: count, as: n}, {fn: count, as: n}]}}", "/spec/dashboard/widgets/0/aggregate/metrics/1/as", "n"},
	}
	for _, c := range cases {
		r := validate(t, replace(m4ViewsApp(), c.old, c.new), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 5, CodeReference, c.path, c.msg)
	}
	// 有能力定义时按 inputSchema 检查（未知参数、类型）。
	own := func(*App) map[string]json.RawMessage {
		return map[string]json.RawMessage{"crm.task.aggregate": json.RawMessage(`{"type":"object","additionalProperties":false,
			"properties":{"metrics":{"type":"array"},"groupBy":{"type":"array"},"filter":{"type":"object"},"limit":{"type":"integer","maximum":1000}}}`)}
	}
	r := validate(t, replace(m4ViewsApp(), "aggregate: {metrics: [{fn: count, as: n}]}}", "aggregate: {metrics: [{fn: count, as: n}], top: 3}}"),
		Options{Features: FeaturesAll, Expr: fakeExpr{}, OwnCapabilities: own})
	expectDiag(t, r, 5, CodeCallArgs, "/spec/dashboard/widgets/0/aggregate", "top")
	if r := validate(t, m4ViewsApp(), Options{Features: FeaturesAll, Expr: fakeExpr{}, OwnCapabilities: own}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}
