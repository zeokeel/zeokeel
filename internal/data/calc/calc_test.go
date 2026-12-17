package calc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
)

func TestRoundHalfEven(t *testing.T) {
	cases := []struct {
		in    float64
		scale int
		want  string
	}{
		{2.675, 2, "2.68"}, {2.665, 2, "2.66"}, {2.5, 0, "2"}, {3.5, 0, "4"}, {-2.5, 0, "-2"},
		{1.005, 2, "1.00"}, {10, 2, "10.00"}, {0.125, 2, "0.12"}, {0.135, 2, "0.14"}, {123.4, 6, "123.400000"}, {-0.004, 2, "0.00"},
	}
	for _, c := range cases {
		if got := RoundHalfEven(c.in, c.scale); got != c.want {
			t.Errorf("RoundHalfEven(%v, %d) = %s, want %s", c.in, c.scale, got, c.want)
		}
	}
}

func TestAutonumber(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	at := time.Date(2026, 1, 5, 9, 0, 0, 0, loc)
	if got := FormatAutonumber("OPP-{yyyy}{mm}{dd}-{seq:6}", at, 42); got != "OPP-20260105-000042" {
		t.Fatal(got)
	}
	if got := FormatAutonumber("{yy}-{seq:2}-{seq}", at, 123); got != "26-123-123" {
		t.Fatal(got)
	}
	for reset, want := range map[string]string{"": "", "never": "", "yearly": "2026", "monthly": "2026-01"} {
		if got := ScopeKey(reset, at); got != want {
			t.Errorf("%s: %q", reset, got)
		}
	}
}

func testObject() *model.Object {
	return &model.Object{Name: "line", Fields: []*model.Field{
		{Name: "price", Type: model.TypeMoney, Scale: 2},
		{Name: "qty", Type: model.TypeInteger},
		{Name: "total", Type: model.TypeMoney, Scale: 2, Formula: "self.subtotal * 1.13"},
		{Name: "subtotal", Type: model.TypeMoney, Scale: 2, Formula: "self.price * double(self.qty)"},
		{Name: "ratio", Type: model.TypeDecimal, Scale: 6, Formula: "self.price / double(self.qty)"},
		{Name: "label", Type: model.TypeText, Formula: `"x" + string(self.qty)`},
		{Name: "due", Type: model.TypeDate, Formula: "addDays(self.created_at, 3)"},
	}}
}

