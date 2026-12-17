package platform

import (
	"context"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

type fakeTemplates struct{ items []Template }

func (f fakeTemplates) Templates(context.Context) ([]Template, error) { return f.items, nil }

func sampleTemplates() []Template {
	return []Template{
		{Name: "oa", Title: "行政办公", Summary: "请假、报销、用印", Category: "admin", Tags: []string{"审批"},
			Icon: "audit", Color: "#2F6FDE", Complexity: "standard", Scope: TemplateScope{Objects: 3, Roles: 3},
			Description: "OA 说明", HasSamples: true, Sources: "apiVersion: x\nkind: Application\n",
			ScopeDetail: TemplateScopeDetail{Objects: []TemplateObject{{Name: "leave_request", Title: "请假", Fields: 6}}}},
		{Name: "crm", Title: "客户关系管理", Summary: "客户与商机", Category: "sales", Tags: []string{"销售", "商机"},
			Icon: "briefcase", Color: "#3358D4", Complexity: "advanced", Industries: []string{"general"}},
		{Name: "visitor", Title: "访客登记", Summary: "预约与签到", Category: "admin", Icon: "idcard", Color: "#123456", Complexity: "basic"},
	}
}

func templateService(t *testing.T, cat TemplateCatalog) *testEnv {
	t.Helper()
	svc, err := New(Deps{DB: noDB{}, Templates: cat})
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{svc: svc}
}

func TestTemplateList(t *testing.T) {
	e := templateService(t, fakeTemplates{sampleTemplates()})
	p := principal(uAdmin)
	res := e.mustInvoke(t, p, "platform.template.list", map[string]any{})
	items := res["items"].([]any)
	var names []string
	for _, it := range items {
		m := it.(map[string]any)
		names = append(names, m["name"].(string))
		if _, ok := m["sources"]; ok {
			t.Fatal("list 不应返回 sources")
		}
		if _, ok := m["scopeDetail"]; ok {
			t.Fatal("list 不应返回 scopeDetail")
		}
		for _, k := range []string{"departments", "industries", "tags", "screenshots"} {
			if _, ok := m[k].([]any); !ok {
				t.Fatalf("%s 应为数组: %v", k, m)
			}
		}
	}
	// objectTitles：模板包含的对象标题（按 DSL 顺序），向导据此预填需求描述（第 14.6 节）
	for _, it := range items {
		m := it.(map[string]any)
		ot, ok := m["objectTitles"].([]any)
		if !ok {
			t.Fatalf("objectTitles 应为数组: %v", m)
		}
		if m["name"] == "oa" && (len(ot) != 1 || ot[0] != "请假") {
			t.Fatalf("oa objectTitles = %v", ot)
		}
	}
	// 按分类（第 14.8.1 节分类表顺序：sales 在 admin 前），同一分类按标题
	want := []string{"crm", "oa", "visitor"} // 标题按码点："行" < "访"
	if len(names) != 3 || names[0] != want[0] || names[1] != want[1] || names[2] != want[2] {
		t.Fatalf("顺序 = %v, want %v", names, want)
	}
	res = e.mustInvoke(t, p, "platform.template.list", map[string]any{"category": "admin"})
	if n := len(res["items"].([]any)); n != 2 {
		t.Fatalf("按分类过滤: %d", n)
	}
	for q, want := range map[string]string{"商机": "crm", "VISIT": "visitor", "请假": "oa"} {
		res = e.mustInvoke(t, p, "platform.template.list", map[string]any{"q": q})
		items := res["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["name"] != want {
			t.Fatalf("q=%s: %v", q, items)
		}
	}
}

func TestTemplateGet(t *testing.T) {
	e := templateService(t, fakeTemplates{sampleTemplates()})
	res := e.mustInvoke(t, principal(uAdmin), "platform.template.get", map[string]any{"name": "oa"})
	if res["description"] != "OA 说明" || res["hasSamples"] != true || res["sources"] == "" {
		t.Fatalf("get: %v", res)
	}
	sd := res["scopeDetail"].(map[string]any)
	if objs := sd["objects"].([]any); len(objs) != 1 || objs[0].(map[string]any)["fields"] != float64(6) {
		t.Fatalf("scopeDetail: %v", sd)
	}
	for _, k := range []string{"roles", "approvals", "workflows", "views", "forms"} {
		if _, ok := sd[k].([]any); !ok {
			t.Fatalf("scopeDetail.%s 应为数组: %v", k, sd)
		}
	}
	_, err := e.invoke(t, principal(uAdmin), "platform.template.get", map[string]any{"name": "nope"})
	wantCode(t, err, contract.CodeNotFound)
}

func TestTemplateCatalogUnavailable(t *testing.T) {
	e := templateService(t, nil)
	_, err := e.invoke(t, principal(uAdmin), "platform.template.list", map[string]any{})
	wantCode(t, err, contract.CodeUnavailable)
}

func TestTemplateSpecs(t *testing.T) {
	e := templateService(t, fakeTemplates{sampleTemplates()})
	for _, id := range []string{"platform.template.list", "platform.template.get"} {
		s, ok := e.svc.Spec(id)
		if !ok {
			t.Fatalf("缺少 %s", id)
		}
		if s.Kind != contract.KindQuery || s.Risk != contract.RiskLow {
			t.Fatalf("%s: kind=%v risk=%v", id, s.Kind, s.Risk)
		}
		for _, err := range contracttest.CheckSpecStatic(s) {
			t.Error(err)
		}
		checkExamples(t, s, principal(uAdmin))
	}
}
