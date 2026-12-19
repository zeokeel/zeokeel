package data

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// patternObject 的字段带 JSON Schema pattern：手机号、订单编号前缀、邮编（可选）、带 examples 的编码。
func patternObject() *model.Object {
	props := `"zip":{"type":"string","title":"邮编","pattern":"^\\d{6}$"},
"name":{"type":"string","title":"名称"},
"phone":{"type":"string","title":"手机","pattern":"^1[3-9]\\d{9}$"},
"po_no":{"type":"string","title":"订单号","pattern":"^PO-\\d{6}$","maxLength":9},
"code":{"type":"string","title":"编码","pattern":"^X\\d$","examples":["X7"]}`
	return &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7P000", Name: "purchase", Title: "采购", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P001", Name: "zip", Title: "邮编", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P002", Name: "name", Title: "名称", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P003", Name: "phone", Title: "手机", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P004", Name: "po_no", Title: "订单号", Type: model.TypeText, MaxLength: 9},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P005", Name: "code", Title: "编码", Type: model.TypeText},
		},
		Required:    []string{"phone", "po_no", "code"},
		CreateInput: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` + props + `},"required":["phone","po_no","code"]}`),
		UpdateInput: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string","format":"uuid"},"row_version":{"type":"integer","minimum":1},` + props + `},"required":["id","row_version"]}`),
		StateMachine: &model.StateMachine{Field: "state", Initial: "new", Transitions: []*model.Transition{{
			ID: "trn_01JF8Z6X3T8ZK4MNT9Q2W7P006", Name: "ship", Title: "发货", RequiredFields: []string{"zip"},
			Input: json.RawMessage(`{"type":"object","properties":{"tracking":{"type":"string","title":"运单号","pattern":"^SF\\d{12}$"},"memo":{"type":"string","pattern":"^M-[A-Z]{3}$"}},"required":["tracking"]}`),
		}}},
	}
}

// 字段带 pattern 时，自动生成的 create / update / 流转示例必须通过 inputSchema（第 10.1.1 节）：
// 字段给出 examples 时用第一个示例；必填字段按 pattern 生成；可选字段省略。
func TestExamplesSatisfyPattern(t *testing.T) {
	o := patternObject()
	c := createExample(o)
	mustValidate(t, o.CreateInput, string(c.Input))
	var in map[string]any
	if err := json.Unmarshal(c.Input, &in); err != nil {
		t.Fatal(err)
	}
	if in["code"] != "X7" {
		t.Errorf("应使用字段 examples：%s", c.Input)
	}
	if _, ok := in["zip"]; ok {
		t.Errorf("带 pattern 的可选字段应省略：%s", c.Input)
	}
	u := updateExample(o)
	mustValidate(t, o.UpdateInput, string(u.Input))
	mustValidate(t, bulkInputSchema(o, contract.VerbBulkUpdate), `{"ids":["`+exampleID+`"],"values":`+bulkValuesExample(o)+`}`)
	tr := transitionExample(o, o.StateMachine.Transitions[0])
	mustValidate(t, transitionInputSchema(o, o.StateMachine.Transitions[0]), string(tr.Input))
	if err := json.Unmarshal(tr.Input, &in); err != nil {
		t.Fatal(err)
	}
	if _, ok := in["memo"]; ok {
		t.Errorf("可选流转参数不应出现：%s", tr.Input)
	}
}

