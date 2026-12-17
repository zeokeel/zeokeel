package expr

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeOrg struct{}

func (fakeOrg) IsSubordinateOf(_ context.Context, u, m string) (bool, error) {
	if m == "err" {
		return false, errors.New("boom")
	}
	return u == "u2" && m == "u1", nil
}
func (fakeOrg) InDepartment(_ context.Context, u, d string) (bool, error) {
	return u == "u2" && d == "d1", nil
}

var evalNow = time.Date(2026, 12, 9, 17, 30, 0, 0, time.UTC) // 上海 2026-12-10 01:30

func evalOne(t *testing.T, d Decls, src string, a Activation) (any, error) {
	t.Helper()
	env := mustEnv(t, d)
	p, err := env.Compile(src, AnyResult)
	if err != nil {
		t.Fatalf("%q：%v", src, err)
	}
	if a.Now.IsZero() {
		a.Now = evalNow
	}
	return p.Eval(context.Background(), a)
}

func TestEvalRecord(t *testing.T) {
	rec := dealRecord()
	self, err := rec.Value(map[string]any{"name": "Acme", "amount": "100.5", "qty": 3, "tags": []any{"a", "b"},
		"close_date": "2026-12-10", "owner_id": "u2", "meta": map[string]any{"k": int64(1)}, "stage": nil}, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	user := &User{ID: "u1", Roles: []string{"sales"}, Departments: []string{"d1"}}
	cases := map[string]any{
		"self.amount > 100.0":                       true,
		"has(self.stage)":                           false,
		"has(self.name)":                            true,
		"self.qty * 2":                              int64(6),
		"self.close_date == today()":                true,
		"daysBetween(today(), addDays(today(), 7))": int64(7),
		"daysBetween(now, self.close_date)":         int64(0),
		"round(self.amount, 0)":                     100.0,
		"user.hasRole('sales')":                     true,
		"user.hasRole('admin')":                     false,
		"has(user.primaryDepartment)":               false,
		"user.departments":                          []any{"d1"},
		"isSubordinateOf(self.owner_id, user.id)":   true,
		"inDepartment(self.owner_id, 'd1')":         true,
		"inDepartment(user.id, 'd1')":               false,
		"self.meta.k":                               int64(1),
		"self.tags.exists(x, x == 'b')":             true,
		"self.name.matches('^A.*e$')":               true,
		"self":                                      self,
		"optional.of(1)":                            int64(1),
		"optional.none()":                           nil,
		"null":                                      nil,
		"{'a': [1.5]}":                              map[string]any{"a": []any{1.5}},
		"today()":                                   time.Date(2026, 12, 10, 0, 0, 0, 0, shanghai),
	}
	for src, want := range cases {
		got, err := evalOne(t, ConditionDecls(rec), src, Activation{Self: self, User: user, Org: fakeOrg{}})
		if err != nil {
			t.Errorf("%q：%v", src, err)
			continue
		}
		if !equalNative(got, want) {
			t.Errorf("%q = %#v，期望 %#v", src, got, want)
		}
	}
}

func TestEvalErrors(t *testing.T) {
	rec := dealRecord()
	self, _ := rec.Value(map[string]any{"qty": 1}, shanghai)
	for src, want := range map[string]string{
		"self.stage == 'x'":           "没有值",
		"1 / (self.qty - 1)":          "division by zero",
		"isSubordinateOf('a', 'err')": "组织关系查询失败",
		"round(1.0/0.0, 1)":           "有限数",
		"addDays(now, 100000000)":     "超出范围",
	} {
		_, err := evalOne(t, ConditionDecls(rec), src, Activation{Self: self, Org: fakeOrg{}})
		var ee *EvalError
		if !errors.As(err, &ee) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q：%v", src, err)
		}
	}
	// 未提供 Org
	if _, err := evalOne(t, ConditionDecls(rec), "inDepartment('a','b')", Activation{Self: self}); err == nil {
		t.Error("无 Org 时应报错")
	}
}

// 访问记录中值为 NULL 的字段：IsRecordNullField 为真；user 的缺失字段与其他错误为假。
func TestIsRecordNullField(t *testing.T) {
	rec := dealRecord()
	self, _ := rec.Value(map[string]any{"qty": 1}, shanghai)
	for src, want := range map[string]bool{
		"self.stage == 'x'":                    true,
		"self.qty > 0 && self.stage == 'x'":    true,
		"user.primaryDepartment == 'd'":        false,
		"1 / (self.qty - 1) > 0":               false,
		"self.qty > 0 && 1 / (self.qty-1) > 0": false,
	} {
		_, err := evalOne(t, ConditionDecls(rec), src, Activation{Self: self})
		if err == nil || IsRecordNullField(err) != want {
			t.Errorf("%q：%v", src, err)
		}
	}
}

