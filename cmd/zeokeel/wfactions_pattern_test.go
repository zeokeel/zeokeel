package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// Action 输入带 pattern 时自动生成的示例必须通过 inputSchema（第 10.1.1 节），否则 registry.Build 失败：
// examples 优先，必填字段按 pattern 生成，可选字段省略。
func TestActionExamplePattern(t *testing.T) {
	maxLen := 9
	ac := &dsl.Action{Header: dsl.Header{Metadata: dsl.Metadata{Name: "place_order", Title: "下单"}},
		Spec: dsl.ActionSpec{Kind: "mutation", Run: dsl.ActionRun{Workflow: "w"},
			Input: &dsl.Schema{Type: "object", Properties: dsl.Properties{
				{Name: "phone", Schema: &dsl.Schema{Type: "string", Title: "手机", Pattern: `^1[3-9]\d{9}$`}},
				{Name: "po_no", Schema: &dsl.Schema{Type: "string", Title: "订单号", Pattern: `^PO-\d{6}$`, MaxLength: &maxLen}},
				{Name: "zip", Schema: &dsl.Schema{Type: "string", Title: "邮编", Pattern: `^\d{6}$`}},
				{Name: "code", Schema: &dsl.Schema{Type: "string", Title: "编码", Pattern: `^X\d$`, Examples: []any{"X7"}}},
			}, Required: []string{"phone", "po_no", "code"}}}}
	s, err := actionSpec(&dsl.App{Key: "crm", Actions: []*dsl.Action{ac}}, ac, nil)
	require.NoError(t, err)
	_, err = registry.Build(s)
	require.NoError(t, err)
	var in map[string]any
	require.NoError(t, json.Unmarshal(s.Examples[0].Input, &in))
	assert.Equal(t, "X7", in["code"])
	assert.NotContains(t, in, "zip")
}

// 数组参数的 items 带 pattern：示例元素按 items 的 pattern 生成（至少一个元素），通过 inputSchema；生成不了时不放 null。
func TestActionExampleArrayItemsPattern(t *testing.T) {
	two := 2
	ac := &dsl.Action{Header: dsl.Header{Metadata: dsl.Metadata{Name: "batch", Title: "批量"}},
		Spec: dsl.ActionSpec{Kind: "mutation", Run: dsl.ActionRun{Workflow: "w"},
			Input: &dsl.Schema{Type: "object", Properties: dsl.Properties{
				{Name: "nos", Schema: &dsl.Schema{Type: "array", Title: "单号", Items: &dsl.Schema{Type: "string", Pattern: `^PO-\d{6}$`}}},
				{Name: "codes", Schema: &dsl.Schema{Type: "array", Title: "编码", MinItems: &two, Items: &dsl.Schema{Type: "string", Pattern: `^[A-Z]{2}$`}}},
			}, Required: []string{"nos", "codes"}}}}
	s, err := actionSpec(&dsl.App{Key: "crm", Actions: []*dsl.Action{ac}}, ac, nil)
	require.NoError(t, err)
	_, err = registry.Build(s)
	require.NoError(t, err)
	var in map[string][]any
	require.NoError(t, json.Unmarshal(s.Examples[0].Input, &in))
	require.Len(t, in["nos"], 1)
	assert.Regexp(t, `^PO-\d{6}$`, in["nos"][0])
	require.Len(t, in["codes"], 2)
	assert.Regexp(t, `^[A-Z]{2}$`, in["codes"][1])

	// 元素无法按 pattern 生成：不放 null 元素（DSL 校验第 5 步已对必填参数报错）
	v, ok := paramExample(map[string]any{"type": "array", "items": map[string]any{"type": "string", "pattern": "a^b"}})
	assert.False(t, ok, "%v", v)
	v, ok = paramExample(map[string]any{"type": "array", "items": map[string]any{"type": "string", "pattern": "a^b", "examples": []any{"x"}}})
	assert.True(t, ok)
	assert.Equal(t, []any{"x"}, v)
}

// 数组元素是对象：示例元素含必填属性（通过 inputSchema）。
func TestActionExampleArrayOfObjects(t *testing.T) {
	v, ok := paramExample(map[string]any{"type": "array", "items": map[string]any{
		"type": "object", "required": []any{"sku"},
		"properties": map[string]any{"sku": map[string]any{"type": "string", "pattern": `^S\d{3}$`}, "memo": map[string]any{"type": "string"}},
	}})
	require.True(t, ok)
	arr, _ := v.([]any)
	require.Len(t, arr, 1)
	assert.Regexp(t, `^S\d{3}$`, arr[0].(map[string]any)["sku"])
	assert.NotContains(t, arr[0], "memo")
}
