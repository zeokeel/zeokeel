package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 分级管理员 org_admin（ADR-096）：只能调用组织维护类能力（范围由 handler 判定），平台级配置仍只限 platform_admin。
func TestRequirementForOrgAdmin(t *testing.T) {
	cases := map[string]Requirement{
		"platform.user.list":            RequireAdminOrOrgAdmin,
		"platform.user.get":             RequireAdminOrOrgAdmin,
		"platform.user.create":          RequireAdminOrOrgAdmin,
		"platform.user.update":          RequireAdminOrOrgAdmin,
		"platform.user.disable":         RequireAdminOrOrgAdmin,
		"platform.user.enable":          RequireAdminOrOrgAdmin,
		"platform.user.reset_password":  RequireAdminOrOrgAdmin,
		"platform.user.revoke_sessions": RequireAdminOrOrgAdmin,
		"platform.department.create":    RequireAdminOrOrgAdmin,
		"platform.department.update":    RequireAdminOrOrgAdmin,
		"platform.department.move":      RequireAdminOrOrgAdmin,
		"platform.department.archive":   RequireAdminOrOrgAdmin,
		"platform.group.create":         RequireAdminOrOrgAdmin,
		"platform.group.update":         RequireAdminOrOrgAdmin,
		"platform.group.delete":         RequireAdminOrOrgAdmin,
		"platform.group.add_member":     RequireAdminOrOrgAdmin,
		"platform.group.remove_member":  RequireAdminOrOrgAdmin,
		"platform.group.list":           RequireAdminOrAppManagerOrOrgAdmin,
		"platform.group.get":            RequireAdminOrAppManagerOrOrgAdmin,
		"platform.role.list":            RequireAdminOrOrgAdmin,
		"platform.role.bind":            RequireAdminOrOrgAdmin,
		"platform.role.unbind":          RequireAdminOrOrgAdmin,
		"platform.audit.query":          RequireAdminOrAuditorOrOrgAdmin,
		"platform.company.list":         RequireLoggedIn,
		"platform.company.set":          RequirePlatformAdmin,
		"platform.app.set_company":      RequirePlatformAdmin,
		"platform.idp.create":           RequirePlatformAdmin,
		"platform.settings.update":      RequirePlatformAdmin,
		"platform.app.disable":          RequirePlatformAdmin,
		"platform.user.set_positions":   RequirePlatformAdmin,
	}
	for id, want := range cases {
		if got := RequirementFor(id); got != want {
			t.Errorf("RequirementFor(%s) = %v, want %v", id, got, want)
		}
	}
}

func TestAuthorizerOrgAdmin(t *testing.T) {
	uOrg := uuid.MustParse("01930000-0000-7000-8000-00000000a006")
	a := NewAuthorizer(&fakeSubjects{
		subjects: map[uuid.UUID]Subject{
			uAdmin:    {Active: true, PlatformRoles: []string{RolePlatformAdmin}},
			uOrg:      {Active: true, PlatformRoles: []string{RoleOrgAdmin}},
			uUser:     {Active: true},
			uAuditor:  {Active: true, PlatformRoles: []string{RoleAuditor}},
			uAppAdmin: {Active: true},
		},
		appAdmin: map[uuid.UUID]bool{uAppAdmin: true},
	})
	cases := []struct {
		user  uuid.UUID
		id    string
		allow bool
	}{
		{uOrg, "platform.user.list", true},
		{uOrg, "platform.user.create", true},
		{uOrg, "platform.department.move", true},
		{uOrg, "platform.group.add_member", true},
		{uOrg, "platform.group.list", true},
		{uOrg, "platform.role.bind", true},
		{uOrg, "platform.audit.query", true},
		{uOrg, "platform.idp.create", false},
		{uOrg, "platform.settings.update", false},
		{uOrg, "platform.app.disable", false},
		{uOrg, "platform.company.set", false},
		{uAdmin, "platform.user.create", true},
		{uAdmin, "platform.company.set", true},
		{uUser, "platform.user.list", false},
		{uAuditor, "platform.user.list", false},
		{uAuditor, "platform.audit.query", true},
		{uAppAdmin, "platform.group.list", true},
		{uAppAdmin, "platform.group.create", false},
	}
	for _, c := range cases {
		p := &contract.Principal{UserID: c.user, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
		got, err := a.CanInvoke(context.Background(), p, c.id)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.allow {
			t.Errorf("CanInvoke(%s, %s) = %v, want %v", c.user, c.id, got, c.allow)
		}
	}
}

// 管理范围的判定（纯函数部分）：范围内 = 闭包展开；严格下级 = 范围内且不是范围根。
func TestOrgScopeContains(t *testing.T) {
	root := uuid.MustParse("01930000-0000-7000-8000-0000000000d1")
	child := uuid.MustParse("01930000-0000-7000-8000-0000000000d2")
	other := uuid.MustParse("01930000-0000-7000-8000-0000000000d9")
	sc := &orgScope{roots: []uuid.UUID{root}, depts: map[uuid.UUID]bool{root: true, child: true}}
	if !sc.has(root) || !sc.has(child) || sc.has(other) {
		t.Fatal("has")
	}
	if sc.below(root) || !sc.below(child) || sc.below(other) {
		t.Fatal("below")
	}
	if err := sc.checkDepts([]uuid.UUID{root, child}); err != nil {
		t.Fatal(err)
	}
	if err := sc.checkDepts([]uuid.UUID{child, other}); !isForbidden(err) {
		t.Fatalf("越界部门应 forbidden：%v", err)
	}
	if err := sc.checkDepts(nil); !isForbidden(err) {
		t.Fatalf("没有部门应 forbidden：%v", err)
	}
	var global *orgScope
	if !global.has(other) || !global.below(root) || global.checkDepts(nil) != nil {
		t.Fatal("nil 范围表示全局（platform_admin）")
	}
}

func isForbidden(err error) bool {
	e := contract.AsError(err)
	return e != nil && e.Code == contract.CodeForbidden
}
