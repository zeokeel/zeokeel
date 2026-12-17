package templates

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// TestCRMClaimAction：公海客户的 "领取" 动作（ADR-050）：对象级 mutation，可对多条选中记录执行，执行前确认；
// 流程把客户负责人改为当前用户；销售与经理只能在公海范围内领取；公海视图显示该按钮。
func TestCRMClaimAction(t *testing.T) {
	app := mustApp(t, "crm")
	var claim *dsl.Action
	for _, a := range app.Actions {
		if a.Metadata.Name == "claim" {
			claim = a
		}
	}
	if claim == nil {
		t.Fatal("crm 应有动作 claim")
	}
	sp := claim.Spec
	if sp.Object != "customer" || sp.Kind != "mutation" || sp.Run.Workflow != "claim_customer" {
		t.Fatalf("claim = %+v", sp)
	}
	if sp.UI == nil || !sp.UI.Bulk || sp.UI.ConfirmText == "" {
		t.Errorf("claim 应可批量执行并有确认文案：%+v", sp.UI)
	}
	if claim.Metadata.Titles["en-US"] == "" {
		t.Errorf("claim 应有英文显示名")
	}
	var src string
	for _, w := range app.Workflows {
		if w.Metadata.Name == "claim_customer" {
			src = app.Doc(w).Source
		}
	}
	for _, want := range []string{"capability: crm.customer.get", "capability: crm.customer.assign", "owner_id: ${ user.id }", "id: ${ input.id }"} {
		if !strings.Contains(src, want) {
			t.Errorf("流程 claim_customer 应包含 %q", want)
		}
	}
	for _, r := range []string{"sales", "sales_manager"} {
		if got := scopes(grants(mustRole(t, app, r), "customer", "claim")); !slices.Equal(got, []string{publicPool}) {
			t.Errorf("%s 领取客户的范围 = %v，期望只在公海", r, got)
		}
	}
	if len(grants(mustRole(t, app, "sales_director"), "customer", "claim")) > 0 {
		t.Errorf("总监只读，不应领取客户")
	}
	var pool *dsl.View
	for _, v := range app.Views {
		if v.Metadata.Name == "customer_pool" {
			pool = v
		}
	}
	if pool == nil || !slices.Contains(pool.Spec.Actions, "claim") {
		t.Errorf("公海客户视图应显示 claim")
	}
}

// TestCRMCascade：联系人、商机按所选客户筛选（级联选择，ADR-051）。
func TestCRMCascade(t *testing.T) {
	app := mustApp(t, "crm")
	for _, c := range []struct{ obj, field string }{
		{"opportunity", "contact"}, {"followup", "contact"}, {"followup", "opportunity"}, {"contract", "opportunity"},
	} {
		f := app.Object(c.obj).Field(c.field)
		if f == nil || f.XRef == nil || !reflect.DeepEqual(f.XRef.Match, map[string]string{"customer": "customer"}) {
			t.Errorf("%s.%s 应按 customer 级联：%+v", c.obj, c.field, f)
		}
	}
}

// TestCRMFieldTitles：客户对象的字段都有英文显示名（ADR-052）。
func TestCRMFieldTitles(t *testing.T) {
	o := mustApp(t, "crm").Object("customer")
	for _, p := range o.Spec.Schema.Properties {
		if p.Schema.XTitles["en-US"] == "" {
			t.Errorf("customer.%s 缺少 x-zeokeel-titles.en-US", p.Name)
		}
	}
}

// TestSamplesSatisfyCascade：示例数据满足级联选择——引用的记录与本记录在 match 声明的字段上取值相同。
func TestSamplesSatisfyCascade(t *testing.T) {
	for _, name := range Names() {
		app := mustApp(t, name)
		samples, err := Samples(name)
		if err != nil {
			t.Fatal(err)
		}
		byID := map[string]map[string]any{}
		for _, list := range samples {
			for _, s := range list {
				if s.ID != "" {
					byID[s.ID] = s.Fields
				}
			}
		}
		for obj, list := range samples {
			o := app.Object(obj)
			if o == nil {
				continue
			}
			for _, p := range o.Spec.Schema.Properties {
				r := p.Schema.XRef
				if r == nil || len(r.Match) == 0 {
					continue
				}
				for i, s := range list {
					id, ok := SampleRef(s.Fields[p.Name])
					if !ok {
						continue
					}
					target := byID[id]
					for tf, sf := range r.Match {
						tv, sv := target[tf], s.Fields[sf]
						if tv != nil && sv != nil && !reflect.DeepEqual(tv, sv) {
							t.Errorf("%s: %s[%d].%s = %v 的 %s 为 %v，与本记录的 %s = %v 不一致", name, obj, i, p.Name, s.Fields[p.Name], tf, tv, sf, sv)
						}
					}
				}
			}
		}
	}
}
