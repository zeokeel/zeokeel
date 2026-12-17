package platform

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeSubjects struct {
	subjects map[uuid.UUID]Subject
	appAdmin map[uuid.UUID]bool // 任一应用负责人
	builtin  map[uuid.UUID]AppBuiltinRoles
	err      error
}

func (f *fakeSubjects) Subject(_ context.Context, id uuid.UUID) (Subject, error) {
	if f.err != nil {
		return Subject{}, f.err
	}
	return f.subjects[id], nil
}

func (f *fakeSubjects) AnyAppBuiltinRoles(_ context.Context, id uuid.UUID) (AppBuiltinRoles, error) {
	r := f.builtin[id]
	if f.appAdmin[id] {
		r.Owner = true
	}
	return r, nil
}

var (
	uAdmin    = uuid.MustParse("01930000-0000-7000-8000-00000000a001")
	uAuditor  = uuid.MustParse("01930000-0000-7000-8000-00000000a002")
	uUser     = uuid.MustParse("01930000-0000-7000-8000-00000000a003")
	uAppAdmin = uuid.MustParse("01930000-0000-7000-8000-00000000a004")
	uDisabled = uuid.MustParse("01930000-0000-7000-8000-00000000a005")
)

func newFakeAuthorizer() *Authorizer {
	return NewAuthorizer(&fakeSubjects{
		subjects: map[uuid.UUID]Subject{
			uAdmin:                {Active: true, PlatformRoles: []string{RolePlatformAdmin}},
			uAuditor:              {Active: true, PlatformRoles: []string{RoleAuditor}},
			uUser:                 {Active: true},
			uAppAdmin:             {Active: true},
			uDisabled:             {Active: false, PlatformRoles: []string{RolePlatformAdmin}},
			contract.SystemUserID: {Active: true, System: true},
		},
		appAdmin: map[uuid.UUID]bool{uAppAdmin: true},
	})
}

