package expr

import (
	"strings"
	"testing"
)

// 写法要点覆盖评测中的 "类型 X 不支持字段访问"：日期分量用 timestamp 的 getXxx(时区)、enum 直接比较字符串、
// ref 不能跨对象取字段、字段级规则中 self 是字段值；正反例与实际编译结果一致。
func TestKnowledgeFieldAccessClaims(t *testing.T) {
	txt := KnowledgeText()
	for _, s := range []string{"getFullYear('Asia/Shanghai')", "getMonth(", "从 0 开始", "self.stage == 'won'", ".value", "跨对象", "字段级"} {
		if !strings.Contains(txt, s) {
			t.Errorf("写法要点缺少 %q", s)
		}
	}
	env := mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfNone))
	for _, ok := range []string{
		"self.close_date.getFullYear('Asia/Shanghai') == 2026",
		"self.close_date.getMonth('Asia/Shanghai') + 1 == 12",
		"self.close_date.getDate('Asia/Shanghai') == 1",
		"self.stage == 'won'",
	} {
		if _, err := env.Compile(ok, AnyResult); err != nil {
			t.Errorf("%q：%v", ok, err)
		}
	}
	for _, bad := range []string{"self.close_date.year == 2026", "self.stage.value == 'won'"} {
		ce := compileErr(t, env, bad, AnyResult)
		if !strings.Contains(ce.Error(), "不支持字段访问") {
			t.Errorf("%q：%v", bad, ce)
		}
	}
	fenv := mustEnv(t, FieldRuleDecls(Field{Name: "end_date", Type: "date"}, OldSelfNone))
	ce := compileErr(t, fenv, "self.end_date >= self.start_date", AnyResult)
	if !strings.Contains(ce.Error(), "类型 timestamp 不支持字段访问") {
		t.Errorf("字段级规则：%v", ce)
	}
}
