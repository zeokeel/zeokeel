package assistant

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func miniResources(t *testing.T) Resources {
	t.Helper()
	b, err := os.ReadFile("testdata/eval/base/mini.yaml")
	require.NoError(t, err)
	r, err := ParseDSL(string(b))
	require.NoError(t, err)
	return r
}

func TestParseDSL(t *testing.T) {
	r := miniResources(t)
	assert.Len(t, r, 2)
	assert.NotNil(t, r.Get("Object", "customer"))
	assert.NotNil(t, r.Get("Role", "sales"))
	assert.Nil(t, r.Get("Object", "nope"))
	_, err := ParseDSL("kind: Object\n")
	assert.Error(t, err, "缺少 metadata.name")
	_, err = ParseDSL("a: [")
	assert.Error(t, err)
}

func TestResourcesApply(t *testing.T) {
	r := miniResources(t)
	out, err := r.Apply("apiVersion: v1\nkind: View\nmetadata: {name: t}\nspec: {object: customer}\n", []ResourceRef{{Kind: "Role", Name: "sales"}})
	require.NoError(t, err)
	assert.NotNil(t, out.Get("View", "t"))
	assert.Nil(t, out.Get("Role", "sales"))
	assert.NotNil(t, r.Get("Role", "sales"), "原资源集不变")
	_, err = r.Apply("", []ResourceRef{{Kind: "Role", Name: "x"}})
	assert.Error(t, err, "删除不存在的资源")
}

func TestCheckAssertions(t *testing.T) {
	r := miniResources(t)
	pass := []Assertion{
		{Type: "resource", Kind: "Object", Name: "customer"},
		{Type: "resource", Kind: "View", Name: "x", Absent: true},
		{Type: "field", Object: "customer", Name: "name", LogicalType: "text", Required: ptr(true)},
		{Type: "field", Object: "customer", TitleContains: "等级", LogicalType: "enum", Enum: []string{"a", "b"}},
		{Type: "field", Object: "customer", Name: "discount", LogicalType: "decimal", Required: ptr(false)},
		{Type: "field", Object: "customer", Name: "mobile", Absent: true},
		{Type: "path", Kind: "Object", Name: "customer", Path: "spec.stateMachine.transitions[name=submit].to", Equals: "submitted"},
		{Type: "path", Kind: "Object", Name: "customer", Path: "spec.schema.required", Contains: "name"},
		{Type: "path", Kind: "Object", Name: "customer", Path: "spec.titleField", Exists: ptr(true)},
		{Type: "path", Kind: "Object", Name: "customer", Path: "spec.nope", Exists: ptr(false)},
		{Type: "path", Kind: "Role", Name: "sales", Path: "spec.permissions[0].actions", Contains: "read"},
		{Type: "transition", Object: "customer", Name: "submit", From: []string{"draft"}, To: "submitted"},
		{Type: "transition", Object: "customer", TitleContains: "提交"},
	}
	for _, a := range pass {
		assert.Empty(t, CheckAssertions(r, []Assertion{a}), "%+v", a)
	}
	fail := []Assertion{
		{Type: "resource", Kind: "Object", Name: "nope"},
		{Type: "resource", Kind: "Object", Name: "customer", Absent: true},
		{Type: "field", Object: "customer", TitleContains: "手机"},
		{Type: "field", Object: "customer", Name: "name", Required: ptr(false)},
		{Type: "field", Object: "customer", Name: "level", Enum: []string{"c"}},
		{Type: "field", Object: "customer", Name: "level", LogicalType: "text"},
		{Type: "field", Object: "customer", Name: "name", Absent: true},
		{Type: "field", Object: "nope", Name: "x"},
		{Type: "path", Kind: "Object", Name: "customer", Path: "spec.stateMachine.transitions[name=submit].to", Equals: "draft"},
		{Type: "path", Kind: "Object", Name: "customer", Path: "spec.schema.required", Contains: "level"},
		{Type: "path", Kind: "Object", Name: "customer", Path: "spec.titleField", Exists: ptr(false)},
		{Type: "transition", Object: "customer", Name: "approve"},
		{Type: "transition", Object: "customer", Name: "submit", To: "done"},
		{Type: "transition", Object: "customer", Name: "submit", From: []string{"submitted"}},
		{Type: "bogus"},
	}
	for _, a := range fail {
		assert.NotEmpty(t, CheckAssertions(r, []Assertion{a}), "%+v", a)
	}
}

