package expr

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var shanghai, _ = time.LoadLocation("Asia/Shanghai")

func dealRecord() *Record {
	return &Record{Name: "deal", Fields: append(SystemFields(),
		Field{Name: "name", Type: "text", MaxLength: 100},
		Field{Name: "amount", Type: "money"},
		Field{Name: "qty", Type: "integer"},
		Field{Name: "stage", Type: "enum"},
		Field{Name: "tags", Type: "multienum", MaxItems: 10},
		Field{Name: "bigtags", Type: "multienum"},
		Field{Name: "close_date", Type: "date"},
		Field{Name: "meta", Type: "json"},
	)}
}

func mustEnv(t *testing.T, d Decls) *Env {
	t.Helper()
	env, err := NewEngine(EngineOptions{}).Env(d, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func compileErr(t *testing.T, env *Env, src string, want Result) *CompileError {
	t.Helper()
	_, err := env.Compile(src, want)
	var ce *CompileError
	if !errors.As(err, &ce) {
		t.Fatalf("%q：期望编译错误，得到 %v", src, err)
	}
	return ce
}

func TestCompileOK(t *testing.T) {
	env := mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfNone))
	for _, src := range []string{
		"self.amount > 0.0",
		"has(self.name) && self.name.startsWith('A')",
		"self.tags.all(x, x != '')",
		"today() <= self.close_date",
		"daysBetween(self.created_at, now) > 3",
		"addDays(self.close_date, 1) > now",
		"round(self.amount, 2) == 1.0",
		"user.hasRole('admin') || user.id == self.owner_id",
		"isSubordinateOf(self.owner_id, user.id) || inDepartment(self.owner_id, 'd')",
		"self.meta.k == 1",
		"'x' in user.roles",
		"self.name.matches('^a+$')",
	} {
		if _, err := env.Compile(src, BoolResult); err != nil {
			t.Errorf("%q：%v", src, err)
		}
	}
}

func TestCompileErrorsChinese(t *testing.T) {
	env := mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfNone))
	cases := map[string]string{
		"self.nope > 1":        "未定义的字段 'nope'",
		"foo == 1":             "未声明的标识符 'foo'",
		"self.amount > 'x'":    "不接受参数类型",
		"self.amount >":        "语法错误",
		"oldSelf.amount > 1.0": "未声明的标识符 'oldSelf'",
	}
	for src, want := range cases {
		ce := compileErr(t, env, src, BoolResult)
		if !strings.Contains(ce.Error(), want) {
			t.Errorf("%q：错误 %q 不含 %q", src, ce.Error(), want)
		}
		if ce.Issues[0].Line < 1 || ce.Issues[0].Column < 1 {
			t.Errorf("%q：位置 %+v", src, ce.Issues[0])
		}
	}
	ce := compileErr(t, env, "true &&\n  self.nope", BoolResult)
	if ce.Issues[0].Line != 2 || ce.Issues[0].Column != 7 {
		t.Errorf("多行位置：%+v", ce.Issues[0])
	}
}

func TestCompileResultType(t *testing.T) {
	env := mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfNone))
	ce := compileErr(t, env, "self.amount", BoolResult)
	if !strings.Contains(ce.Error(), "结果类型") {
		t.Fatal(ce)
	}
	if _, err := env.Compile("'金额：' + string(self.amount)", StringResult); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Compile("self.amount * 2.0", FieldResult("money")); err != nil {
		t.Fatal(err)
	}
	compileErr(t, env, "self.qty", FieldResult("money"))
	if _, err := env.Compile("self.meta.k", BoolResult); err != nil {
		t.Fatal("dyn 结果应允许：", err)
	}
	if _, err := env.Compile("1", AnyResult); err != nil {
		t.Fatal(err)
	}
}

func TestCompileLimits(t *testing.T) {
	env := mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfNone))
	long := "true" + strings.Repeat(" ", 2045)
	if _, err := env.Compile(long, BoolResult); err == nil || !strings.Contains(err.Error(), "2048") {
		t.Fatalf("源码长度：%v", err)
	}
	// 声明了 maxItems 的列表可以嵌套宏
	if _, err := env.Compile("self.tags.all(x, self.tags.all(y, size(x) > size(y)))", BoolResult); err != nil {
		t.Fatal(err)
	}
	// 未声明上界的列表按 1000 计算，嵌套宏超出 10000
	ce := compileErr(t, env, "self.bigtags.all(x, self.bigtags.all(y, x == y))", BoolResult)
	if !strings.Contains(ce.Error(), "成本") {
		t.Fatal(ce)
	}
}