// create 示例不填有默认值的必填字段（与 CreateInputSchema 一致：这类字段在 create 中不必填），示例仍通过 inputSchema。
func TestCreateExampleSkipsDefaultedRequired(t *testing.T) {
	o := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7P100", Name: "ticket", Title: "工单", TitleField: "title",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P101", Name: "title", Title: "标题", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P102", Name: "priority", Title: "优先级", Type: model.TypeText},
		},
		Required: []string{"title", "priority"},
		CreateInput: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` +
			`"title":{"type":"string"},"priority":{"type":"string","enum":["low","high"],"default":"low"}},"required":["title"]}`),
	}
	c := createExample(o)
	mustValidate(t, o.CreateInput, string(c.Input))
	var in map[string]any
	if err := json.Unmarshal(c.Input, &in); err != nil {
		t.Fatal(err)
	}
	if _, ok := in["priority"]; ok {
		t.Errorf("有默认值的必填字段不应出现在 create 示例中：%s", c.Input)
	}
	if _, ok := in["title"]; !ok {
		t.Errorf("没有默认值的必填字段应出现：%s", c.Input)
	}
}

// 数值字段带 minimum / maximum（如年度 2000–2100）时，create 示例取范围内的值，示例仍通过 inputSchema；
// 否则能力注册失败、整个应用的能力不可用（第 10.1.1 节）。
func TestCreateExampleRespectsNumericRange(t *testing.T) {
	o := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7P200", Name: "budget", Title: "预算", TitleField: "year",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P201", Name: "year", Title: "年度", Type: model.TypeInteger},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P202", Name: "level", Title: "级别", Type: model.TypeInteger},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P203", Name: "ratio", Title: "比例", Type: model.TypePercent},
		},
		Required: []string{"year", "level", "ratio"},
		CreateInput: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` +
			`"year":{"type":"integer","minimum":2000,"maximum":2100},"level":{"type":"integer","exclusiveMinimum":5,"maximum":9},` +
			`"ratio":{"type":"number","minimum":0.6,"maximum":0.9}},"required":["year","level","ratio"]}`),
	}
	c := createExample(o)
	mustValidate(t, o.CreateInput, string(c.Input))
}

// DSL 中声明为 `type: number` 的小数字段（如汇率），inputSchema 为 number 而不是十进制字符串；create 示例必须给数值，
// 并落在 minimum / maximum 范围内，否则示例不通过 inputSchema，整个应用的能力注册失败（第 10.1.1 节）。
func TestCreateExampleNumberTypedDecimal(t *testing.T) {
	o := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7P300", Name: "currency", Title: "币种", TitleField: "code",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P301", Name: "code", Title: "代码", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P302", Name: "rate", Title: "汇率", Type: model.TypeDecimal},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P303", Name: "fee", Title: "手续费", Type: model.TypeMoney},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P304", Name: "amount", Title: "金额", Type: model.TypeMoney},
		},
		Required: []string{"code", "rate", "fee", "amount"},
		CreateInput: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` +
			`"code":{"type":"string"},"rate":{"type":"number","exclusiveMinimum":0},` +
			`"fee":{"type":"number","minimum":0,"maximum":10},` +
			`"amount":{"type":"string","pattern":"^-?\\d+(\\.\\d+)?$"}},"required":["code","rate","fee","amount"]}`),
	}
	c := createExample(o)
	mustValidate(t, o.CreateInput, string(c.Input))
	var in map[string]any
	if err := json.Unmarshal(c.Input, &in); err != nil {
		t.Fatal(err)
	}
	if _, ok := in["amount"].(string); !ok {
		t.Errorf("字符串类型的金额示例仍应为十进制字符串：%s", c.Input)
	}
}

// 对象没有可写的文本、枚举字段（只有金额、日期、引用）时，批量修改示例的 values 仍至少含一个字段并通过 inputSchema
// （demo 环境 material_price 的 values={} 导致整个应用能力注册失败）。
func TestBulkValuesExampleWithoutTextField(t *testing.T) {
	props := `"price":{"type":"number","title":"单价"},"valid_from":{"type":"string","format":"date","title":"生效日期"},` +
		`"material":{"type":"string","format":"uuid","title":"物料"}`
	o := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7P200", Name: "material_price", Title: "物料价格",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P201", Name: "material", Title: "物料", Type: model.TypeRef},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P202", Name: "price", Title: "单价", Type: model.TypeMoney},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P203", Name: "valid_from", Title: "生效日期", Type: model.TypeDate},
		},
		UpdateInput: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string","format":"uuid"},"row_version":{"type":"integer","minimum":1},` + props + `},"required":["id","row_version"]}`),
	}
	v := bulkValuesExample(o)
	if v == `{}` {
		t.Fatalf("values 示例不应为空：%s", v)
	}
	mustValidate(t, bulkInputSchema(o, contract.VerbBulkUpdate), `{"ids":["`+exampleID+`"],"values":`+v+`}`)
}
