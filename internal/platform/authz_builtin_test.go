package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 应用内置角色对平台能力的区分（第 8.11 节、ADR-227、ADR-229）：
// position.list 与 app.import 给任一应用负责人 / 开发者；group.list / get 给任一应用负责人 / 业务管理员；
// template.* 只给 platform_admin 与 app_creator。
func TestAuthorizerAppBuiltinRoles(t *testing.T) {
	uOwner := uuid.MustParse("01930000-0000-7000-8000-00000000b001")
	uDev := uuid.MustParse("01930000-0000-7000-8000-00000000b002")
	uBiz := uuid.MustParse("01930000-0000-7000-8000-00000000b003")
	a := NewAuthorizer(&fakeSubjects{
		subjects: map[uuid.UUID]Subject{
			uOwner: {Active: true}, uDev: {Active: true}, uBiz: {Active: true}, uUser: {Active: true},
			uAdmin: {Active: true, PlatformRoles: []string{RolePlatformAdmin}},
		},
		builtin: map[uuid.UUID]AppBuiltinRoles{
			uOwner: {Owner: true}, uDev: {Developer: true}, uBiz: {BizAdmin: true},
		},
	})
	cases := []struct {
		user  uuid.UUID
		id    string
		allow bool
	}{
		{uOwner, "platform.position.list", true},
		{uDev, "platform.position.list", true},
		{uBiz, "platform.position.list", false},
		{uUser, "platform.position.list", false},
		{uOwner, "platform.app.import", true},
		{uDev, "platform.app.import", true},
		{uBiz, "platform.app.import", false},
		{uOwner, "platform.group.list", true},
		{uOwner, "platform.group.get", true},
		{uBiz, "platform.group.list", true},
		{uBiz, "platform.group.get", true},
		{uDev, "platform.group.list", false},
		{uDev, "platform.group.get", false},
		{uOwner, "platform.template.list", false},
		{uDev, "platform.template.get", false},
		{uBiz, "platform.template.list", false},
		{uOwner, "platform.app.assign_owner", false},
		{uAdmin, "platform.app.assign_owner", true},
		{uUser, "platform.me.permissions", true},
		{uUser, "platform.user.app_access", false},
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

func TestRequirementForPermissionCapabilities(t *testing.T) {
	cases := map[string]Requirement{
		"platform.me.permissions":   RequireLoggedIn,
		"platform.user.app_access":  RequireAdminOrOrgAdmin,
		"platform.app.assign_owner": RequirePlatformAdmin,
	}
	for id, want := range cases {
		if got := RequirementFor(id); got != want {
			t.Errorf("RequirementFor(%s) = %v, want %v", id, got, want)
		}
	}
}

// 审计员对计费只读（ADR-237）：写能力在能力级即被拒绝。
func TestAuthorizerAuditorBillingWritesDenied(t *testing.T) {
	a := newFakeAuthorizer()
	for _, id := range []string{
		"platform.billing.price.set", "platform.billing.account.topup", "platform.billing.account.adjust",
		"platform.billing.account.set_budget", "platform.billing.usage.export",
	} {
		ok, err := a.CanInvoke(context.Background(), &contract.Principal{UserID: uAuditor}, id)
		if err != nil || ok {
			t.Errorf("审计员不能调用 %s: ok=%v err=%v", id, ok, err)
		}
	}
	for _, id := range []string{
		"platform.billing.account.list", "platform.billing.account.get", "platform.billing.usage.query", "platform.billing.usage.summary",
	} {
		ok, err := a.CanInvoke(context.Background(), &contract.Principal{UserID: uAuditor}, id)
		if err != nil || !ok {
			t.Errorf("审计员应能调用 %s: ok=%v err=%v", id, ok, err)
		}
	}
}
