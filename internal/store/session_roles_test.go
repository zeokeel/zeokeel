package store

import (
	"slices"
	"testing"
)

// 第 8.10 节、ADR-240：业务管理员写入会话变量时额外含 rol_admin；开发者不影响；不修改输入。
func TestSessionRoleIDs(t *testing.T) {
	in := []string{"rol_sales", RoleBizAdminID}
	if got := SessionRoleIDs(in); !slices.Equal(got, []string{"rol_sales", RoleBizAdminID, RoleAdminID}) {
		t.Fatal(got)
	}
	if !slices.Equal(in, []string{"rol_sales", RoleBizAdminID}) {
		t.Fatal("不能修改输入")
	}
	if got := SessionRoleIDs([]string{RoleDeveloperID}); !slices.Equal(got, []string{RoleDeveloperID}) {
		t.Fatal(got)
	}
	if got := SessionRoleIDs([]string{RoleAdminID, RoleBizAdminID}); !slices.Equal(got, []string{RoleAdminID, RoleBizAdminID}) {
		t.Fatal(got)
	}
	if got := SessionRoleIDs(nil); got == nil || len(got) != 0 {
		t.Fatalf("%#v", got)
	}
}
