package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// seedExamples 按 examples.go 中的固定 ID 准备契约测试数据。
func (e *testEnv) seedExamples(t *testing.T) {
	t.Helper()
	// 示例依赖固定 ID：共享部署中重复运行（-count>1）时复用已建的应用，并把示例数据重置为初始状态（upsert）
	for _, k := range []string{"crm", "oa"} {
		e.ensureNamedApp(t, k) // 其他测试可能只插入了 platform.app 行：按角色是否存在判断
	}
	// 上次运行中示例新建、导入、删除过的应用与用户：恢复到示例执行前（key、用户名不可复用）
	e.exec(t, `DELETE FROM platform.app WHERE key IN ('hr', 'hr2', 'crmcopy', 'crmcopy2')`)
	e.exec(t, `UPDATE platform.app SET status = 'active' WHERE key IN ('crm', 'oa')`)
	e.exec(t, `UPDATE platform.users SET username = username || '-' || id::text, email = NULL WHERE username = 'lisi'`)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, s := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO platform.users (id, username, display_name, email, status, created_at, updated_at) VALUES
 ($1, 'exadmin', '平台管理员', 'admin@example.com', 'active', now(), now()),
 ($2, 'zhangsan', '张三', 'zhangsan@example.com', 'active', now(), now()),
 ($3, 'wangwu', '王五', 'wangwu@example.com', 'active', now(), now()),
 ($4, 'zhaoliu', '赵六', 'zhaoliu@example.com', 'active', now(), now())
 ON CONFLICT (id) DO UPDATE SET username = EXCLUDED.username, display_name = EXCLUDED.display_name, email = EXCLUDED.email, status = EXCLUDED.status`, []any{exAdminUser, exUserZhang, exUserWang, exUserZhao}},
			{`INSERT INTO platform.department (id, name, parent_id, status, sort) VALUES
 ($1, '销售部', NULL, 'active', 1), ($2, '华东销售部', $1, 'active', 1),
 ($3, '研发部', NULL, 'active', 2), ($4, '培训部', NULL, 'active', 3)
 ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, parent_id = EXCLUDED.parent_id, status = EXCLUDED.status, sort = EXCLUDED.sort`, []any{exDeptSales, exDeptEast, exDeptRD, exDeptTrain}},
			{`INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth) VALUES
 ($1, $1, 0), ($2, $2, 0), ($3, $3, 0), ($4, $4, 0), ($1, $2, 1) ON CONFLICT DO NOTHING`, []any{exDeptSales, exDeptEast, exDeptRD, exDeptTrain}},
			{`INSERT INTO platform.user_department (user_id, dept_id, is_primary, title) VALUES ($1, $2, true, '销售'), ($3, $2, true, '销售总监') ON CONFLICT DO NOTHING`,
				[]any{exUserZhang, exDeptSales, exUserWang}},
			{`INSERT INTO platform.groups (id, name) VALUES ($1, '数字化项目组'), ($2, '临时组') ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name`,
				[]any{exGroupProj, exGroupTemp}},
			{`INSERT INTO platform.group_member (group_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, []any{exGroupProj, exUserZhang}},
			{`INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES
 ('platform_admin', 'user', $1), ('auditor', 'user', $2) ON CONFLICT DO NOTHING`, []any{exAdminUser, exUserWang}},
			{`WITH u AS (UPDATE platform.notification SET read_at = NULL WHERE id = $1 RETURNING 1)
INSERT INTO platform.notification (id, user_id, app_key, kind, title, created_at)
SELECT $1, $2, 'crm', 'approval', '待审批', now() WHERE NOT EXISTS (SELECT 1 FROM u)`, // 通知按月分区，不能 ON CONFLICT (id)（ADR-530）
				[]any{exNotifUnread, exAdminUser}},
			{`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at) VALUES
 ($1, 'cimd', '报表助手', '{https://agent.example.com/cb}', 'active', now()),
 ($2, 'registered', '报表 Agent', '{https://reporting.example.com/cb}', 'active', now())
 ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, redirect_uris = EXCLUDED.redirect_uris, status = EXCLUDED.status`, []any{exConsentClient, exClientAgent}},
			{`INSERT INTO platform.oauth_consent (user_id, client_id, resource, scopes, granted_at) VALUES ($1, $2, $3, '{app:crm:read}', now())
 ON CONFLICT (user_id, client_id, resource) DO UPDATE SET scopes = EXCLUDED.scopes, revoked_at = NULL`,
				[]any{exAdminUser, exConsentClient, exConsentResource}},
			{`INSERT INTO platform.idp (id, kind, name, config, enabled, sync) VALUES
 ($1, 'oidc', '企业微信', '{"issuer":"https://open.work.weixin.qq.com","clientId":"ww1234567890abcdef"}', true, '{"provider":"wecom","enabled":true,"schedule":"0 2 * * *"}'),
 ($2, 'ldap', '公司 AD', '{"url":"ldaps://ad.example.com","baseDn":"ou=staff,dc=example,dc=com"}', true, NULL),
 ($3, 'ldap', '旧 AD', '{"url":"ldaps://old.example.com","baseDn":"dc=old"}', false, NULL)
 ON CONFLICT (id) DO UPDATE SET kind = EXCLUDED.kind, name = EXCLUDED.name, config = EXCLUDED.config, enabled = EXCLUDED.enabled, sync = EXCLUDED.sync`, []any{exIdPOIDC, exIdPLDAP, exIdPOld}},
			{`INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, created_by, created_at, finished_at) VALUES
 ($1, 'default', 'data.export', 'crm', '{}', now(), 'running', $4, now(), NULL),
 ($2, 'default', 'data.export', 'crm', '{}', now(), 'failed', $4, now(), now()),
 ($3, 'import', 'data.import', 'crm', '{}', now(), 'queued', $4, now(), NULL)
 ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status, finished_at = EXCLUDED.finished_at`, []any{exJobID, exJobFailed, exJobQueued, exAdminUser}},
			// 外部待办示例（ADR-092）
			{`INSERT INTO platform.todo (id, user_id, source, system, env, ref_id, title, url, status, created_at, updated_at)
 VALUES ($1, $2, 'external', 'erp', 'prod', 'PO-EXAMPLE', '采购订单待确认', 'https://erp.example.com/po/1', 'open', now(), now())
 ON CONFLICT (id, user_id) DO UPDATE SET status = 'open', done_at = NULL`, []any{exTodoExt, exAdminUser}}, // 待办按 user_id 哈希分区（ADR-531）
			// 访问令牌示例（ADR-080）：服务账号与一个未吊销的个人令牌
			{`INSERT INTO platform.users (id, username, display_name, status, is_service, created_at, updated_at) VALUES ($1, $2, 'ERP 同步', 'active', true, now(), now())
 ON CONFLICT (id) DO UPDATE SET status = 'active'`, []any{exSvcUser, exSvcClient}},
			{`INSERT INTO platform.oauth_client (id, kind, name, service_user_id, status, created_at) VALUES ($1, 'service', 'ERP 同步', $2, 'active', now())
 ON CONFLICT (id) DO UPDATE SET status = 'active'`, []any{exSvcClient, exSvcUser}},
			{`INSERT INTO platform.api_token (id, kind, user_id, name, token_hash, display_prefix, scopes, expires_at, created_by, created_at)
 VALUES ($1, 'personal', $2, '报表脚本', 'h', 'zkp_EXAMPLE0', '{platform:read}', now() + interval '30 days', $2, now())
 ON CONFLICT (id) DO UPDATE SET revoked_at = NULL, revoked_by = NULL`, []any{exAPIToken, exAdminUser}},
		} {
			if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
				return err
			}
		}
		return nil
	})
	e.execApp(t, "crm", `DELETE FROM app_crm_sys.role_binding WHERE role_id = 'rol_finance' AND subject_id = $1`, uuid.MustParse(exUserZhang))
	e.bindAppRole(t, "crm", "rol_finance", "user", uuid.MustParse(exUserZhang), false)
	e.exec(t, `DELETE FROM platform.pending_confirmation WHERE id = ANY($1::uuid[])`, []string{exConfGet, exConfView, exConfDecide, exConfReject})
	for _, id := range []string{exConfGet, exConfView, exConfDecide, exConfReject} {
		c := newConfirmation(uuid.MustParse(exAdminUser), contract.ClientWebConsole, "crm.opportunity.delete", `{"id":"r1"}`)
		c.ID = uuid.MustParse(id)
		if err := e.svc.CreateConfirmation(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	e.seedLifecycleExamples(t)     // 交接与委托示例（handover_integration_test.go）
	e.seedOrgExamples(t)           // 岗位示例（positions_integration_test.go）
	e.seedCompanyExamples(t)       // 公司示例（orgadmin_integration_test.go）
	e.seedBillingExamples(t)       // 计费示例账户（billing_examples_test.go）
	e.seedMCPGrantExamples(t)      // MCP 按人授权示例（mcp_grant_integration_test.go）
	e.seedSkillExamples(t)         // Skill 示例（skill_integration_test.go）
	e.seedSkillMineExamples(t)     // 我的技能示例（skill_mine_integration_test.go）
	e.seedAgentTaskExamples(t)     // Agent 任务卡示例（agent_task_examples_test.go）
	e.seedRuntimeExamples(t)       // 用户运行时示例（runtime_examples_test.go）
	e.seedToolSkillExamples(t)     // 工具技能示例（tool_skill_test.go）
	e.seedAssistantFileExamples(t) // 个人助理工作区文件示例（agent_files_integration_test.go）
	e.seedRoutineExamples(t)       // 定时任务示例（agent_routine_integration_test.go）
	e.seedAgentMemoryExamples(t)   // 助理记忆示例（agent_memory_integration_test.go）
	e.seedAutoRuleExamples(t)      // "总是允许" 规则示例（agent_auto_rule_integration_test.go）
	e.seedAIModelExamples(t)       // 多模型示例（ai_model_integration_test.go）
	e.seedKBExamples(t)            // 知识库示例（kb_integration_test.go）
	e.seedBatchConfirmExamples(t)  // 批量确认 "重试失败的" 示例（confirm_batch_examples_test.go）
	e.seedBotExamples(t)           // 企业机器人示例（bot_integration_test.go，须在知识库示例之后）
	e.seedConnectorExamples(t)     // 连接器示例（connector_examples_test.go）
}

type fakeLifecycleOK struct{}

func (fakeLifecycleOK) job() (uuid.UUID, error) { return uuid.MustParse(exJobID), nil }
func (f fakeLifecycleOK) EnqueueProvision(context.Context, pgx.Tx, AppRecord, ProvisionRequest, uuid.UUID) (uuid.UUID, error) {
	return f.job()
}
func (f fakeLifecycleOK) EnqueueDelete(context.Context, pgx.Tx, AppRecord, bool, uuid.UUID) (uuid.UUID, error) {
	return f.job()
}
func (f fakeLifecycleOK) EnqueueExport(context.Context, pgx.Tx, AppRecord, uuid.UUID) (uuid.UUID, error) {
	return f.job()
}
func (f fakeLifecycleOK) EnqueueImport(context.Context, pgx.Tx, AppRecord, ImportSource, uuid.UUID) (uuid.UUID, error) {
	return f.job()
}

// ImportDraft 是升级导入（ADR-097）的假实现。
func (fakeLifecycleOK) ImportDraft(context.Context, AppRecord, ImportSource, uuid.UUID, bool) (any, error) {
	return map[string]any{"draft": map[string]any{"contentHash": "h1", "valid": true, "diagnostics": []any{}},
		"plan": map[string]any{"risk": "low", "summary": "新增 1 个字段", "text": "新增字段", "executable": true}, "trashDays": 30}, nil
}

// TestContractAllSpecs 对全部平台能力做契约测试：静态检查 + 在 PG 19 上执行每个示例并校验输出。
func TestContractAllSpecs(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"id": "r1"}}}
	e := newTestEnv(t, func(d *Deps) {
		d.Confirmed = inv
		d.Catalog = fakeCatalog{"crm.opportunity.delete": {Title: "删除商机", App: "crm", Input: json.RawMessage(`{"type":"object"}`)}}
		d.Apps = &fakeAppInfo{roles: map[string]string{"crm/finance": "rol_finance"}}
		d.Lifecycle = fakeLifecycleOK{}
		d.Handover = newFakeHandover()
		d.Templates = fakeTemplates{sampleTemplates()}
		d.HashPassword = func(p string) (string, error) { return "fast$" + p, nil }
		d.EncryptSecret = func(_, p string) (string, error) { return "v1:k:n:" + p, nil }
		d.DecryptSecret = func(c string) (string, error) { return strings.TrimPrefix(c, "v1:k:n:"), nil } // 企业应用与连接器示例（connector_examples_test.go）
		d.Consent = &fakeConsentBackend{owner: map[string]uuid.UUID{exConsentReq: uuid.MustParse(exAdminUser),
			exConsentReq2: uuid.MustParse(exAdminUser)}, decided: map[string]bool{}, keep: true}
		d.Version = "1.0.0"
		d.AssistantTest = func(_ context.Context, p AssistantProbe) (AssistantProbeResult, error) {
			return AssistantProbeResult{Model: "qwen-max", Reply: "pong", LatencyMs: 5}, nil
		}
		d.WebAuthn = &fakeWebAuthn{creds: map[uuid.UUID][]WebAuthnCredential{
			uuid.MustParse(exAdminUser): {{ID: []byte{1, 2, 3}, Name: "YubiKey", CreatedAt: time.Now()}}}} // 示例 id "AQID"
		d.Browser = newFakeBrowserBridge()
		d.Wechat = &fakeWechat{}                                         // 微信 ClawBot 示例（agent_wechat_integration_test.go）
		d.RoleAdmin = &fakeRoleAdmin{roles: sqlAppRoles{d.DB}, db: d.DB} // perm_integration_test.go
	})
	e.resetIdPSync(t) // 同一提供方只能有一个 IdP 启用同步（第 9.4.2 节）
	t.Cleanup(func() { e.resetIdPSync(t) })
	e.seedExamples(t)
	e.seedBrowserDeviceExample(t, uuid.MustParse(exAdminUser))
	p := &contract.Principal{UserID: uuid.MustParse(exAdminUser), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI,
		Scopes: []string{"platform:admin"}, AuthTime: time.Now(), SessionHash: "contract-test-session"}
	specs := e.svc.Specs()
	var core []string
	for _, s := range specs {
		t.Run(s.ID, func(t *testing.T) { checkExamples(t, s, p) })
		if s.Tier == contract.TierCore {
			core = append(core, s.ID)
		}
	}
	for _, id := range []string{"platform.user.me", "platform.org.search", "platform.notification.list", "platform.app.list", "platform.confirmation.get"} {
		if !slices.Contains(core, id) {
			t.Errorf("%s 应为 core 层", id)
		}
	}
	if len(inv.calls) != 1 {
		t.Errorf("decide 示例应执行一次，实际 %d", len(inv.calls))
	}
}
