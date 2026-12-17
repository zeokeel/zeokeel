package templates

import (
	"slices"
	"testing"
)

// templateSearchFields 是各模板常用对象显式声明的检索字段（复查第 6 项、ADR-103）：
// 在标题与编号之外，加上用户常用来找记录的简称、联系人、电话、型号等。敏感字段不参与检索。
var templateSearchFields = map[string]map[string][]string{
	"crm": {
		"customer":    {"name", "short_name", "code", "phone", "email"},
		"contact":     {"name", "mobile", "email", "job_title"},
		"opportunity": {"name", "code"},
		"contract":    {"name", "code"},
	},
	"asset":      {"asset": {"name", "code", "serial_no", "brand_model"}},
	"contract":   {"contract": {"name", "code"}, "counterparty": {"name", "code", "credit_code", "contact_name", "phone"}},
	"expense":    {"expense_claim": {"title", "code", "payee_name"}},
	"inspection": {"inspection_plan": {"name", "code", "area"}, "nonconformance": {"title", "code"}},
	"inventory":  {"item": {"name", "sku", "spec_model", "barcode"}},
	"itsm":       {"ticket": {"title", "code", "contact_name", "contact_phone"}, "kb_article": {"title", "code", "keywords"}},
	"oa":         {"expense_claim": {"title", "code"}, "seal_request": {"document_name", "code", "counterparty"}},
	"project":    {"project": {"name", "code"}, "task": {"title", "code"}, "issue": {"title", "code"}},
	"purchase": {
		"supplier":         {"name", "code", "contact_name", "phone"},
		"purchase_order":   {"subject", "code"},
		"purchase_request": {"title", "code"},
	},
	"recruit": {"candidate": {"name", "code", "email", "current_company"}, "job_requisition": {"position", "code"}},
	"visitor": {"visitor": {"name", "company"}, "visit_request": {"name", "code", "company", "host_name"}},
}

func TestTemplateSearchFields(t *testing.T) {
	for name, objs := range templateSearchFields {
		app := mustApp(t, name)
		for obj, want := range objs {
			var got []string
			for _, o := range app.Objects {
				if o.Metadata.Name == obj {
					if !o.DeclaresSearch() {
						t.Errorf("%s.%s 没有声明 search.fields", name, obj)
					}
					got = o.SearchFields()
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s.%s search.fields = %v，期望 %v", name, obj, got, want)
			}
		}
	}
}