func TestEvaluateFormulasInDependencyOrder(t *testing.T) {
	eng := expr.NewEngine(expr.EngineOptions{})
	c := New(eng, time.UTC)
	o := testObject()
	rec := map[string]any{"price": "10.00", "qty": int64(3), "created_at": "2026-12-10T08:00:00Z"}
	warns, err := c.Formulas(context.Background(), o, rec, &expr.User{ID: "u"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rec["subtotal"] != "30.00" || rec["total"] != "33.90" || rec["ratio"] != "3.333333" || rec["label"] != "x3" || rec["due"] != "2026-12-13" {
		t.Fatalf("%v", rec)
	}
	if len(warns) != 0 {
		t.Fatal(warns)
	}
	// 除以 0：字段写 NULL 并返回警告，不阻止写入（第 7.6 节）
	rec = map[string]any{"price": "10.00", "qty": int64(0), "created_at": "2026-12-10T08:00:00Z"}
	warns, err = c.Formulas(context.Background(), o, rec, &expr.User{ID: "u"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := rec["ratio"]; !ok || v != nil {
		t.Fatalf("ratio 应为 NULL: %v", rec)
	}
	if len(warns) != 1 || warns[0].Field != "ratio" || warns[0].Code != "formula_error" {
		t.Fatalf("%+v", warns)
	}
}

func TestFormulaCycle(t *testing.T) {
	o := &model.Object{Name: "x", Fields: []*model.Field{
		{Name: "a", Type: model.TypeInteger, Formula: "self.b + 1"},
		{Name: "b", Type: model.TypeInteger, Formula: "self.a + 1"},
	}}
	c := New(expr.NewEngine(expr.EngineOptions{}), time.UTC)
	_, err := c.Formulas(context.Background(), o, map[string]any{}, &expr.User{ID: "u"}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "环") {
		t.Fatal(err)
	}
}

func TestValidate(t *testing.T) {
	o := &model.Object{Name: "x",
		Fields: []*model.Field{
			{Name: "amount", Type: model.TypeMoney, Scale: 2, Validations: []model.Validation{{Rule: "self >= 0.0", Message: "金额不能为负"}}},
			{Name: "reason", Type: model.TypeText},
			{Name: "stage", Type: model.TypeEnum, Enum: []string{"a", "b"}},
		},
		Required: []string{"stage"},
		Validations: []model.Validation{
			{Rule: "!has(self.amount) || self.amount < 1000.0 || has(self.reason)", Message: "大额必须填写理由", FieldPath: ".reason", Reason: "FieldValueRequired"},
			{Rule: "self.amount >= oldSelf.amount", Message: "不能调低金额", MessageExpression: `"不能从 " + string(oldSelf.amount) + " 调低"`},
			{Rule: "!oldSelf.hasValue() || self.stage == oldSelf.value().stage || self.stage == 'b'", Message: "阶段不可回退", OptionalOldSelf: true},
			{Rule: "has(self.reason)", Message: "仅新建时要求", When: "create"},
		},
	}
	c := New(expr.NewEngine(expr.EngineOptions{}), time.UTC)
	ctx := context.Background()
	u := &expr.User{ID: "u"}
	// 新建：字段级失败 + 必填 + 大额理由 + create 规则；引用 oldSelf 的普通规则不执行
	errs := c.Validate(ctx, o, map[string]any{"amount": "-1"}, nil, true, u, time.Now())
	got := map[string]string{}
	for _, e := range errs {
		got[e.Field+"|"+e.Reason] = e.Message
	}
	if got["amount|FieldValueInvalid"] != "金额不能为负" || got["stage|FieldValueRequired"] == "" || got["|FieldValueInvalid"] != "仅新建时要求" || len(errs) != 3 {
		t.Fatalf("%+v", errs)
	}
	errs = c.Validate(ctx, o, map[string]any{"amount": "2000", "stage": "a"}, nil, true, u, time.Now())
	if len(errs) != 2 || errs[0].Field != "reason" || errs[0].Reason != "FieldValueRequired" {
		t.Fatalf("%+v", errs)
	}
	// 更新：oldSelf 规则执行，messageExpression 生效；enum 校验
	errs = c.Validate(ctx, o, map[string]any{"amount": "5", "stage": "a"}, map[string]any{"amount": "10", "stage": "b"}, false, u, time.Now())
	msgs := []string{}
	for _, e := range errs {
		msgs = append(msgs, e.Message)
	}
	if strings.Join(msgs, ";") != "不能从 10 调低;阶段不可回退" {
		t.Fatalf("%v", msgs)
	}
	errs = c.Validate(ctx, o, map[string]any{"stage": "zz"}, nil, false, u, time.Now())
	if len(errs) != 1 || errs[0].Field != "stage" {
		t.Fatalf("%+v", errs)
	}
}

// 汇总变化后只重算依赖它的公式（含传递依赖，第 7.7 节）。
func TestFormulasDependingOn(t *testing.T) {
	c := New(expr.NewEngine(expr.EngineOptions{}), time.UTC)
	o := testObject()
	rec := map[string]any{"price": "20.00", "qty": int64(2), "subtotal": "1.00", "total": "1.00", "ratio": "1.000000", "label": "old",
		"created_at": "2026-12-10T08:00:00Z"}
	fields, warns, err := c.FormulasDependingOn(context.Background(), o, rec, []string{"price"}, &expr.User{ID: "u"}, time.Now())
	if err != nil || len(warns) != 0 {
		t.Fatal(err, warns)
	}
	if strings.Join(fields, ",") != "subtotal,total,ratio" && strings.Join(fields, ",") != "subtotal,ratio,total" {
		t.Fatalf("重算的字段: %v", fields)
	}
	if rec["subtotal"] != "40.00" || rec["total"] != "45.20" || rec["ratio"] != "10.000000" || rec["label"] != "old" {
		t.Fatalf("%v", rec)
	}
	if fs, _, _ := c.FormulasDependingOn(context.Background(), o, rec, []string{"nothing"}, nil, time.Now()); len(fs) != 0 {
		t.Fatal(fs)
	}
}

// 规则访问值为空（NULL）的字段导致求值出错时跳过该规则；其他求值错误仍视为失败（第 5.5.5 节，ADR）。
func TestValidateSkipsRuleOnNullFieldAccess(t *testing.T) {
	o := &model.Object{Name: "asset",
		Fields: []*model.Field{
			{Name: "original_value", Type: model.TypeMoney, Scale: 2},
			{Name: "residual", Type: model.TypeMoney, Scale: 2},
			{Name: "name", Type: model.TypeText},
			{Name: "qty", Type: model.TypeInteger},
		},
		Required: []string{"name"},
		Validations: []model.Validation{
			{Rule: "self.original_value >= 0.0", Message: "原值不能为负"},
			{Rule: "self.residual <= oldSelf.residual", Message: "残值不能调高"},
			{Rule: "!oldSelf.hasValue() || self.qty >= oldSelf.value().qty", Message: "数量不能减少", OptionalOldSelf: true},
			{Rule: "self.qty / 0 > 0", Message: "除零"},
			{Rule: `user.primaryDepartment == "d1" || !has(self.name)`, Message: "部门"},
		},
	}
	c := New(expr.NewEngine(expr.EngineOptions{}), time.UTC)
	ctx := context.Background()
	u := &expr.User{ID: "u"}
	join := func(rec, old map[string]any, create bool) string {
		var s []string
		for _, e := range c.Validate(ctx, o, rec, old, create, u, time.Now()) {
			s = append(s, e.Field+":"+e.Message)
		}
		return strings.Join(s, ";")
	}
	// 新建且全部为空：只有必填；访问 NULL 字段的规则全部跳过；
	// user.primaryDepartment 不是记录字段，缺失仍视为失败。
	if got := join(map[string]any{}, nil, true); got != "name:字段 name 必填" {
		t.Fatalf("新建全空：%s", got)
	}
	// 有值时规则照常执行；除以零等其他求值错误仍视为失败。
	if got := join(map[string]any{"name": "a", "original_value": "-1", "qty": int64(1)}, nil, true); got != ":原值不能为负;:除零;:部门" {
		t.Fatalf("有值：%s", got)
	}
	// 更新：旧记录中为 NULL 的字段（oldSelf.residual、oldSelf.value().qty）同样跳过。
	if got := join(map[string]any{"name": "a", "residual": "5", "qty": int64(1)}, map[string]any{"name": "a"}, false); got != ":除零;:部门" {
		t.Fatalf("旧值为空：%s", got)
	}
	if got := join(map[string]any{"name": "a", "residual": "5", "qty": int64(1)}, map[string]any{"name": "a", "residual": "3", "qty": int64(2)}, false); got != ":残值不能调高;:数量不能减少;:除零;:部门" {
		t.Fatalf("旧值有值：%s", got)
	}
}