func TestEvalRuntimeCost(t *testing.T) {
	// 估算按 maxItems = 10 通过；运行时数据超出声明上界时由运行时成本上限兜底
	env := mustEnv(t, FormulaDecls(dealRecord()))
	p, err := env.Compile("self.tags.all(x, self.tags.all(y, size(x) >= size(y)))", BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	tags := make([]string, 1000)
	for i := range tags {
		tags[i] = "a"
	}
	_, err = p.EvalBool(context.Background(), Activation{Self: map[string]any{"tags": tags}})
	if err == nil || !strings.Contains(err.Error(), "cost") {
		t.Fatalf("应超出运行时成本上限：%v", err)
	}
}

func TestEvalCancelled(t *testing.T) {
	env := mustEnv(t, FormulaDecls(dealRecord()))
	p, err := env.Compile("self.tags.all(x, size(x) > 0)", BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tags := make([]string, 500)
	for i := range tags {
		tags[i] = "a"
	}
	if _, err := p.EvalBool(ctx, Activation{Self: map[string]any{"tags": tags}}); err == nil {
		t.Fatal("已取消的 context 应中止求值")
	}
}

func TestEvalOldSelf(t *testing.T) {
	rec := dealRecord()
	newer, _ := rec.Value(map[string]any{"amount": 10.0}, shanghai)
	older, _ := rec.Value(map[string]any{"amount": 20.0}, shanghai)
	src := "!oldSelf.hasValue() || self.amount >= oldSelf.value().amount"
	env := mustEnv(t, RecordRuleDecls(rec, OldSelfOptional))
	p, err := env.Compile(src, BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := p.EvalBool(context.Background(), Activation{Self: newer}); err != nil || !ok {
		t.Fatalf("新建（none）：%v %v", ok, err)
	}
	if ok, err := p.EvalBool(context.Background(), Activation{Self: newer, OldSelf: older}); err != nil || ok {
		t.Fatalf("更新：%v %v", ok, err)
	}
	// 普通 oldSelf
	env = mustEnv(t, RecordRuleDecls(rec, OldSelfPlain))
	p, err = env.Compile("self.amount >= oldSelf.amount && self != oldSelf", BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := p.EvalBool(context.Background(), Activation{Self: older, OldSelf: newer}); err != nil || !ok {
		t.Fatalf("plain：%v %v", ok, err)
	}
	if _, err := p.EvalBool(context.Background(), Activation{Self: older}); err == nil {
		t.Fatal("缺 oldSelf 应报错")
	}
	// 字段级
	env = mustEnv(t, FieldRuleDecls(Field{Name: "amount", Type: "money"}, OldSelfPlain))
	p, _ = env.Compile("self >= oldSelf", BoolResult)
	if ok, err := p.EvalBool(context.Background(), Activation{Self: 5.0, OldSelf: 4.0}); err != nil || !ok {
		t.Fatalf("字段级：%v %v", ok, err)
	}
	// 未引用 oldSelf 的规则不需要 oldSelf
	q, _ := env.Compile("self > 0.0", BoolResult)
	if ok, err := q.EvalBool(context.Background(), Activation{Self: 5.0}); err != nil || !ok {
		t.Fatalf("未引用 oldSelf：%v %v", ok, err)
	}
	if _, err := p.EvalBool(context.Background(), Activation{OldSelf: 4.0}); err == nil {
		t.Fatal("字段级 self 为 NULL 应报错")
	}
}

func TestEvalTyped(t *testing.T) {
	env := mustEnv(t, Decls{Input: true})
	p, _ := env.Compile("input", AnyResult)
	if _, err := p.EvalBool(context.Background(), Activation{Input: "x"}); err == nil {
		t.Fatal("非 bool 应报错")
	}
	if s, err := p.EvalString(context.Background(), Activation{Input: "x"}); err != nil || s != "x" {
		t.Fatal(s, err)
	}
	if _, err := p.EvalString(context.Background(), Activation{Input: 1}); err == nil {
		t.Fatal("非 string 应报错")
	}
	// Now 零值取当前时间
	p, _ = env.Compile("now > timestamp('2020-01-01T00:00:00Z')", BoolResult)
	if ok, err := p.EvalBool(context.Background(), Activation{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// 流程变量与 child
	env = mustEnv(t, WorkflowDecls())
	p, _ = env.Compile("event.type + context.x", AnyResult)
	if v, err := p.Eval(context.Background(), Activation{Vars: map[string]any{"event": map[string]any{"type": "a"}, "context": map[string]any{"x": "b"}}}); err != nil || v != "ab" {
		t.Fatal(v, err)
	}
	env = mustEnv(t, RollupFilterDecls(dealRecord()))
	p, _ = env.Compile("has(child.qty) && child.qty > 1", BoolResult)
	if ok, err := p.EvalBool(context.Background(), Activation{Child: map[string]any{"qty": int64(2), "name": nil}}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// DynSelf：nil 值被去掉
	env = mustEnv(t, Decls{DynSelf: true})
	p, _ = env.Compile("has(self.a)", BoolResult)
	if ok, _ := p.EvalBool(context.Background(), Activation{Self: map[string]any{"a": nil}}); ok {
		t.Fatal("nil 字段不应出现")
	}
}

func equalNative(a, b any) bool {
	switch x := a.(type) {
	case time.Time:
		y, ok := b.(time.Time)
		return ok && x.Equal(y)
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equalNative(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k := range x {
			if !equalNative(x[k], y[k]) {
				return false
			}
		}
		return true
	case []string:
		y, ok := b.([]string)
		return ok && strings.Join(x, "\x00") == strings.Join(y, "\x00") && len(x) == len(y)
	}
	return a == b
}

func TestProgramLocationAndErrorUnwrap(t *testing.T) {
	env := mustEnv(t, Decls{Input: true})
	p, _ := env.Compile("1 / input", AnyResult)
	if p.Location() != shanghai {
		t.Fatal("Location")
	}
	_, err := p.Eval(context.Background(), Activation{Input: int64(0)})
	var ee *EvalError
	if !errors.As(err, &ee) || errors.Unwrap(ee) == nil {
		t.Fatalf("应保留底层错误：%v", err)
	}
}
