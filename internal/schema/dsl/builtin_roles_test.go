package dsl

import (
	"testing"
)

const secondRole = `---
apiVersion: paas.example.com/v1
kind: Role
metadata:
  name: viewer
  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E431
  title: 只读
spec:
  permissions:
    - objects: ["*"]
      actions: [read]
`

// ADR-228：DSL 中定义 developer / biz_admin 为警告 reserved_role_name，不阻止发布。
func TestReservedBuiltinRoleNamesWarn(t *testing.T) {
	for _, name := range []string{"developer", "biz_admin"} {
		r := validate(t, replace(m1App, "  name: sales\n", "  name: "+name+"\n"), Options{Expr: fakeExpr{}})
		if !r.OK() {
			t.Fatalf("%s 应能通过：%s", name, r.Diagnostics.Error())
		}
		found := false
		for _, d := range r.Diagnostics.Warnings() {
			if d.Code == CodeReservedRoleName && d.Path == "/metadata/name" && d.Step == 4 {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s：缺少 reserved_role_name 警告：%s", name, r.Diagnostics.Error())
		}
	}
	// 保留 ID
	for _, id := range []string{"rol_developer", "rol_biz_admin"} {
		r := validate(t, replace(m1App, "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430", id), Options{Expr: fakeExpr{}})
		expectDiag(t, r, 4, CodeID, "/metadata/id", id)
	}
}

// ADR-231：spec.default 至多一个角色。
func TestDefaultRole(t *testing.T) {
	src := replace(m1App, "  title: 销售\nspec:\n", "  title: 销售\nspec:\n  default: true\n")
	r := validate(t, src, Options{Expr: fakeExpr{}})
	if !r.OK() || !r.App.Role("sales").Spec.Default {
		t.Fatalf("单个默认角色：%s", r.Diagnostics.Error())
	}
	two := src + replace(secondRole, "spec:\n", "spec:\n  default: true\n")
	r = validate(t, two, Options{Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeDuplicateDefaultRole, "/spec/default", "默认")
	if r.OK() {
		t.Fatal("两个默认角色应为错误")
	}
}
