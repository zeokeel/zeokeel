package dsl

import (
	"strings"
	"testing"
)

// 一次报出全部错误（ADR-510）：某个资源的结构错误不挡住其他资源后面各步的错误；出错资源自身在后面各步的诊断不再给出
// （结构不对时后面的结果不可靠），引用它的资源也不因它而报 "不存在"。
func TestReportAllErrors(t *testing.T) {
	src := fullApp() + extraKinds
	// 第 2 步：Script 多了未知键；第 5 步：视图引用不存在的字段；第 3 步：表单 Control 没有 scope。
	src = replace(src, "spec: {language: javascript, source:", "spec: {bogus: 1, language: javascript, source:")
	src = replace(src, "sort: [{field: updated_at", "sort: [{field: zz")
	src = replace(src, "      - {type: Control, scope: \"#/properties/name\"}", "      - {type: Control}")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	want := map[string]bool{"Script/pricing step2": false, "View/pipeline step5": false, "Form/opp_form step3": false}
	for _, d := range r.Diagnostics.Errors() {
		k := string(d.Kind) + "/" + d.Name + " step" + string(rune('0'+d.Step))
		if _, ok := want[k]; ok {
			want[k] = true
		}
		// 动作 calc 引用的脚本 pricing 结构有错，但仍然存在：不应报 "不存在"
		if d.Kind == KindAction && strings.Contains(d.Message, "pricing") {
			t.Fatalf("不应因出错的脚本而报引用错误：%s", d)
		}
	}
	for k, ok := range want {
		if !ok {
			t.Errorf("没有报出 %s 的错误；实际：\n%s", k, r.Diagnostics.Error())
		}
	}
}
