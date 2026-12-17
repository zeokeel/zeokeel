package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 应用构建者 app_creator（v2，第 8.3 节、第 8.11 节、ADR-023）。
func TestRequirementForAppBuilding(t *testing.T) {
	cases := map[string]Requirement{
		"platform.app.create":    RequireAdminOrCreator,
		"platform.app.discard":   RequireLoggedIn,       // 创建者本人或 platform_admin，由 handler 判定
		"platform.template.list": RequireAdminOrCreator, // ADR-229：全局构建入口只给平台管理员与应用构建者
		"platform.template.get":  RequireAdminOrCreator,
		"platform.app.delete":    RequirePlatformAdmin,
		"platform.app.disable":   RequirePlatformAdmin,
		"platform.app.import":    RequireAdminOrAppDeveloper, // 新建导入仅 platform_admin、升级导入为目标应用的负责人或开发者：Authorize 按参数判定（ADR-097）
		"platform.position.list": RequireAdminOrCreatorOrAppDeveloper,
	}
	for id, want := range cases {
		if got := RequirementFor(id); got != want {
			t.Errorf("RequirementFor(%s) = %v, want %v", id, got, want)
		}
	}
	if RequireAdminOrCreator.String() != "platform_admin|app_creator" ||
		RequireAdminOrCreatorOrAppDeveloper.String() != "platform_admin|app_creator|app_developer" ||
		RequireAdminOrAppDeveloper.String() != "platform_admin|app_developer" ||
		RequireAdminOrAppManagerOrOrgAdmin.String() != "platform_admin|app_manager|org_admin" {
		t.Fatal("String")
	}
}

func TestAuthorizerAppCreator(t *testing.T) {
	uCreator := uuid.MustParse("01930000-0000-7000-8000-00000000a0c1")
	a := NewAuthorizer(&fakeSubjects{
		subjects: map[uuid.UUID]Subject{
			uAdmin:    {Active: true, PlatformRoles: []string{RolePlatformAdmin}},
			uCreator:  {Active: true, PlatformRoles: []string{RoleAppCreator}},
			uUser:     {Active: true},
			uAppAdmin: {Active: true},
			uAuditor:  {Active: true, PlatformRoles: []string{RoleAuditor}},
		},
		appAdmin: map[uuid.UUID]bool{uAppAdmin: true},
	})
	cases := []struct {
		user  uuid.UUID
		id    string
		allow bool
	}{
		{uCreator, "platform.app.create", true},
		{uAdmin, "platform.app.create", true},
		{uUser, "platform.app.create", false},
		{uAppAdmin, "platform.app.create", false},
		{uAuditor, "platform.app.create", false},
		{uCreator, "platform.app.discard", true},
		{uUser, "platform.app.discard", true}, // handler 再判定是否为创建者
		{uCreator, "platform.app.delete", false},
		{uCreator, "platform.app.disable", false},
		{uCreator, "platform.app.enable", false},
		{uCreator, "platform.app.import", false},
		{uCreator, "platform.app.export", false},
		{uCreator, "platform.template.list", true},
		{uCreator, "platform.template.get", true},
		{uAppAdmin, "platform.template.list", false}, // ADR-229
		{uAppAdmin, "platform.template.get", false},
		{uAdmin, "platform.template.get", true},
		{uUser, "platform.template.list", false},
		{uAuditor, "platform.template.list", false},
		{uCreator, "platform.group.list", false},
	}
	for _, c := range cases {
		p := &contract.Principal{UserID: c.user, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
		got, err := a.CanInvoke(context.Background(), p, c.id)
		if err != nil {
			t.Fatalf("CanInvoke(%s, %s): %v", c.user, c.id, err)
		}
		if got != c.allow {
			t.Errorf("CanInvoke(%s, %s) = %v, want %v", c.user, c.id, got, c.allow)
		}
	}
}