func TestEnvDecls(t *testing.T) {
	// 字段级规则：self 是字段值
	env := mustEnv(t, FieldRuleDecls(Field{Name: "amount", Type: "money"}, OldSelfPlain))
	if _, err := env.Compile("self >= oldSelf", BoolResult); err != nil {
		t.Fatal(err)
	}
	// optionalOldSelf
	env = mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfOptional))
	if _, err := env.Compile("!oldSelf.hasValue() || self.amount >= oldSelf.value().amount", BoolResult); err != nil {
		t.Fatal(err)
	}
	// 条件：input 可用
	env = mustEnv(t, ConditionDecls(dealRecord()))
	if _, err := env.Compile("input.reason != ''", BoolResult); err != nil {
		t.Fatal(err)
	}
	// rollup：child
	env = mustEnv(t, RollupFilterDecls(dealRecord()))
	if _, err := env.Compile("child.amount > 0.0", BoolResult); err != nil {
		t.Fatal(err)
	}
	compileErr(t, env, "self.amount > 0.0", BoolResult)
	// 流程变量
	env = mustEnv(t, WorkflowDecls())
	if _, err := env.Compile("[input, context, output, workflow, task, runtime, event].size() == 7", AnyResult); err != nil {
		t.Fatal(err)
	}
	// 动态 self（表单条件等无 Schema 时）
	env = mustEnv(t, Decls{DynSelf: true})
	if _, err := env.Compile("self.anything == 1", BoolResult); err != nil {
		t.Fatal(err)
	}
	if _, err := NewEngine(EngineOptions{}).Env(Decls{Self: &Record{Fields: []Field{{Name: "x", Type: "bad"}}}}, nil); err == nil {
		t.Fatal("非法逻辑类型应报错")
	}
}

func TestProgramRefs(t *testing.T) {
	env := mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfPlain))
	p, err := env.Compile("has(self.name) && self.amount > oldSelf.amount && self.amount > 1.0", BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.SelfFields(), ","); got != "amount,name" {
		t.Fatalf("SelfFields = %s", got)
	}
	if !p.UsesVar("oldSelf") || p.UsesVar("user") {
		t.Fatal("UsesVar")
	}
	if p.Source() != "has(self.name) && self.amount > oldSelf.amount && self.amount > 1.0" {
		t.Fatal("Source")
	}
}

func TestCompileCache(t *testing.T) {
	e := NewEngine(EngineOptions{CacheSize: 100})
	env1, _ := e.Env(RecordRuleDecls(dealRecord(), OldSelfNone), shanghai)
	env2, _ := e.Env(RecordRuleDecls(dealRecord(), OldSelfNone), shanghai)
	if env1 != env2 {
		t.Fatal("相同声明应复用 Env")
	}
	p1, _ := env1.Compile("self.amount > 1.0", BoolResult)
	p2, _ := env2.Compile("self.amount > 1.0", BoolResult)
	if p1 != p2 {
		t.Fatal("相同表达式应命中编译缓存")
	}
	env3, _ := e.Env(RecordRuleDecls(dealRecord(), OldSelfNone), time.UTC)
	if env3 == env1 {
		t.Fatal("不同时区应是不同 Env")
	}
	p3, _ := env1.Compile("self.amount > 1.0", StringResult)
	if p3 != nil {
		t.Fatal("结果类型不同不应命中缓存")
	}
}

func TestCheckRuleFlags(t *testing.T) {
	if errs := CheckRuleFlags(false, true, "always"); len(errs) != 1 {
		t.Fatal("未引用 oldSelf 却设置 optionalOldSelf 应报错")
	}
	if errs := CheckRuleFlags(true, false, "create"); len(errs) != 1 {
		t.Fatal("引用 oldSelf 且 when: create 应报错")
	}
	if errs := CheckRuleFlags(true, true, "create"); len(errs) != 0 {
		t.Fatal(errs)
	}
	if errs := CheckRuleFlags(true, false, "update"); len(errs) != 0 {
		t.Fatal(errs)
	}
}

