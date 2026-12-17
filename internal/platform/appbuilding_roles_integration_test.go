package platform

import (
	"slices"
	"testing"
)

// platform.role.bind 可以授予 app_creator（v2，第 8.3 节）；role.list 列出它。
func TestPlatformRoleAppCreator(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("builder"))
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{"role": "app_creator", "subjectType": "user", "subjectId": u})
	sub, err := e.svc.Subject(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sub.PlatformRoles, RoleAppCreator) {
		t.Fatalf("平台角色 = %v", sub.PlatformRoles)
	}
	res := e.mustInvoke(t, e.admin, "platform.role.list", map[string]any{})
	found := false
	for _, r := range res["roles"].([]any) {
		m := r.(map[string]any)
		if m["role"] == "app_creator" {
			found = m["title"] == "应用构建者"
			for _, mem := range m["members"].([]any) {
				if mem.(map[string]any)["subjectId"] == u.String() {
					found = found && true
				}
			}
		}
	}
	if !found {
		t.Fatalf("role.list 应包含 app_creator: %v", res)
	}
	r := e.mustInvoke(t, e.admin, "platform.role.unbind", map[string]any{"role": "app_creator", "subjectType": "user", "subjectId": u})
	if r["removed"] != true {
		t.Fatalf("unbind: %v", r)
	}
}
