package assistant

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "类型 X 不支持字段访问"（错误码 expr）的修正指引：按出错列定位子表达式，结合字段逻辑类型给出替换建议。

const faAppYAML = `apiVersion: zeokeel.com/v1
kind: Application
metadata: {name: crm}
spec: {timezone: Asia/Tokyo}
`

const faContractYAML = `apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: contract}
spec:
  schema:
    type: object
    properties:
      start_date: {type: string, format: date, x-zeokeel-type: date}
      end_date:
        type: string
        format: date
        x-zeokeel-type: date
        x-zeokeel-validations:
          - rule: "!has(self.end_date) || (has(self.start_date) && self.end_date >= self.start_date)"
            message: 到期日期不能早于生效日期
`

const faDealYAML = `apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: deal}
spec:
  schema:
    type: object
    x-zeokeel-validations:
      - rule: "self.close_date.year == 2026"
      - rule: "self.stage.value == 'won' || self.customer.name == 'x'"
      - rule: "self.created_at.month == 1"
    properties:
      close_date: {type: string, format: date}
      stage:
        type: string
        x-zeokeel-type: enum
        oneOf: [{const: lead, title: 线索}, {const: won, title: 赢单}]
      customer:
        type: string
        format: uuid
        x-zeokeel-type: ref
        x-zeokeel-ref: {object: customer}
`

// 真实评测（create_crm）：字段级规则中 self 是字段值本身，self.start_date 等报 "类型 timestamp 不支持字段访问"。
func TestFixHintFieldAccessFieldLevelRule(t *testing.T) {
	res := hintResources(t, faAppYAML, faContractYAML)
	d := diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "contract",
		Path: "/spec/schema/properties/end_date/x-zeokeel-validations/0/rule",
		Message: "CEL 表达式错误：第 1 行第 5 列：类型 timestamp 不支持字段访问；第 1 行第 28 列：类型 timestamp 不支持字段访问；" +
			"第 1 行第 53 列：类型 timestamp 不支持字段访问；第 1 行第 70 列：类型 timestamp 不支持字段访问"}
	errs, _ := annotate([]diagnostic{d}, res, nil, true)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Hint, "字段级")
	assert.Contains(t, e.Bad, ".year")
	assert.Contains(t, e.Good, "getFullYear(")
	assert.Contains(t, e.Context, "self.start_date")
	assert.Contains(t, e.Context, "self.end_date")
	assert.Contains(t, e.Suggestion, "/spec/schema/x-zeokeel-validations")
	assert.Contains(t, e.Suggestion, "end_date")
	// 升级说明使用具体建议
	errs, _ = annotate([]diagnostic{d}, res, signatures(errs), true)
	assert.Contains(t, errs[0].Escalation, "/spec/schema/x-zeokeel-validations")
}

// 字段级规则只引用自身：self.end_date 应改为 self。
func TestFixHintFieldAccessFieldLevelSelf(t *testing.T) {
	res := hintResources(t, faContractYAML)
	d := diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "contract",
		Path:    "/spec/schema/properties/end_date/x-zeokeel-validations/0/rule",
		Message: "CEL 表达式错误：第 1 行第 53 列：类型 timestamp 不支持字段访问"}
	// 第 53 列是 "self.end_date >= …" 中的 "."
	e := annotateOne(t, res, d)
	assert.Contains(t, e.Context, "self.end_date")
	assert.Contains(t, e.Suggestion, "self.end_date 改为 self")
}

// 对象级规则：date 取分量 → getXxx(应用时区)；enum 取 .value → 直接比较；ref 取关联字段 → 不能跨对象。
func TestFixHintFieldAccessByLogicalType(t *testing.T) {
	res := hintResources(t, faAppYAML, faDealYAML)

	e := annotateOne(t, res, diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "deal",
		Path: "/spec/schema/x-zeokeel-validations/0/rule", Message: "CEL 表达式错误：第 1 行第 16 列：类型 timestamp 不支持字段访问"})
	assert.Contains(t, e.Context, "self.close_date.year")
	assert.Contains(t, e.Suggestion, "self.close_date.getFullYear('Asia/Tokyo')")

	e = annotateOne(t, res, diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "deal",
		Path:    "/spec/schema/x-zeokeel-validations/1/rule",
		Message: "CEL 表达式错误：第 1 行第 11 列：类型 string 不支持字段访问；第 1 行第 43 列：类型 string 不支持字段访问"})
	assert.Contains(t, e.Suggestion, "self.stage == 'won'")
	assert.Contains(t, e.Suggestion, "lead")
	assert.Contains(t, e.Suggestion, "self.customer.name")
	assert.Contains(t, e.Suggestion, "跨对象")
	assert.Contains(t, e.Suggestion, "rollup")

	e = annotateOne(t, res, diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "deal",
		Path: "/spec/schema/x-zeokeel-validations/2/rule", Message: "CEL 表达式错误：第 1 行第 16 列：类型 timestamp 不支持字段访问"})
	assert.Contains(t, e.Suggestion, "self.created_at.getMonth('Asia/Tokyo') + 1")
}

// 没有应用时区时示例时区为 Asia/Shanghai 并提示换成应用的 spec.timezone；表达式取不到时只给通用说明。
func TestFixHintFieldAccessFallbacks(t *testing.T) {
	res := hintResources(t, faDealYAML)
	e := annotateOne(t, res, diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "deal",
		Path: "/spec/schema/x-zeokeel-validations/0/rule", Message: "CEL 表达式错误：第 1 行第 16 列：类型 timestamp 不支持字段访问"})
	assert.Contains(t, e.Suggestion, "getFullYear('Asia/Shanghai')")
	assert.Contains(t, e.Suggestion, "spec.timezone")

	e = annotateOne(t, res, diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "deal",
		Path: "/nope", Message: "CEL 表达式错误：第 1 行第 16 列：类型 timestamp 不支持字段访问"})
	assert.NotEmpty(t, e.Hint)
	assert.Empty(t, e.Suggestion)
}

func annotateOne(t *testing.T, res Resources, d diagnostic) fixError {
	t.Helper()
	errs, _ := annotate([]diagnostic{d}, res, nil, true)
	require.Len(t, errs, 1)
	return errs[0]
}

// 结构化诊断（ADR-510）：资源内行号、可选值、建议与修复操作原样交给模型。
func TestAnnotatePassesStructuredFields(t *testing.T) {
	var d diagnostic
	require.NoError(t, json.Unmarshal([]byte(`{"severity":"error","code":"reference","kind":"View","name":"v","path":"/spec/sort/0/field","line":40,
		"resourceLine":7,"message":"对象 deal 没有字段 \"updatd_at\"","allowed":["name","updated_at"],"suggestion":"updated_at",
		"fix":[{"op":"replace","path":"/spec/sort/0/field","value":"updated_at"}]}`), &d))
	e := annotateOne(t, Resources{}, d)
	assert.Equal(t, 7, e.ResourceLine)
	assert.Equal(t, []string{"name", "updated_at"}, e.Allowed)
	assert.Equal(t, "updated_at", e.Suggestion)
	assert.JSONEq(t, `[{"op":"replace","path":"/spec/sort/0/field","value":"updated_at"}]`, string(e.Fix))
}
