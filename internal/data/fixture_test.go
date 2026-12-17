package data

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

// testModel 返回测试应用模型：customer、opportunity。key 由集成测试替换。
func testModel(key string) *model.App {
	cust := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7C001", Name: "customer", Title: "客户", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C002", Name: "name", Title: "名称", Type: model.TypeText, NotNull: true},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C003", Name: "level", Title: "等级", Type: model.TypeEnum, Enum: []string{"A", "B"}},
		},
		Required: []string{"name"}, History: true, Tier: contract.TierCore,
	}
	opp := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5", Name: "opportunity", Title: "商机", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E001", Name: "name", Title: "名称", Type: model.TypeText, NotNull: true},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E002", Name: "stage", Title: "阶段", Type: model.TypeEnum, Enum: []string{"quoting", "negotiating", "won", "lost"}, Default: "quoting"},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E003", Name: "total", Title: "金额", Type: model.TypeMoney, Scale: 2},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E004", Name: "customer", Title: "客户", Type: model.TypeRef, Ref: &model.Ref{Object: "customer"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E005", Name: "close_date", Title: "预计成交", Type: model.TypeDate},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E006", Name: "note", Title: "备注", Type: model.TypeLongtext},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E007", Name: "secret", Title: "内部备注", Type: model.TypeText, Sensitive: true},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E008", Name: "score", Title: "评分", Type: model.TypeInteger},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E009", Name: "code", Title: "编号", Type: model.TypeAutonumber,
				Autonumber: &model.Autonumber{Format: "OPP-{yyyy}-{seq:4}", Reset: "yearly"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E010", Name: "double", Title: "双倍金额", Type: model.TypeMoney, Scale: 2,
				Formula: "has(self.total) ? self.total * 2.0 : 0.0"},
		},
		Validations: []model.Validation{{Rule: "!has(self.total) || self.total >= 0.0", Message: "金额不能为负", FieldPath: ".total"}},
		Required:    []string{"name"}, Indexes: [][]string{{"close_date"}}, History: true,
		Aliases: map[string]string{"title": "name"},
	}
	cust.Fields = append(cust.Fields, &model.Field{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C004", Name: "deal_total", Title: "商机合计", Type: model.TypeMoney, Scale: 2,
		ReadOnly: true, Rollup: &model.Rollup{Child: "deal", ChildRef: "customer", Aggregate: "sum", Field: "lines_total", Function: "rollup_customer_deal_total"}})
	deal := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7D000", Name: "deal", Title: "交易", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D001", Name: "name", Title: "名称", Type: model.TypeText, NotNull: true},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D002", Name: "stage", Title: "阶段", Type: model.TypeEnum, Enum: []string{"lead", "quoting", "won", "lost"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D003", Name: "amount", Title: "金额", Type: model.TypeMoney, Scale: 2},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D004", Name: "reason", Title: "理由", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D005", Name: "customer", Title: "客户", Type: model.TypeRef, Ref: &model.Ref{Object: "customer"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D006", Name: "contacts", Title: "相关客户", Type: model.TypeMultiref, Ref: &model.Ref{Object: "customer"}, M2MTable: "m2m_deal_contacts"},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D007", Name: "contract_file", Title: "合同", Type: model.TypeFile},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D008", Name: "attachments", Title: "附件", Type: model.TypeMultifile, MaxCount: 2},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D009", Name: "lines_total", Title: "明细合计", Type: model.TypeMoney, Scale: 2, ReadOnly: true,
				Rollup: &model.Rollup{Child: "deal_line", ChildRef: "deal", Aggregate: "sum", Field: "subtotal", Function: "rollup_deal_lines_total"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D010", Name: "lines_count", Title: "明细数", Type: model.TypeInteger, ReadOnly: true,
				Rollup: &model.Rollup{Child: "deal_line", ChildRef: "deal", Aggregate: "count", Function: "rollup_deal_lines_count"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D011", Name: "grand", Title: "加倍合计", Type: model.TypeMoney, Scale: 2, ReadOnly: true,
				Formula: "has(self.lines_total) ? self.lines_total * 2.0 : 0.0"},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D012", Name: "plain", Title: "普通公式", Type: model.TypeText, ReadOnly: true, Formula: `self.name + "!"`},
		},
		Required: []string{"name"}, History: true, SearchFields: []string{"name", "reason", "attachments"},
		Aliases: map[string]string{"why": "reason"},
		StateMachine: &model.StateMachine{Field: "stage", Initial: "lead", Transitions: []*model.Transition{
			{ID: "trn_01JF8Z6X3T8ZK4MNT9Q2W7D101", Name: "quote", Title: "报价", From: []string{"lead"}, To: "quoting",
				Guard: "self.lines_total > 0.0", GuardMessage: "至少需要一条明细"},
			{ID: "trn_01JF8Z6X3T8ZK4MNT9Q2W7D102", Name: "win", Title: "赢单", From: []string{"quoting"}, To: "won",
				RequiredFields: []string{"reason"}, Approval: "big_deal", ApprovalWhen: "has(self.amount) && self.amount > 1000.0"},
			{ID: "trn_01JF8Z6X3T8ZK4MNT9Q2W7D103", Name: "lose", Title: "输单", From: []string{"*"}, To: "lost", Roles: []string{"sales"},
				Input: json.RawMessage(`{"type":"object","required":["lost_reason"],"properties":{"lost_reason":{"type":"string","title":"输单原因","maxLength":50}}}`)},
		}},
	}
	line := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7L000", Name: "deal_line", Title: "交易明细", TitleField: "label",
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7L001", Name: "label", Title: "名称", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7L002", Name: "deal", Title: "交易", Type: model.TypeRef, Ref: &model.Ref{Object: "deal", OnDelete: "cascade"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7L003", Name: "subtotal", Title: "小计", Type: model.TypeMoney, Scale: 2},
		},
		History: true,
	}
	for _, o := range []*model.Object{cust, opp, deal, line} {
		o.CreateInput = createSchema(o)
		o.UpdateInput = updateSchema(o)
	}
	return &model.App{Key: key, SnapshotNo: 1, TimeZone: "Asia/Shanghai", APIGroup: "paas.example.com",
		DeploymentID: "dep_test", Objects: []*model.Object{cust, opp, deal, line}}
}

