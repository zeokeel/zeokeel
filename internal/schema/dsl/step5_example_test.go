package dsl

import (
	"fmt"
	"testing"
)

const custNameLine = "      name: {type: string, title: 客户名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E402}"

// 带 pattern 的字段必须能得到通过 inputSchema 的能力示例（第 10.1.1 节）：examples 优先；没有时必填字段
// 由平台按 pattern 生成，生成失败在第 5 步报错并提示作者提供 examples；可选字段在示例中省略，不报错。
func TestStep5PatternExamples(t *testing.T) {
	namePath := "/spec/schema/properties/name"
	ok := []string{
		`      name: {type: string, title: 客户名称, pattern: '^PO-\d{6}$', maxLength: 200}`,
		`      name: {type: string, title: 客户名称, pattern: '^1[3-9]\d{9}$'}`,
		`      name: {type: string, title: 客户名称, pattern: '^\d{6}$'}`,
		`      name: {type: string, title: 客户名称, pattern: '^PO-\d{6}$', examples: [PO-000123]}`,
	}
	for i, line := range ok {
		t.Run(fmt.Sprint("ok", i), func(t *testing.T) {
			r := validate(t, replace(fullApp(), custNameLine, line), Options{Features: FeaturesAll, Expr: fakeExpr{}})
			if !r.OK() {
				t.Fatal(r.Diagnostics.Error())
			}
		})
	}
	bad := []struct{ line, path, msg string }{
		{`      name: {type: string, title: 客户名称, pattern: '^PO-\d{6}$', maxLength: 5}`, namePath + "/pattern", "examples"},
		{`      name: {type: string, title: 客户名称, pattern: 'a^b'}`, namePath + "/pattern", "examples"},
		{`      name: {type: string, title: 客户名称, pattern: '^PO-\d{6}$', examples: [PO-1]}`, namePath + "/examples/0", "PO-1"},
		{`      name: {type: string, title: 客户名称, pattern: '^PO-\d{6}$', maxLength: 8, examples: [PO-000123]}`, namePath + "/examples/0", "PO-000123"},
	}
	for i, c := range bad {
		t.Run(fmt.Sprint("bad", i), func(t *testing.T) {
			r := validate(t, replace(fullApp(), custNameLine, c.line), Options{Features: FeaturesAll})
			expectDiag(t, r, 5, CodeSemantic, c.path, c.msg)
		})
	}
	// 可选字段：无法生成也不报错（示例中省略）。
	opt := replace(fullApp(), "      close_date:", "      po: {type: string, title: 号, pattern: 'a^b'}\n      close_date:")
	if r := validate(t, opt, Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	// 流转 requiredFields 中的字段与流转参数的必填项同样需要示例。
	r := validate(t, replace(opt, "requiredFields: [close_date]", "requiredFields: [po]"), Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeSemantic, "/spec/schema/properties/po/pattern", "examples")
	in := replace(fullApp(), "requiredFields: [close_date]",
		"requiredFields: [close_date]\n        input: {type: object, required: [no], properties: {no: {type: string, title: 号, pattern: 'a^b'}}}")
	r = validate(t, in, Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeSemantic, "/spec/stateMachine/transitions/0/input/properties/no/pattern", "examples")
}

// Action 输入的必填参数同样需要能力示例：examples 优先，否则按 pattern 生成，失败时第 5 步报错；可选参数不检查。
func TestStep5ActionPatternExamples(t *testing.T) {
	const old = "  kind: query\n  run: {script: pricing}"
	with := func(input string) *Result {
		return validate(t, replace(fullApp()+extraKinds, old, "  kind: query\n  input: "+input+"\n  run: {script: pricing}"), Options{Features: FeaturesAll})
	}
	path := "/spec/input/properties/no/pattern"
	has := func(r *Result, p string) bool {
		for _, d := range r.Diagnostics {
			if d.Step == 5 && d.Code == CodeSemantic && d.Path == p {
				return true
			}
		}
		return false
	}
	r := with(`{type: object, required: [no], properties: {no: {type: string, title: 号, pattern: 'a^b'}}}`)
	expectDiag(t, r, 5, CodeSemantic, path, "examples")
	if r := with(`{type: object, properties: {no: {type: string, title: 号, pattern: 'a^b'}}}`); has(r, path) {
		t.Fatal("可选参数不应报错")
	}
	if r := with(`{type: object, required: [no], properties: {no: {type: string, title: 号, pattern: '^PO-\d{6}$'}}}`); has(r, path) {
		t.Fatal(r.Diagnostics.Error())
	}
	r = with(`{type: object, required: [no], properties: {no: {type: string, title: 号, pattern: '^PO-\d{6}$', examples: [PO-1]}}}`)
	expectDiag(t, r, 5, CodeSemantic, "/spec/input/properties/no/examples/0", "PO-1")
}

// 数组参数的元素带 pattern：必填数组参数的示例按 items 的 pattern 生成元素；无法生成且没有 examples（数组或元素上）时第 5 步报错。
func TestStep5ActionArrayItemsPatternExamples(t *testing.T) {
	const old = "  kind: query\n  run: {script: pricing}"
	with := func(input string) *Result {
		return validate(t, replace(fullApp()+extraKinds, old, "  kind: query\n  input: "+input+"\n  run: {script: pricing}"), Options{Features: FeaturesAll})
	}
	path := "/spec/input/properties/nos/items/pattern"
	has := func(r *Result) bool {
		for _, d := range r.Diagnostics {
			if d.Step == 5 && d.Code == CodeSemantic && d.Path == path {
				return true
			}
		}
		return false
	}
	r := with(`{type: object, required: [nos], properties: {nos: {type: array, title: 号, items: {type: string, pattern: 'a^b'}}}}`)
	expectDiag(t, r, 5, CodeSemantic, path, "examples")
	for _, ok := range []string{
		`{type: object, properties: {nos: {type: array, title: 号, items: {type: string, pattern: 'a^b'}}}}`,
		`{type: object, required: [nos], properties: {nos: {type: array, title: 号, items: {type: string, pattern: '^PO-\d{6}$'}}}}`,
		`{type: object, required: [nos], properties: {nos: {type: array, title: 号, examples: [[x]], items: {type: string, pattern: 'a^b'}}}}`,
		`{type: object, required: [nos], properties: {nos: {type: array, title: 号, items: {type: string, pattern: 'a^b', examples: [x]}}}}`,
	} {
		if r := with(ok); has(r) {
			t.Fatalf("%s 不应报错: %v", ok, r.Diagnostics.Error())
		}
	}
}