func TestRequirementFor(t *testing.T) {
	cases := map[string]Requirement{
		"platform.user.me":                       RequireLoggedIn,
		"platform.user.lookup":                   RequireLoggedIn,
		"platform.user.list":                     RequireAdminOrOrgAdmin, // ADR-096
		"platform.user.create":                   RequireAdminOrOrgAdmin, // ADR-096
		"platform.org.tree":                      RequireLoggedIn,
		"platform.org.search":                    RequireLoggedIn,
		"platform.department.move":               RequireAdminOrOrgAdmin, // ADR-096
		"platform.group.list":                    RequireAdminOrAppManagerOrOrgAdmin,
		"platform.group.get":                     RequireAdminOrAppManagerOrOrgAdmin,
		"platform.group.create":                  RequireAdminOrOrgAdmin, // ADR-096
		"platform.role.bind":                     RequireAdminOrOrgAdmin, // ADR-096
		"platform.app.list":                      RequireLoggedIn,
		"platform.app.get":                       RequireLoggedIn,
		"platform.app.delete":                    RequirePlatformAdmin,
		"platform.idp.create":                    RequirePlatformAdmin,
		"platform.oauth.client.policy.get":       RequirePlatformAdmin,
		"platform.consent.list":                  RequireLoggedIn,
		"platform.consent.decide":                RequireLoggedIn,
		"platform.settings.get":                  RequirePlatformAdmin,
		"platform.browser.policy.get":            RequireLoggedIn, // /me/browser 只读黑名单
		"platform.browser.policy.set":            RequirePlatformAdmin,
		"platform.browser.session.start":         RequireLoggedIn,
		"platform.browser.session.stop":          RequireLoggedIn,
		"platform.browser.activity":              RequireLoggedIn,
		"platform.browser.confirmation.list":     RequireLoggedIn,
		"platform.browser.confirmation.decide":   RequireLoggedIn,
		"platform.audit.query":                   RequireAdminOrAuditorOrOrgAdmin,
		"platform.notification.list":             RequireLoggedIn,
		"platform.notification.mark_read":        RequireLoggedIn,
		"platform.notification.send":             RequireAdminOrSystem,
		"platform.job.list":                      RequireLoggedIn,
		"platform.job.cancel":                    RequireLoggedIn,
		"platform.system.status":                 RequirePlatformAdmin,
		"platform.confirmation.get":              RequireLoggedIn,
		"platform.confirmation.view":             RequireLoggedIn,
		"platform.confirmation.decide":           RequireLoggedIn,
		"platform.ui.preferences.set":            RequireLoggedIn,
		"platform.auth.webauthn.register_begin":  RequireLoggedIn,
		"platform.catalog.invoke":                RequireLoggedIn,
		"platform.mcp.grant.list":                RequireAdminOrOrgAdmin,
		"platform.mcp.grant.set":                 RequireAdminOrOrgAdmin,
		"platform.mcp.grant.delete":              RequireAdminOrOrgAdmin,
		"platform.mcp.grant.effective":           RequireAdminOrOrgAdmin,
		"platform.skill.list":                    RequireLoggedIn,
		"platform.skill.get":                     RequireLoggedIn,
		"platform.skill.create":                  RequireAdminOrOrgAdmin,
		"platform.skill.grant":                   RequireAdminOrOrgAdmin,
		"platform.agent.task.list":               RequireLoggedIn,
		"platform.agent.task.get":                RequireLoggedIn,
		"platform.agent.task.cancel":             RequireLoggedIn,
		"platform.agent.task.resume":             RequireLoggedIn,
		"platform.agent.task.answer":             RequireLoggedIn,
		"platform.something.unlisted":            RequirePlatformAdmin, // 默认拒绝：仅 platform_admin
		"platform.user.me.extra":                 RequirePlatformAdmin,
		"platform.oauth.client.create":           RequirePlatformAdmin,
		"platform.auth.webauthn.delete":          RequireLoggedIn,
		"platform.ui.preferences.get":            RequireLoggedIn,
		"platform.ui.background.get":             RequireLoggedIn,      // ADR-437
		"platform.ui.background.set":             RequireLoggedIn,      // site 由 handler 要求 platform_admin
		"platform.ui.appearance.default.set":     RequirePlatformAdmin, // ADR-438
		"platform.consent.revoke":                RequireLoggedIn,
		"platform.job.retry":                     RequireLoggedIn,
		"platform.catalog.search":                RequireLoggedIn,
		"platform.department.archive":            RequireAdminOrOrgAdmin, // ADR-096
		"platform.group.remove_member":           RequireAdminOrOrgAdmin, // ADR-096
		"platform.user.revoke_sessions":          RequireAdminOrOrgAdmin, // ADR-096
		"platform.app.export":                    RequirePlatformAdmin,
		"platform.settings.update":               RequirePlatformAdmin,
		"platform.role.list":                     RequireAdminOrOrgAdmin, // ADR-096
		"platform.oauth.client.policy.update":    RequirePlatformAdmin,
		"platform.idp.sync":                      RequirePlatformAdmin,
		"platform.auth.webauthn.register_finish": RequireLoggedIn,
		// 联邦（第 8.11 节、第 10.14 节）
		"platform.ext.github.create_issue":   RequireLoggedInNotSystem,
		"platform.federation.connections":    RequireLoggedIn,
		"platform.federation.connect":        RequireLoggedIn,
		"platform.federation.connect_finish": RequireLoggedIn,
		"platform.federation.disconnect":     RequireLoggedIn,
		"platform.federation.set_api_key":    RequireLoggedIn,
		"platform.federation.service.create": RequirePlatformAdmin,
		"platform.federation.approve":        RequirePlatformAdmin,
		"platform.extension":                 RequirePlatformAdmin, // 不是 platform.ext. 前缀
	}
	for id, want := range cases {
		if got := RequirementFor(id); got != want {
			t.Errorf("RequirementFor(%s) = %v, want %v", id, got, want)
		}
	}
}

