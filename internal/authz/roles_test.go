package authz

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

// Policy.Roles：内置角色在前，其后按 DSL 顺序；标题来自 DSL（内置角色为固定标题）。
func TestPolicyRoles(t *testing.T) {
	app := crmApp("crm")
	app.role("sales").Title = "销售"
	p, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range p.Roles() {
		got = append(got, r.Name+"/"+r.Title)
	}
	want := []string{"admin/应用负责人", "developer/应用开发者", "biz_admin/业务管理员", "sales/销售", "sales_manager/", "viewer/", "big_deals/"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
}

// 第 10.4.2 节 role.* 的能力描述与第 10.1.2、10.1.3 节的默认值。
func TestRoleSpecs(t *testing.T) {
	r := NewRoles(RolesOptions{})
	specs := r.Specs("crm")
	byID := map[string]contract.CapabilitySpec{}
	for _, s := range specs {
		byID[s.ID] = s
		for _, err := range contracttest.CheckSpecStatic(s) {
			t.Error(err)
		}
		if s.Scope != contract.ScopeApp || s.App != "crm" || s.Verb != contract.VerbOther || s.Tier != contract.TierExtended ||
			!s.Expose.MCP || !s.Expose.UI || s.Source != contract.SourceStatic || s.Reauth {
			t.Errorf("%s：%+v", s.ID, s)
		}
	}
	if len(specs) != 6 {
		t.Fatalf("%d 个能力", len(specs))
	}
	for _, id := range []string{"crm.role.list", "crm.role.members", "crm.role.impact", "crm.role.explain"} {
		s, ok := byID[id]
		if !ok || s.Kind != contract.KindQuery || s.Risk != contract.RiskLow || s.Confirm != contract.ConfirmNone ||
			s.Idempotent || s.Annotations != (contract.Annotations{ReadOnly: true, Idempotent: true}) {
			t.Errorf("%s：%+v", id, s)
		}
	}
	for _, id := range []string{"crm.role.bind", "crm.role.unbind"} {
		s, ok := byID[id]
		if !ok || s.Kind != contract.KindMutation || s.Risk != contract.RiskHigh || s.Confirm != contract.ConfirmHuman ||
			!s.Idempotent || s.Annotations != (contract.Annotations{Destructive: true}) || s.Audit != contract.AuditMutation {
			t.Errorf("%s：%+v", id, s)
		}
		var in struct {
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(s.Input, &in); err != nil || len(in.Required) != 3 {
			t.Errorf("%s 输入：%s", id, s.Input)
		}
	}
}

func TestParseNamedSQL(t *testing.T) {
	got := parseNamedSQL("-- 文件注释\n-- name: a\n-- 段注释\nSELECT 1\n  FROM x;\n\n-- name: b\nSELECT 2;\n")
	if len(got) != 2 || got["a"] != "SELECT 1\n  FROM x" || got["b"] != "SELECT 2" {
		t.Fatalf("%q", got)
	}
	for _, n := range []string{"member_counts", "members", "subject_names", "user_exists", "group_exists", "department_exists",
		"idempotency_placeholder", "idempotency_done", "bind", "unbind", "admin_holder_exists"} {
		if rolesSQL[n] == "" {
			t.Errorf("roles.sql 缺少 %s", n)
		}
	}
	if subjectsSQL["effective_roles"] == "" || subjectsSQL["user_departments"] == "" {
		t.Fatal("subjects.sql")
	}
	if orgSQL["is_subordinate"] == "" || orgSQL["in_department"] == "" {
		t.Fatal("org.sql")
	}
}
