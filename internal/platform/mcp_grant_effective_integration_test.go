package platform

import (
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 有效权限预览（platform.mcp.grant.effective）：三层 stage 合并、命中来源、tool_filter 合并、权限与边界。
func TestMCPGrantEffectivePreview(t *testing.T) {
	app := "effcrm"
	info := &fakeAppInfo{stage: map[string]string{app: StageWriteConfirm}, decide: map[string]contract.ConfirmPolicy{}}
	e := newTestEnv(t, func(d *Deps) { d.Apps = info })
	e.isolateSettings(t, SettingClientPolicy)
	e.createNamedApp(t, app)
	user := e.seedUser(t, uniq("eff_u"))
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingClientPolicy,
		"value": map[string]any{"agent-x": map[string]any{"maxStage": StageReadonly, "apps": []string{app}}}})

	// 1) 无匹配 grant：授权不收紧（grantStage=write），effective = min(应用 write_confirm, 客户端 readonly) = readonly，matches 为空。
	out := e.mustInvoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": app, "clientId": "agent-x"})
	if out["appStage"] != StageWriteConfirm || out["appStatus"] != "active" || out["clientStage"] != StageReadonly || out["clientPolicyApplied"] != true || out["grantStage"] != StageWrite || out["effectiveStage"] != StageReadonly || out["hiddenMatches"] != float64(0) {
		t.Fatalf("无授权预览 = %v", out)
	}
	if ms := out["matches"].([]any); len(ms) != 0 {
		t.Fatalf("无授权 matches = %v", ms)
	}
	if out["allow"] != nil || len(out["deny"].([]any)) != 0 {
		t.Fatalf("无授权 allow/deny = %v/%v", out["allow"], out["deny"])
	}

	// 2) 用户授权 write + deny 工具；客户端只读、应用 write_confirm → 生效 readonly，matches 展示来源。
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": user.String(), "app": app, "maxStage": StageWrite,
		"toolFilter": map[string]any{"deny": []string{"crm.opportunity.delete"}},
	})
	out = e.mustInvoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": app, "clientId": "agent-x"})
	if out["appStage"] != StageWriteConfirm || out["appStatus"] != "active" || out["clientStage"] != StageReadonly || out["clientPolicyApplied"] != true || out["grantStage"] != StageWrite || out["effectiveStage"] != StageReadonly {
		t.Fatalf("三层合并预览 = %v", out)
	}
	// 未给 clientId：不计客户端策略（effectiveStage 为上限），clientPolicyApplied=false。
	noClient := e.mustInvoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": app})
	if noClient["clientStage"] != nil || noClient["clientPolicyApplied"] != false || noClient["effectiveStage"] != StageWriteConfirm {
		t.Fatalf("未给 clientId 预览 = %v", noClient)
	}
	if out["allow"] != nil || len(out["deny"].([]any)) != 1 || out["deny"].([]any)[0] != "crm.opportunity.delete" {
		t.Fatalf("filter 预览 = %v/%v", out["allow"], out["deny"])
	}
	ms := out["matches"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["subjectId"] != user.String() || ms[0].(map[string]any)["maxStage"] != StageWrite {
		t.Fatalf("matches = %v", ms)
	}

	// 3) 不存在的用户/应用：validation_failed(not_found)；非法 app 名 validation_failed。
	if _, err := e.invoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": uuid.NewString(), "app": app}); err == nil {
		t.Fatal("不存在的用户应报错")
	}
	if _, err := e.invoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": "nosuchapp"}); err == nil {
		t.Fatal("不存在的应用应报错")
	}
	if _, err := e.invoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": "Bad App"}); err == nil {
		t.Fatal("非法 app 应报错")
	}

	// 4) ext 目标：只受 ext 授权约束，appStage/clientStage 为 null；org_admin 仅可预览范围内用户的 ext 授权。
	e.exec(t, `INSERT INTO platform.fed_server (id, prefix, kind, title, url, auth, status, created_by, created_at, updated_at)
VALUES ($1, 'effext', 'mcp', 'EffExt', 'https://effext.example.com/mcp', '{}'::jsonb, 'active', $2, now(), now())`, uuid.New(), e.admin.UserID)
	t.Cleanup(func() {
		e.exec(t, `DELETE FROM platform.mcp_grant WHERE app = 'ext:effext'`)
		e.exec(t, `DELETE FROM platform.fed_server WHERE prefix = 'effext'`)
	})
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": user.String(), "app": "ext:effext", "maxStage": StageWrite,
	})
	out = e.mustInvoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": "ext:effext", "clientId": "agent-x"})
	if out["appStage"] != nil || out["appStatus"] != nil || out["clientStage"] != nil || out["clientPolicyApplied"] != false || out["grantStage"] != StageWrite || out["effectiveStage"] != StageWrite || out["hiddenMatches"] != float64(0) {
		t.Fatalf("ext 预览 = %v", out)
	}
	// 全局授权（app 省略）在 fed_server 创建之后创建 → 覆盖 ext 目标；org_admin 看不到全局授权但生效值必须计入。
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": user.String(), "maxStage": StageReadonly,
	})
	all := e.mustInvoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": "ext:effext"})
	if all["effectiveStage"] != StageReadonly || len(all["matches"].([]any)) != 2 || all["hiddenMatches"] != float64(0) {
		t.Fatalf("平台管理员应看到全局+ext 两条匹配: %v", all)
	}
	// org_admin：范围内用户 ext 可预览；matches 只展示可见的 ext 授权，全局授权计入 hiddenMatches；
	// 应用目标越权。
	dept := e.seedDept(t, uniq("eff-dept"), nil)
	orgA := e.seedUser(t, uniq("eff-org"))
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{"role": "org_admin", "subjectType": "user", "subjectId": orgA.String(), "scopeDepartmentId": dept.String()})
	e.mustInvoke(t, e.admin, "platform.user.update", map[string]any{"id": user.String(), "departments": []map[string]any{{"id": dept.String()}}})
	pOrg := principal(orgA)
	orgView := e.mustInvoke(t, pOrg, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": "ext:effext"})
	if orgView["effectiveStage"] != StageReadonly || orgView["grantStage"] != StageReadonly || len(orgView["matches"].([]any)) != 1 || orgView["hiddenMatches"] != float64(1) {
		t.Fatalf("org_admin 预览（全局隐藏） = %v", orgView)
	}
	if m := orgView["matches"].([]any)[0].(map[string]any); m["app"] != "ext:effext" {
		t.Fatalf("org_admin matches 只应含 ext 授权: %v", orgView["matches"])
	}
	if _, err := e.invoke(t, pOrg, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": app}); err == nil {
		t.Fatal("org_admin 预览应用授权应 forbidden")
	}
	// 普通用户不能调用（RequirementFor）。直接 handler 由 grantAdminScope 拒绝。
	if _, err := e.invoke(t, principal(user), "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": app}); err == nil {
		t.Fatal("普通用户调用有效预览应被拒绝")
	}

	// 5) 应用 stage 未加载/未配置时按运行时默认 readonly：即使精确 grant 为 write，effective=readonly。
	// 用户此前的全局 readonly 授权同样覆盖这个新建应用（ADR-198：全局授权是收紧规则，不按创建时间截止）。
	noStageApp := "nostageapp"
	e.createNamedApp(t, noStageApp)
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": user.String(), "app": noStageApp, "maxStage": StageWrite,
	})
	ns := e.mustInvoke(t, e.admin, "platform.mcp.grant.effective", map[string]any{"userId": user.String(), "app": noStageApp})
	if ns["appStage"] != StageReadonly || ns["grantStage"] != StageReadonly || ns["effectiveStage"] != StageReadonly || len(ns["matches"].([]any)) != 2 {
		t.Fatalf("未加载 stage 的预览 = %v（应按 readonly 默认）", ns)
	}
}