func TestCheckRulesOnSample(t *testing.T) {
	r, err := miniResources(t).Apply(`apiVersion: v1
kind: Object
metadata: {name: deal}
spec:
  schema:
    type: object
    properties:
      amount: {type: number, title: 金额}
      reason: {type: string, title: 理由}
      count: {type: integer}
      ok: {type: boolean}
      due: {type: string, format: date}
    x-zeokeel-validations:
      - rule: "!has(self.amount) || self.amount <= 1000.0 || has(self.reason)"
        message: 大额需要理由
      - rule: "self.amount == oldSelf.amount"
        message: 带 oldSelf 的规则跳过
`, nil)
	require.NoError(t, err)
	ok := Assertion{Type: "rules", Object: "deal", Sample: map[string]any{"amount": 2000, "reason": "大客户"}, Expect: "pass"}
	bad := Assertion{Type: "rules", Object: "deal", Sample: map[string]any{"amount": 2000}, Expect: "fail"}
	assert.Empty(t, CheckAssertions(r, []Assertion{ok, bad}))
	ok.Expect, bad.Expect = "fail", "pass"
	assert.Len(t, CheckAssertions(r, []Assertion{ok, bad}), 2)
	assert.NotEmpty(t, CheckAssertions(r, []Assertion{{Type: "rules", Object: "customer", Sample: map[string]any{}, Expect: "fail"}}), "没有规则时不可能失败")
}

func TestLoadEvalCasesAndReference(t *testing.T) {
	cases, err := LoadEvalCases("testdata/eval")
	require.NoError(t, err)
	require.Len(t, cases, 1)
	c := cases[0]
	assert.Equal(t, "add_phone", c.Name)
	assert.Equal(t, "field", c.Category)
	assert.Contains(t, c.InitialSource, "kind: Object")
	initial, err := ParseDSL(c.InitialSource)
	require.NoError(t, err)
	assert.NotEmpty(t, CheckAssertions(initial, c.Expect.Assertions), "初始 DSL 不应满足断言")
	ref, err := c.ReferenceResources()
	require.NoError(t, err)
	assert.Empty(t, CheckAssertions(ref, c.Expect.Assertions))
}

func TestLoadEvalCasesErrors(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600))
	}
	write("a.yaml", "name: a\ncategory: field\nrequest: x\ninitial: missing.yaml\nexpect: {assertions: [{type: resource, kind: Object, name: x}]}\n")
	_, err := LoadEvalCases(dir)
	assert.Error(t, err, "初始 DSL 文件不存在")
	write("a.yaml", "name: a\ncategory: nope\nrequest: x\nexpect: {assertions: [{type: resource}]}\n")
	_, err = LoadEvalCases(dir)
	assert.Error(t, err, "未知类别")
	write("a.yaml", "name: a\ncategory: field\nrequest: x\nexpect: {assertions: []}\n")
	_, err = LoadEvalCases(dir)
	assert.Error(t, err, "没有断言")
}

func ptr[T any](v T) *T { return &v }

func TestCheckFormula(t *testing.T) {
	r, err := miniResources(t).Apply(`apiVersion: v1
kind: Object
metadata: {name: line}
spec:
  schema:
    type: object
    properties:
      qty: {type: integer, title: 数量}
      price: {type: string, title: 单价, x-zeokeel-type: money}
      amount:
        type: string
        title: 金额
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-formula: "double(self.qty) * self.price"
      label: {type: string, title: 标签, readOnly: true, x-zeokeel-formula: "'Q' + string(self.qty)"}
`, nil)
	require.NoError(t, err)
	assert.Empty(t, CheckAssertions(r, []Assertion{
		{Type: "formula", Object: "line", TitleContains: "金额", Sample: map[string]any{"qty": 3, "price": "2.5"}, Equals: 7.5},
		{Type: "formula", Object: "line", Name: "label", Sample: map[string]any{"qty": 3}, Equals: "Q3"},
	}))
	assert.NotEmpty(t, CheckAssertions(r, []Assertion{{Type: "formula", Object: "line", Name: "amount", Sample: map[string]any{"qty": 3, "price": "2.5"}, Equals: 8}}))
	assert.NotEmpty(t, CheckAssertions(r, []Assertion{{Type: "formula", Object: "line", Name: "qty", Sample: map[string]any{}, Equals: 1}}), "不是公式字段")
}
