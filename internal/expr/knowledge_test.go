package expr

import (
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
)

// 平台函数库说明与实际注册的函数一致（第 5.15.2 节）：新增函数而未写说明时测试失败。
func TestLibraryDocsMatchRegisteredFunctions(t *testing.T) {
	full, err := newEnv(Decls{}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	base, err := cel.NewEnv(cel.OptionalTypes())
	if err != nil {
		t.Fatal(err)
	}
	var registered []string
	for name := range full.env.Functions() {
		if _, std := base.Functions()[name]; !std {
			registered = append(registered, name)
		}
	}
	sort.Strings(registered)
	var documented []string
	for _, f := range LibraryFunctions() {
		documented = append(documented, f.Name)
		if f.Signature == "" || f.Desc == "" {
			t.Errorf("函数 %s 缺少签名或说明", f.Name)
		}
	}
	sort.Strings(documented)
	if !slices.Equal(registered, documented) {
		t.Fatalf("平台函数库说明与注册表不一致：注册 %v，说明 %v", registered, documented)
	}
}

// 签名由 CEL 声明生成（不是手写），成员函数写成 user.hasRole(...)。
func TestLibrarySignaturesGenerated(t *testing.T) {
	sig := map[string]string{}
	for _, f := range LibraryFunctions() {
		sig[f.Name] = f.Signature
	}
	for name, want := range map[string]string{
		"today":       "today() -> timestamp",
		"daysBetween": "daysBetween(timestamp, timestamp) -> int",
		"round":       "round(double, int) -> double",
		"hasRole":     "user.hasRole(string) -> bool",
	} {
		if sig[name] != want {
			t.Errorf("%s 签名 = %q，期望 %q", name, sig[name], want)
		}
	}
}

// 变量说明覆盖全部可能声明的变量（第 5.15.1 节）。
func TestVariableDocsMatchDeclaredVariables(t *testing.T) {
	rec := &Record{Name: "r", Fields: SystemFields()}
	declared := map[string]bool{}
	for _, d := range []Decls{
		{Self: rec, OldSelf: OldSelfPlain, Child: rec, Input: true, Workflow: true,
			Refs: map[string]*Record{"r": rec}, Parent: rec, Children: map[string]*Record{"c": rec}, Line: rec, Request: true},
	} {
		env, err := newEnv(d, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		for n := range env.names {
			declared[n] = true
		}
	}
	var want []string
	for n := range declared {
		want = append(want, n)
	}
	sort.Strings(want)
	var got []string
	for _, v := range VariableDocs() {
		got = append(got, v.Name)
	}
	sort.Strings(got)
	if !slices.Equal(want, got) {
		t.Fatalf("变量说明与声明不一致：声明 %v，说明 %v", want, got)
	}
}

// 说明中列为 "未启用" 的扩展函数确实无法编译。
func TestDisabledExtensionsDoNotCompile(t *testing.T) {
	env := mustEnv(t, FormulaDecls(dealRecord()))
	for _, src := range DisabledExtensionSamples {
		if _, err := env.Compile(src, AnyResult); err == nil {
			t.Errorf("%q 应编译失败（扩展库未启用）", src)
		}
	}
}

func TestKnowledgeTextCoversEverything(t *testing.T) {
	txt := KnowledgeText()
	for _, f := range LibraryFunctions() {
		if !strings.Contains(txt, f.Signature) {
			t.Errorf("缺少函数 %s", f.Signature)
		}
	}
	for _, v := range VariableDocs() {
		if !strings.Contains(txt, "`"+v.Name+"`") {
			t.Errorf("缺少变量 %s", v.Name)
		}
	}
	for _, s := range []string{"has(", "size", "matches", "exists", "upperAscii", "2048", "maxLength"} {
		if !strings.Contains(txt, s) {
			t.Errorf("缺少 %q", s)
		}
	}
	// 预算 7 KiB：入站接口与公开表单的变量 request、result（ADR-089 由 6 KiB 调整）。
	if len(txt) > 7<<10 {
		t.Errorf("CEL 函数库说明 %d 字节，超过预算 7 KiB", len(txt))
	}
}

// 说明中的写法要点与实际行为一致：double 与 int 不自动转换。
func TestKnowledgeClaimsHold(t *testing.T) {
	env := mustEnv(t, FormulaDecls(dealRecord()))
	compileErr(t, env, "self.amount > 1000", AnyResult)
	for _, ok := range []string{"has(self.amount) && self.amount > 1000.0", "double(self.qty) > 1.0", "'vip' in self.tags", "self.close_date < today()"} {
		if _, err := env.Compile(ok, AnyResult); err != nil {
			t.Errorf("%q：%v", ok, err)
		}
	}
}