func fieldSchema(f *model.Field) string {
	switch f.Type {
	case model.TypeMoney, model.TypeDecimal:
		return `{"type":"string","pattern":"^-?\\d+(\\.\\d+)?$"}`
	case model.TypeEnum:
		b, _ := json.Marshal(f.Enum)
		return `{"type":"string","enum":` + string(b) + `}`
	case model.TypeRef, model.TypeUser, model.TypeDepartment:
		return `{"type":"string","format":"uuid"}`
	case model.TypeMultiuser:
		return `{"type":"array","items":{"type":"string","format":"uuid"}}`
	case model.TypeDate:
		return `{"type":"string","format":"date"}`
	case model.TypeInteger:
		return `{"type":"integer"}`
	case model.TypeFile:
		return `{"type":["string","null"],"format":"uuid"}`
	case model.TypeMultiref, model.TypeMultifile:
		return `{"type":"array","items":{"type":"string","format":"uuid"}}`
	}
	return `{"type":"string"}`
}

func stateField(o *model.Object, f *model.Field) bool {
	return o.StateMachine != nil && o.StateMachine.Field == f.Name
}

func createSchema(o *model.Object) json.RawMessage {
	var props []string
	for _, f := range o.Fields {
		if !f.Computed() && !stateField(o, f) {
			props = append(props, fmt.Sprintf("%q:%s", f.Name, fieldSchema(f)))
		}
	}
	props = append(props, `"idempotency_key":{"type":"string","maxLength":128}`)
	req, _ := json.Marshal(append([]string{}, o.Required...))
	return json.RawMessage(`{"type":"object","properties":{` + strings.Join(props, ",") + `},"required":` + string(req) + `,"additionalProperties":false}`)
}

func updateSchema(o *model.Object) json.RawMessage {
	props := []string{`"id":{"type":"string","format":"uuid"}`, `"row_version":{"type":"integer","minimum":1}`}
	for _, f := range o.Fields {
		if !f.Computed() && !stateField(o, f) {
			props = append(props, fmt.Sprintf("%q:%s", f.Name, fieldSchema(f)))
		}
	}
	props = append(props, `"idempotency_key":{"type":"string","maxLength":128}`)
	return json.RawMessage(`{"type":"object","properties":{` + strings.Join(props, ",") + `},"required":["id","row_version"],"additionalProperties":false}`)
}

func compileSchema(name string, raw json.RawMessage) (*jsonschema.Schema, error) {
	return contracttest.CompileSchemaWith(jsonfmt.NewCompiler, name, raw)
}

func validateJSON(sch *jsonschema.Schema, raw []byte) error {
	return contracttest.ValidateJSON(sch, raw)
}

func mustValidate(t *testing.T, schema json.RawMessage, doc string) {
	t.Helper()
	sch, err := compileSchema("x", schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateJSON(sch, []byte(doc)); err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
}

func mustReject(t *testing.T, schema json.RawMessage, doc string) {
	t.Helper()
	sch, err := compileSchema("x", schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateJSON(sch, []byte(doc)); err == nil {
		t.Fatalf("应拒绝 %s", doc)
	}
}

// normalizedCall 模拟 registry 第 ④ 步：去掉 idempotency_key、键排序、哈希。
func normalizedCall(p *contract.Principal, id string, raw json.RawMessage) *contract.Call {
	return contracttest.NormalizedCall(p, id, raw)
}

// checkExamples 使用共享契约工具执行示例；data 的 Schema 含平台 time 格式，故复用 jsonfmt 编译器。
func checkExamples(ctx context.Context, t *testing.T, s contract.CapabilitySpec, p *contract.Principal) {
	t.Helper()
	for _, err := range contracttest.RunExamples(ctx, s,
		contracttest.WithPrincipal(p), contracttest.WithCompiler(jsonfmt.NewCompiler)) {
		t.Error(err)
	}
}