// optionalOldSelf: oldSelf.value() / orValue() 的尺寸取字段的 maxItems / maxLength（第 5.15.3 节）。
func TestCompileCostOptionalOldSelf(t *testing.T) {
	tags := Field{Name: "tags", Type: "multienum", MaxItems: 10}
	env := mustEnv(t, FieldRuleDecls(tags, OldSelfOptional))
	for _, src := range []string{
		"!oldSelf.hasValue() || oldSelf.value().all(t, t in self)",
		"oldSelf.orValue([]).all(t, t in self)",
	} {
		if _, err := env.Compile(src, BoolResult); err != nil {
			t.Fatalf("%q：%v", src, err)
		}
	}
	big := Field{Name: "bigtags", Type: "multienum"}
	env = mustEnv(t, FieldRuleDecls(big, OldSelfOptional))
	ce := compileErr(t, env, "oldSelf.value().all(x, oldSelf.value().all(y, x == y))", BoolResult)
	if !strings.Contains(ce.Error(), "成本") {
		t.Fatal(ce)
	}
	// 对象级：oldSelf.value().<字段> 按类型默认上界估算，不是无界
	env = mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfOptional))
	if _, err := env.Compile("!oldSelf.hasValue() || oldSelf.value().tags.all(t, t in self.tags)", BoolResult); err != nil {
		t.Fatal(err)
	}
}

func TestCELResult(t *testing.T) {
	env := mustEnv(t, FormulaDecls(dealRecord()))
	ok := map[string]string{
		"bool": "self.qty > 1", "string": "self.name", "int": "self.qty", "double": "self.amount",
		"timestamp": "self.close_date", "list(string)": "self.tags", "map": "self.meta", "dyn": "self.meta.k", "": "1",
	}
	for name, src := range ok {
		r, err := CELResult(name)
		if err != nil {
			t.Fatalf("%q：%v", name, err)
		}
		if _, err := env.Compile(src, r); err != nil {
			t.Errorf("%q / %q：%v", name, src, err)
		}
	}
	r, _ := CELResult("int")
	if ce := compileErr(t, env, "self.name", r); !strings.Contains(ce.Error(), "期望 int") {
		t.Fatal(ce)
	}
	if _, err := CELResult("bytes"); err == nil {
		t.Fatal("未知类型应当报错")
	}
}

func TestProgramVars(t *testing.T) {
	env := mustEnv(t, RecordRuleDecls(dealRecord(), OldSelfPlain))
	p, err := env.Compile("self.tags.exists(t, t == user.id) && oldSelf.qty < now.getHours()", BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := p.Vars(), []string{"now", "oldSelf", "self", "user"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Vars %v，期望 %v", got, want)
	}
}

// dyn 值（input、流程变量）作为宏的迭代范围时按列表 1000 个元素估算，其余按字符串 4096 估算（第 5.15.3 节）。
func TestCompileCostDynList(t *testing.T) {
	env := mustEnv(t, WorkflowDecls())
	for _, src := range []string{
		"input.items.all(i, i.qty > 0)",
		"context.ids.exists(x, x == 'a')",
		"input.s.contains('x')",
	} {
		if _, err := env.Compile(src, BoolResult); err != nil {
			t.Fatalf("%q：%v", src, err)
		}
	}
	ce := compileErr(t, env, "input.a.all(x, input.b.all(y, x == y))", BoolResult)
	if !strings.Contains(ce.Error(), "成本") {
		t.Fatal(ce)
	}
}

// Paths 返回以顶层变量开头的字段访问链（含中间前缀、宏内部的访问），供检查器核对动态变量的字段（ADR-509）。
func TestProgramPaths(t *testing.T) {
	env, err := NewEngine(EngineOptions{}).Env(WorkflowDecls(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	p, err := env.Compile(`event.data.record.amount > 1.0 && context.items.exists(i, i.qty > 0) && event.subject == "x"`, AnyResult)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ps := range p.Paths() {
		got = append(got, strings.Join(ps, "."))
	}
	want := "context.items,event.data,event.data.record,event.data.record.amount,event.subject"
	if strings.Join(got, ",") != want {
		t.Fatalf("Paths = %v，期望 %s", got, want)
	}
}
