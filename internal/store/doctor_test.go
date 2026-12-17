package store

import (
	"fmt"
	"testing"
)

func TestFormatChecks(t *testing.T) {
	s := FormatChecks([]Check{
		{ID: "a", Name: "检查 A", Status: StatusOK},
		{ID: "b", Name: "检查 B", Status: StatusError, Message: "坏了", Details: []string{"x", "y"}},
	})
	want := "[ok] 检查 A\n[error] 检查 B：坏了\n    - x\n    - y\n"
	if s != want {
		t.Fatalf("got %q", s)
	}
}

func TestAllowedMembership(t *testing.T) {
	req := expectedMemberships([]string{"crm"})
	cases := []struct {
		m    membership
		want bool
	}{
		{membership{role: "zeokeel_app_crm_rw", member: RoleRuntime, setRole: true}, true},
		{membership{role: "zeokeel_app_crm_rw", member: RoleRuntime, inherit: true, setRole: true}, false},
		{membership{role: "zeokeel_app_crm_rw", member: RoleMigrator, admin: true}, true},
		{membership{role: RoleRuntime, member: RoleAdmin, admin: true}, true},
		{membership{role: RoleRuntime, member: RoleMigrator, admin: true}, false},
		{membership{role: "zeokeel_app_crm_bi", member: "zeokeel_bi_crm", inherit: true, setRole: true}, true},
		{membership{role: "zeokeel_app_crm_bi", member: "zeokeel_bi_oa", inherit: true, setRole: true}, false},
		{membership{role: "pg_read_all_stats", member: RoleAdmin, admin: true, inherit: true, setRole: true}, true},
		{membership{role: RolePlatformOwner, member: RoleRuntime, inherit: true, setRole: true}, false},
	}
	for _, c := range cases {
		if got := allowedMembership(c.m, req); got != c.want {
			t.Errorf("%+v: got %v", c.m, got)
		}
	}
	if FormatChecks(nil) != "" {
		t.Fatal("空结果应输出空串")
	}
}

func TestParseAppRole(t *testing.T) {
	for name, want := range map[string]string{
		"zeokeel_app_crm_owner":         "crm/false/owner",
		"zeokeel_app_crm_bi":            "crm/false/bi",
		"zeokeel_app_crm_test_migrator": "crm/true/migrator",
		"zeokeel_app_crm_test_rw":       "crm/true/rw",
		"zeokeel_app_crm_test_bi":       "", // 测试环境没有 BI 角色
		"zeokeel_app_crm_x":             "",
	} {
		key, test, kind, ok := parseAppRole(name)
		got := ""
		if ok {
			got = fmt.Sprintf("%s/%v/%s", key, test, kind)
		}
		if got != want {
			t.Errorf("%s：%q，应为 %q", name, got, want)
		}
	}
}