func TestAuthorizerCanInvoke(t *testing.T) {
	a := newFakeAuthorizer()
	type tc struct {
		user  uuid.UUID
		ch    contract.Channel
		id    string
		allow bool
	}
	ui := contract.ChannelUI
	cases := []tc{
		// 已登录用户
		{uUser, ui, "platform.user.me", true},
		{uUser, ui, "platform.app.list", true},
		{uUser, ui, "platform.notification.list", true},
		{uUser, ui, "platform.confirmation.decide", true},
		// 浏览器插件：policy.get 与确认中心对任何已登录用户开放；policy.set 仍仅平台管理员
		{uUser, ui, "platform.browser.policy.get", true},
		{uUser, ui, "platform.browser.policy.set", false},
		{uAdmin, ui, "platform.browser.policy.set", true},
		{uUser, ui, "platform.browser.session.start", true},
		{uUser, ui, "platform.browser.session.stop", true},
		{uUser, ui, "platform.browser.activity", true},
		{uUser, ui, "platform.browser.confirmation.list", true},
		{uUser, ui, "platform.browser.confirmation.decide", true},
		{uDisabled, ui, "platform.browser.confirmation.decide", false},
		{uDisabled, ui, "platform.user.me", false}, // 非 active 不算已登录
		{uDisabled, ui, "platform.user.list", false},
		// 仅 platform_admin
		{uAdmin, ui, "platform.user.list", true},
		{uAdmin, ui, "platform.user.create", true},
		{uUser, ui, "platform.user.list", false},
		{uUser, ui, "platform.user.create", false},
		{uAuditor, ui, "platform.user.create", false},
		{uAppAdmin, ui, "platform.department.create", false},
		{uUser, ui, "platform.settings.update", false},
		{uUser, ui, "platform.unknown.thing", false},
		{uAdmin, ui, "platform.unknown.thing", true},
		// 审计
		{uAuditor, ui, "platform.audit.query", true},
		{uAdmin, ui, "platform.audit.query", true},
		{uUser, ui, "platform.audit.query", false},
		// 用户组读取：platform_admin 或任一应用 admin
		{uAppAdmin, ui, "platform.group.list", true},
		{uAppAdmin, ui, "platform.group.get", true},
		{uAdmin, ui, "platform.group.list", true},
		{uUser, ui, "platform.group.list", false},
		{uAuditor, ui, "platform.group.get", false},
		// 发送通知：platform_admin 或 system
		{contract.SystemUserID, contract.ChannelWorkflow, "platform.notification.send", true},
		{uAdmin, ui, "platform.notification.send", true},
		{uUser, ui, "platform.notification.send", false},
		{uAppAdmin, ui, "platform.notification.send", false},
		// system 不是 platform_admin
		{contract.SystemUserID, contract.ChannelWorkflow, "platform.user.create", false},
	}
	for _, c := range cases {
		p := &contract.Principal{UserID: c.user, ClientID: contract.ClientWebConsole, Channel: c.ch}
		got, err := a.CanInvoke(context.Background(), p, c.id)
		if err != nil {
			t.Fatalf("CanInvoke(%s, %s): %v", c.user, c.id, err)
		}
		if got != c.allow {
			t.Errorf("CanInvoke(%s, %s) = %v, want %v", c.user, c.id, got, c.allow)
		}
	}
}

func TestAuthorizerRejectsNonPlatformAndNil(t *testing.T) {
	a := newFakeAuthorizer()
	if ok, err := a.CanInvoke(context.Background(), &contract.Principal{UserID: uAdmin}, "crm.opportunity.query"); err == nil || ok {
		t.Fatalf("应用能力应返回错误（应用能力由 authz 判定）: ok=%v err=%v", ok, err)
	}
	if ok, _ := a.CanInvoke(context.Background(), nil, "platform.user.me"); ok {
		t.Fatal("nil Principal 不应允许")
	}
}

func TestAuthorizerPropagatesError(t *testing.T) {
	a := NewAuthorizer(&fakeSubjects{err: errors.New("db down")})
	if _, err := a.CanInvoke(context.Background(), &contract.Principal{UserID: uUser}, "platform.user.me"); err == nil {
		t.Fatal("应返回错误")
	}
}

// platform.ext.*：已登录用户，system 除外（第 8.11 节、第 10.5 节第 ⑤ 步）。
func TestAuthorizerExtExcludesSystem(t *testing.T) {
	src := &fakeSubjects{subjects: map[uuid.UUID]Subject{
		contract.SystemUserID: {Active: true, System: true},
	}}
	a := NewAuthorizer(src)
	ok, err := a.CanInvoke(context.Background(), &contract.Principal{UserID: contract.SystemUserID}, "platform.ext.github.create_issue")
	if err != nil || ok {
		t.Fatalf("system 不能调用外部服务工具: %v %v", ok, err)
	}
	u := uuid.New()
	src.subjects[u] = Subject{Active: true}
	if ok, err := a.CanInvoke(context.Background(), &contract.Principal{UserID: u}, "platform.ext.github.create_issue"); err != nil || !ok {
		t.Fatalf("已登录用户可以调用: %v %v", ok, err)
	}
}
