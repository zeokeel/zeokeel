package data

import (
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

func specIDs(specs []contract.CapabilitySpec) []string {
	var ids []string
	for _, s := range specs {
		ids = append(ids, s.ID)
	}
	return ids
}

func TestObjectCapabilitiesSet(t *testing.T) {
	svc := New(Deps{})
	app := testModel("crm")
	specs, err := svc.ObjectCapabilities(app, app.Object("opportunity"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"crm.opportunity.query", "crm.opportunity.get", "crm.opportunity.aggregate", "crm.opportunity.create",
		"crm.opportunity.update", "crm.opportunity.assign", "crm.opportunity.delete", "crm.opportunity.restore",
		"crm.opportunity.history", "crm.opportunity.share", "crm.opportunity.unshare", "crm.opportunity.shares",
		"crm.opportunity.bulk_update", "crm.opportunity.bulk_delete", "crm.opportunity.import", "crm.opportunity.export"}
	if !slices.Equal(specIDs(specs), want) {
		t.Fatalf("got %v", specIDs(specs))
	}
	by := map[string]contract.CapabilitySpec{}
	for _, s := range specs {
		by[s.ID] = s
		if s.Scope != contract.ScopeApp || s.App != "crm" || s.Source != contract.SourceDSL || s.Handler == nil || len(s.Examples) == 0 {
			t.Errorf("%s 基本属性不对: %+v", s.ID, s)
		}
		if len(s.Input) > 8*1024 {
			t.Errorf("%s inputSchema 超过 8 KB", s.ID)
		}
		for _, ex := range s.Examples {
			mustValidate(t, s.Input, string(ex.Input))
		}
		if _, err := compileSchema(s.ID, s.Output); err != nil {
			t.Errorf("%s output: %v", s.ID, err)
		}
	}
	q := by["crm.opportunity.query"]
	if q.Kind != contract.KindQuery || q.Verb != contract.VerbQuery || q.Risk != contract.RiskLow || q.Tier != contract.TierCore ||
		!q.Annotations.ReadOnly || !q.Annotations.Idempotent || q.Annotations.Destructive || q.Audit != contract.AuditReadAsync ||
		!slices.Equal(q.Scopes, []string{"app:crm:read"}) || q.RateClass != contract.RateRead || !q.Expose.MCP || !q.Expose.UI {
		t.Errorf("query: %+v", q)
	}
	c := by["crm.opportunity.create"]
	if c.Kind != contract.KindMutation || !c.Idempotent || c.Tier != contract.TierExtended || c.Annotations.Destructive ||
		c.Audit != contract.AuditMutation || !slices.Equal(c.Scopes, []string{"app:crm:write"}) || c.RateClass != contract.RateWrite {
		t.Errorf("create: %+v", c)
	}
	if u := by["crm.opportunity.update"]; !u.Annotations.Destructive {
		t.Error("update destructive")
	}
	if d := by["crm.opportunity.delete"]; d.Risk != contract.RiskMedium || !d.Annotations.Destructive || d.Tier != contract.TierExtended {
		t.Errorf("delete: %+v", d)
	}
	if r := by["crm.opportunity.restore"]; r.Risk != contract.RiskMedium || r.Annotations.Destructive || !r.Annotations.Idempotent {
		t.Errorf("restore: %+v", r)
	}
	if a := by["crm.opportunity.assign"]; a.Tier != contract.TierExtended || !a.Annotations.Destructive {
		t.Errorf("assign: %+v", a)
	}
	if h := by["crm.opportunity.history"]; h.Kind != contract.KindQuery || h.Tier != contract.TierExtended || !h.Annotations.ReadOnly {
		t.Errorf("history: %+v", h)
	}
	if sh := by["crm.opportunity.share"]; sh.Risk != contract.RiskMedium || !sh.Annotations.Destructive || sh.Tier != contract.TierExtended {
		t.Errorf("share: %+v", sh)
	}
	if sh := by["crm.opportunity.shares"]; sh.Kind != contract.KindQuery || sh.Tier != contract.TierExtended {
		t.Errorf("shares: %+v", sh)
	}
	// bulk_*、import、export：job，high；bulk_* 人工确认，import / export 不强制（界面自带预检与确认，MCP 按 Risk 确认，ADR-054）
	for _, v := range []string{"bulk_update", "bulk_delete", "import", "export"} {
		j := by["crm.opportunity."+v]
		confirm := contract.ConfirmHuman
		if v == "import" || v == "export" {
			confirm = contract.ConfirmNone
		}
		if j.Kind != contract.KindJob || j.Risk != contract.RiskHigh || j.Confirm != confirm || j.Tier != contract.TierExtended ||
			j.Annotations.ReadOnly || j.Annotations.Idempotent || !j.Idempotent {
			t.Errorf("%s: %+v", v, j)
		}
		if (v == "export") == j.Annotations.Destructive {
			t.Errorf("%s destructive: %+v", v, j.Annotations)
		}
	}
	// 没有历史的对象不生成 history
	app.Object("opportunity").History = false
	specs, _ = svc.ObjectCapabilities(app, app.Object("opportunity"))
	if slices.Contains(specIDs(specs), "crm.opportunity.history") {
		t.Error("history 未开启")
	}
}

func TestObjectCapabilitiesDisabledHiddenAndDescriptions(t *testing.T) {
	svc := New(Deps{})
	app := testModel("crm")
	o := app.Object("opportunity")
	o.Disabled = []string{"aggregate", "delete", "query"}
	o.Tier = contract.TierHidden
	o.Descriptions = map[string]string{"query": "按条件查找商机"}
	specs, err := svc.ObjectCapabilities(app, o)
	if err != nil {
		t.Fatal(err)
	}
	ids := specIDs(specs)
	if slices.Contains(ids, "crm.opportunity.aggregate") || slices.Contains(ids, "crm.opportunity.delete") || !slices.Contains(ids, "crm.opportunity.query") {
		t.Fatalf("%v", ids)
	}
	for _, s := range specs {
		if s.Tier != contract.TierHidden || s.Expose.MCP || !s.Expose.UI {
			t.Errorf("%s 应为 hidden 且只在界面", s.ID)
		}
		if s.ID == "crm.opportunity.query" && s.Description != "按条件查找商机" {
			t.Errorf("描述覆盖: %s", s.Description)
		}
	}
}

func TestQueryInputSchema(t *testing.T) {
	app := testModel("crm")
	in := queryInputSchema(app, app.Object("opportunity"))
	mustValidate(t, in, `{"filter":{"and":[{"field":"stage","op":"in","value":["won"]},{"or":[{"field":"owner_id","op":"eq","value":"$me"},{"not":{"field":"customer.level","op":"eq","value":"A"}}]}]},"sort":[{"field":"updated_at","dir":"desc"}],"fields":["name","total"],"expand":["customer"],"limit":50,"cursor":null,"includeDeleted":false}`)
	mustValidate(t, in, `{}`)
	mustValidate(t, in, `{"fields":["title"]}`)
	mustReject(t, in, `{"limit":201}`)
	mustReject(t, in, `{"filter":{"field":"nope","op":"eq","value":1}}`)
	mustReject(t, in, `{"filter":{"field":"stage","op":"like","value":1}}`)
	mustReject(t, in, `{"expand":["stage"]}`)
	mustReject(t, in, `{"x":1}`)
	if !strings.Contains(string(in), `"owner_id"`) || len(in) > 8*1024 {
		t.Fatal(string(in))
	}
	ag := aggregateInputSchema(app, app.Object("opportunity"))
	mustValidate(t, ag, `{"filter":{},"groupBy":["stage",{"field":"created_at","trunc":"month"}],"metrics":[{"fn":"count","as":"n"},{"fn":"sum","field":"total","as":"amount"}],"having":{"field":"n","op":"gt","value":0},"sort":[{"field":"amount","dir":"desc"}],"limit":100}`)
	mustReject(t, ag, `{"metrics":[{"fn":"median","as":"n"}]}`)
	mustReject(t, ag, `{}`)
	gt := getInputSchema(app, app.Object("opportunity"))
	mustValidate(t, gt, `{"id":"01900000-0000-7000-8000-000000000001","fields":["name"],"expand":["customer"]}`)
	mustReject(t, gt, `{}`)
}

// 引用、人员、部门、附件类字段的示例值必须是 uuid（或 uuid 列表），否则能力的示例校验失败（第 10.1.1 节 examples 须通过 inputSchema）。
func TestExampleValueUUIDTypes(t *testing.T) {
	isUUID := func(v any) bool {
		s, ok := v.(string)
		return ok && len(s) == 36 && strings.Count(s, "-") == 4
	}
	for _, typ := range []model.LogicalType{model.TypeRef, model.TypeUser, model.TypeDepartment, model.TypeFile} {
		if v := exampleValue(&model.Field{Type: typ}); !isUUID(v) {
			t.Errorf("%s 的示例值应为 uuid，得到 %v", typ, v)
		}
	}
	for _, typ := range []model.LogicalType{model.TypeMultiref, model.TypeMultiuser, model.TypeMultifile} {
		v, ok := exampleValue(&model.Field{Type: typ}).([]any)
		if !ok || len(v) != 1 || !isUUID(v[0]) {
			t.Errorf("%s 的示例值应为 [uuid]，得到 %v", typ, v)
		}
	}
}

// 没有可分组字段的对象（如只有文本列的外部表）：aggregate 的 inputSchema 仍须是合法 Schema，
// groupBy 的 enum 不能为 null（否则整个应用的能力注册失败）。
func TestAggregateSchemaWithoutGroupableFields(t *testing.T) {
	o := &model.Object{Name: "note", Fields: []*model.Field{{Name: "body", Type: model.TypeText}}, External: &model.External{}}
	ag := aggregateInputSchema(&model.App{}, o)
	if strings.Contains(string(ag), `"enum":null`) {
		t.Fatalf("groupBy enum 为 null：%s", ag)
	}
	if _, err := compileSchema("agg-nogroup", ag); err != nil {
		t.Fatal(err)
	}
}
