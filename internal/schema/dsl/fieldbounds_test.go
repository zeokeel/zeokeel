package dsl

import "testing"

// 字段约束互相矛盾（没有任何值能满足）或超出平台上限时校验失败（ADR-508，由 DSL 变异测试发现：
// minLength: 1<<40 曾使生成能力示例时分配数 TB 内存）。
func TestFieldBoundsConflicts(t *testing.T) {
	cases := []struct{ field, path, msg string }{
		{"{type: string, title: 名, minLength: 5, maxLength: 3}", "/minLength", "不能大于 maxLength"},
		{"{type: string, title: 名, maxLength: 1099511627776}", "/maxLength", "上限"},
		{"{type: string, title: 名, minLength: 1099511627776}", "/minLength", "上限"},
		{"{type: integer, title: 数, minimum: 10, maximum: 1}", "/minimum", "不能大于 maximum"},
		{"{type: integer, title: 数, exclusiveMinimum: 5, maximum: 5}", "/exclusiveMinimum", "没有值"},
		{"{type: number, title: 数, minimum: 5, exclusiveMaximum: 5}", "/exclusiveMaximum", "没有值"},
		{"{type: integer, title: 数, multipleOf: 0}", "/multipleOf", "大于 0"},
		{"{type: integer, title: 数, minimum: 1, maximum: 2, multipleOf: 5}", "/multipleOf", "没有值"},
		{"{type: array, title: 多, x-zeokeel-type: multienum, items: {type: string, enum: [a, b]}, minItems: 3, maxItems: 2}", "/minItems", "不能大于 maxItems"},
		{"{type: array, title: 多, x-zeokeel-type: multienum, items: {type: string, enum: [a, b]}, maxItems: 1099511627776}", "/maxItems", "上限"},
		{"{type: array, title: 多, x-zeokeel-type: multienum, items: {type: string, enum: [a, b]}, minItems: 3, uniqueItems: true}", "/minItems", "枚举只有 2 个"},
	}
	for _, c := range cases {
		src := replace(m1App, "      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}\n",
			"      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}\n      bad: "+c.field+"\n")
		r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeFieldType, "/spec/schema/properties/bad"+c.path, c.msg)
	}
	// 相等的上下界、能取到倍数的范围是合法的。
	for _, f := range []string{"{type: string, title: 名, minLength: 3, maxLength: 3}", "{type: integer, title: 数, minimum: 1, maximum: 10, multipleOf: 5}",
		"{type: number, title: 数, exclusiveMinimum: 0, maximum: 1}"} {
		src := replace(m1App, "      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}\n",
			"      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}\n      ok: "+f+"\n")
		if r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
			t.Fatalf("%s 应通过：%s", f, r.Diagnostics.Error())
		}
	}
}
