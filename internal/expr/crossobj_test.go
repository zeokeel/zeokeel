package expr

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// 跨对象变量 ref / parent / children / line（ADR-062）。

func productRecord() *Record {
	return &Record{Name: "product", Fields: append(SystemFields(),
		Field{Name: "name", Type: "text", MaxLength: 100},
		Field{Name: "status", Type: "enum", MaxLength: 20},
		Field{Name: "list_price", Type: "money"},
		Field{Name: "max_discount", Type: "percent"},
	)}
}

func orderRecord() *Record {
	return &Record{Name: "sales_order", Fields: append(SystemFields(),
		Field{Name: "amount", Type: "money"},
		Field{Name: "customer", Type: "ref"},
		Field{Name: "default_discount", Type: "percent"},
	)}
}

func lineRecord() *Record {
	return &Record{Name: "sales_order_line", MaxItems: 200, Fields: append(SystemFields(),
		Field{Name: "product", Type: "ref"},
		Field{Name: "qty", Type: "decimal"},
		Field{Name: "discount_rate", Type: "percent"},
	)}
}

func lineDecls() Decls {
	return RecordRuleDecls(lineRecord(), OldSelfNone,
		WithRefs(map[string]*Record{"product": productRecord()}), WithParent(orderRecord()))
}

func TestCrossObjectEval(t *testing.T) {
	d := lineDecls()
	a := Activation{
		Self:   map[string]any{"product": "p1", "qty": 3.0, "discount_rate": 0.1},
		Refs:   map[string]map[string]any{"product": {"id": "p1", "name": "笔", "status": "inactive", "max_discount": 0.05}},
		Parent: map[string]any{"id": "o1", "default_discount": 0.08},
	}
	cases := map[string]any{
		"ref.product.status": "inactive",
		"!has(ref.product.status) || ref.product.status == 'active'": false,
		"self.discount_rate <= ref.product.max_discount":             false,
		"has(ref.product.list_price)":                                false,
		"has(ref.product)":                                           true,
		"parent.default_discount":                                    0.08,
		"'库存不足：' + ref.product.name":                                 "库存不足：笔",
	}
	for src, want := range cases {
		got, err := evalOne(t, d, src, a)
		if err != nil {
			t.Errorf("%q：%v", src, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %#v，期望 %#v", src, got, want)
		}
	}
	// 目标不存在（ref 为空或目标已删除）：has(ref.x) 为假，访问字段为 NULL 字段错误
	a.Refs = nil
	if got, err := evalOne(t, d, "has(ref.product)", a); err != nil || got != false {
		t.Errorf("无目标时 has(ref.product) = %v, %v", got, err)
	}
	if _, err := evalOne(t, d, "ref.product.name == 'x'", a); err == nil {
		t.Error("无目标时访问 ref.product.name 应报错")
	}
}

func TestCrossObjectCompileErrors(t *testing.T) {
	env := mustEnv(t, lineDecls())
	for src, want := range map[string]string{
		"ref.product.nope == 'x'":   "未定义的字段 'nope'",
		"ref.customer.name == 'x'":  "未定义的字段 'customer'",
		"children.lines.size() > 0": "未声明的标识符 'children'",
		"line.qty > 0.0":            "未声明的标识符 'line'",
	} {
		ce := compileErr(t, env, src, BoolResult)
		if !strings.Contains(ce.Error(), want) {
			t.Errorf("%q：%v，期望包含 %q", src, ce, want)
		}
	}
	// 未声明跨对象变量的位置不认识 ref / parent
	plain := mustEnv(t, RecordRuleDecls(lineRecord(), OldSelfNone))
	for _, src := range []string{"ref.product.name == 'x'", "parent.amount > 0.0"} {
		if ce := compileErr(t, plain, src, BoolResult); !strings.Contains(ce.Error(), "未声明的标识符") {
			t.Errorf("%q：%v", src, ce)
		}
	}
}

func TestChainedRefRejected(t *testing.T) {
	// json 字段允许继续取值，但跨对象只读一层：ref.a.b.c 拒绝
	tgt := &Record{Name: "t", Fields: []Field{{Name: "meta", Type: "json"}}}
	env := mustEnv(t, RecordRuleDecls(lineRecord(), OldSelfNone, WithRefs(map[string]*Record{"product": tgt})))
	ce := compileErr(t, env, "ref.product.meta.k == 1", BoolResult)
	if !strings.Contains(ce.Error(), "只能读取一层") {
		t.Errorf("%v", ce)
	}
}

func TestChildrenEval(t *testing.T) {
	d := ConstraintDecls(orderRecord(), WithChildren(map[string]*Record{"lines": lineRecord()}),
		WithRefs(map[string]*Record{"customer": {Name: "customer", Fields: []Field{{Name: "level", Type: "enum"}, {Name: "credit_limit", Type: "money"}}}}))
	a := Activation{
		Self:    map[string]any{"amount": 120.0, "customer": "c1"},
		OldSelf: map[string]any{"amount": 100.0, "customer": "c1"},
		Children: map[string][]map[string]any{"lines": {
			{"product": "p1", "qty": 1.0}, {"product": "p2", "qty": 2.0}, {"product": "p1", "qty": 5.0},
		}},
		Refs: map[string]map[string]any{"customer": {"level": "normal", "credit_limit": 100.0}},
	}
	cases := map[string]any{
		"children.lines.size()":              int64(3),
		"children.lines.all(l, l.qty > 0.0)": true,
		"distinct(children.lines.map(l, l.product)).size() == children.lines.size()": false,
		"distinct(children.lines.map(l, l.product))":                                 []any{"p1", "p2"},
		"self.amount <= ref.customer.credit_limit || ref.customer.level == 'vip'":    false,
		"oldSelf.amount": 100.0,
		"children.lines.exists(l, l.product == 'p2')": true,
	}
	for src, want := range cases {
		got, err := evalOne(t, d, src, a)
		if err != nil {
			t.Errorf("%q：%v", src, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %#v，期望 %#v", src, got, want)
		}
	}
	// 未提供 children 时为空列表
	a.Children = nil
	if got, err := evalOne(t, d, "children.lines.size()", a); err != nil || got != int64(0) {
		t.Errorf("空明细：%v %v", got, err)
	}
}

func TestPostingDeclsEval(t *testing.T) {
	src := &Record{Name: "stock_in", Fields: append(SystemFields(), Field{Name: "warehouse", Type: "ref"})}
	ln := &Record{Name: "stock_in_line", Fields: append(SystemFields(),
		Field{Name: "item", Type: "ref"}, Field{Name: "qty", Type: "decimal"}, Field{Name: "batch_no", Type: "text", MaxLength: 64})}
	d := PostingDecls(src, ln)
	a := Activation{Self: map[string]any{"warehouse": "w1"}, Line: map[string]any{"item": "i1", "qty": 2.5}}
	for expr, want := range map[string]any{
		"line.qty > 0.0": true,
		"line.?batch_no": nil,
		"self.warehouse": "w1",
		"line.qty * 2.0": 5.0,
	} {
		got, err := evalOne(t, d, expr, a)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %#v, %v；期望 %#v", expr, got, err, want)
		}
	}
	// 表头位置（line 为 nil）不声明 line
	hd := ConversionDecls(src, nil)
	if ce := compileErr(t, mustEnv(t, hd), "line.qty > 0.0", BoolResult); ce == nil {
		t.Error("表头位置不应有 line")
	}
}

func TestRefPaths(t *testing.T) {
	d := ConstraintDecls(orderRecord(),
		WithRefs(map[string]*Record{"customer": {Name: "customer", Fields: []Field{{Name: "level", Type: "enum"}, {Name: "credit_limit", Type: "money"}, {Name: "name", Type: "text"}}}}),
		WithParent(orderRecord()),
		WithChildren(map[string]*Record{"lines": lineRecord(), "notes": lineRecord()}))
	env := mustEnv(t, d)
	p, err := env.Compile(`has(ref.customer.level) && ref.customer.level == 'vip' || self.amount <= ref.customer.credit_limit ||
		parent.amount > 0.0 || children.lines.all(l, l.qty > 0.0 && has(l.product)) || children.notes.size() > 0 || has(ref.customer)`, BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"customer": {"credit_limit", "level"}, "parent": {"amount"}}
	if got := p.RefPaths(); !reflect.DeepEqual(got, want) {
		t.Errorf("RefPaths = %v，期望 %v", got, want)
	}
	wantC := map[string][]string{"lines": {"product", "qty"}, "notes": {}}
	if got := p.ChildPaths(); !reflect.DeepEqual(got, wantC) {
		t.Errorf("ChildPaths = %v，期望 %v", got, wantC)
	}
	// 未引用时为空 map
	q, err := env.Compile("self.amount > 0.0", BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.RefPaths()) != 0 || len(q.ChildPaths()) != 0 || q.RefPaths() == nil {
		t.Errorf("未引用：%v %v", q.RefPaths(), q.ChildPaths())
	}
}

func TestCrossObjectFingerprint(t *testing.T) {
	// 同一 self、不同 ref 声明的环境不能共用缓存
	e := NewEngine(EngineOptions{})
	a, _ := e.Env(RecordRuleDecls(lineRecord(), OldSelfNone, WithRefs(map[string]*Record{"product": productRecord()})), shanghai)
	b, _ := e.Env(RecordRuleDecls(lineRecord(), OldSelfNone), shanghai)
	if a == b {
		t.Fatal("环境不应共用")
	}
	if _, err := a.Compile("ref.product.name == 'x'", BoolResult); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Compile("ref.product.name == 'x'", BoolResult); err == nil {
		t.Fatal("b 不应认识 ref")
	}
}

func TestChildrenCostUsesMaxItems(t *testing.T) {
	// children 的列表上界取明细记录的 MaxItems（组成关系 maxItems）
	small := lineRecord()
	small.MaxItems = 10
	env := mustEnv(t, ConstraintDecls(orderRecord(), WithChildren(map[string]*Record{"lines": small})))
	src := "children.lines.all(a, children.lines.all(b, a.qty + b.qty > 0.0))"
	if _, err := env.Compile(src, BoolResult); err != nil {
		t.Fatalf("maxItems=10 时应在成本上限内：%v", err)
	}
	big := lineRecord()
	big.MaxItems = 1000
	env2 := mustEnv(t, ConstraintDecls(orderRecord(), WithChildren(map[string]*Record{"lines": big})))
	if _, err := env2.Compile(src, BoolResult); err == nil {
		t.Fatal("maxItems=1000 的嵌套宏应超出成本上限")
	}
	_ = context.Background
}

func TestDistinct(t *testing.T) {
	env := mustEnv(t, Decls{})
	for src, want := range map[string]any{
		"distinct([1, 2, 1, 3, 2])":        []any{int64(1), int64(2), int64(3)},
		"distinct(['a', 'b', 'a'])":        []any{"a", "b"},
		"distinct([]).size()":              int64(0),
		"distinct([1.5, 1.5, 2.0]).size()": int64(2),
	} {
		p, err := env.Compile(src, AnyResult)
		if err != nil {
			t.Fatalf("%q：%v", src, err)
		}
		got, err := p.Eval(context.Background(), Activation{Now: evalNow})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %#v, %v；期望 %#v", src, got, err, want)
		}
	}
}

// ParseCrossRefs 只做语法分析（不需要类型声明），供构建数据模型时预计算 RefDeps。
func TestParseCrossRefs(t *testing.T) {
	refs, kids, err := ParseCrossRefs("ref.customer.level == 'vip' || has(ref.item.name) && parent.amount > 0.0 && children.lines.all(l, l.qty > 0.0) && self.x")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(refs, map[string][]string{"customer": {"level"}, "item": {"name"}, "parent": {"amount"}}) ||
		!reflect.DeepEqual(kids, map[string][]string{"lines": {"qty"}}) {
		t.Fatalf("%v %v", refs, kids)
	}
	if _, _, err := ParseCrossRefs("a +"); err == nil {
		t.Fatal("语法错误应返回错误")
	}
	refs, kids, err = ParseCrossRefs("self.a > 1")
	if err != nil || len(refs) != 0 || len(kids) != 0 {
		t.Fatalf("%v %v %v", refs, kids, err)
	}
}
