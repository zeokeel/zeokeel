package platform

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 连接器框架端到端（第 23.5.1.1 节，ADR-381～385）：导入假连接器 → 管理员开放 → 员工看到卡片 → 授权 / 过期 / 断开等状态变化。

// fakeConnectorDriver 是测试用的假连接器驱动：设备码授权 + 把个人凭据注入为环境变量。
type fakeConnectorDriver struct {
	mu        sync.Mutex
	polls     int
	doneAfter int
	deny      bool
	canceled  []string
}

func (f *fakeConnectorDriver) Env(_ context.Context, in ConnectorEnvInput) ([]string, error) {
	env := []string{"DEMO_MODE=" + in.Mode}
	if in.Token != "" {
		env = append(env, "DEMO_TOKEN="+in.Token)
	}
	if in.App != nil {
		env = append(env, "DEMO_APP_ID="+in.App.AppID)
	}
	return env, nil
}

func (f *fakeConnectorDriver) StartAuth(_ context.Context, in ConnectorAuthInput) (*ConnectorAuthPrompt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls = 0
	return &ConnectorAuthPrompt{State: "st-" + in.UserID.String()[:8], Kind: "device", URL: "https://open.example.com/device?code=ABCD", UserCode: "ABCD",
		ExpiresAt: time.Now().Add(10 * time.Minute)}, nil
}

func (f *fakeConnectorDriver) PollAuth(_ context.Context, _ ConnectorAuthInput, state string) (*ConnectorAuthOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.deny {
		return &ConnectorAuthOutcome{Status: ConnectorAuthDenied}, nil
	}
	if f.polls <= f.doneAfter {
		return &ConnectorAuthOutcome{Status: ConnectorAuthPending}, nil
	}
	exp := time.Now().Add(7 * 24 * time.Hour)
	return &ConnectorAuthOutcome{Status: ConnectorAuthDone, Token: "tok-" + state, ExpiresAt: &exp}, nil
}

func (f *fakeConnectorDriver) CancelAuth(_ context.Context, _ ConnectorAuthInput, state string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = append(f.canceled, state)
	return nil
}

type fakeAppProber struct{ err error }

func (p fakeAppProber) ProbeEnterpriseApp(context.Context, EnterpriseAppSecret) error { return p.err }

type connFixture struct {
	e      *testEnv
	dir    string
	staff  uuid.UUID
	other  uuid.UUID
	deptID uuid.UUID
	drv    *fakeConnectorDriver
}

func newConnFixture(t *testing.T) *connFixture {
	t.Helper()
	e := newTestEnv(t, func(d *Deps) {
		d.EncryptSecret = func(_, p string) (string, error) { return "v1:k:n:" + p, nil }
		d.DecryptSecret = func(c string) (string, error) { return strings.TrimPrefix(c, "v1:k:n:"), nil }
	})
	f := &connFixture{e: e, dir: filepath.Join(t.TempDir(), "connectors"), staff: e.seedUser(t, uniq("connstaff")), other: e.seedUser(t, uniq("connother")),
		deptID: uuid.Must(uuid.NewV7()), drv: &fakeConnectorDriver{doneAfter: 1}}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, name, status, sort) VALUES ($1, $2, 'active', 1)`, f.deptID, uniq("市场部")); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth) VALUES ($1, $1, 0)`, f.deptID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, f.staff, f.deptID)
		return err
	})
	isolateConnectorTables(t, e)
	_, err := ImportConnectors(context.Background(), ConnectorImportOptions{Dir: f.dir, TarPath: writeConnectorTar(t, demoConnectorFiles("demo", "1.0.0"))})
	require.NoError(t, err)
	e.svc.SetConnectorsDir(f.dir)
	e.svc.RegisterConnectorDriver("demo", f.drv)
	e.svc.SetConnectorProbe(func(_ context.Context, host string) error {
		if host == "open.example.com" {
			return nil
		}
		return errors.New("dial tcp: no route")
	})
	return f
}

// isolateConnectorTables 让本组测试与共用测试库里其他测试互不影响：清空连接器与企业应用凭据表；
// 把其他测试建的企业微信 / 钉钉 / 飞书身份源暂时改名停放，结束后删除本测试新建的并恢复停放的。
func isolateConnectorTables(t *testing.T, e *testEnv) {
	t.Helper()
	clear := func() {
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			for _, tb := range []string{"connector_grant", "connector_option", "connector_account", "connector_session_off", "connector_call", "connector_package", "enterprise_app_credential"} {
				if _, err := tx.Exec(ctx, `DELETE FROM platform.`+tb); err != nil {
					return err
				}
			}
			return nil
		})
	}
	clear()
	e.exec(t, `UPDATE platform.idp SET kind = kind || '_parked_r7' WHERE kind IN ('wecom','dingtalk','feishu')`)
	t.Cleanup(func() {
		clear()
		e.exec(t, `DELETE FROM platform.idp WHERE kind IN ('wecom','dingtalk','feishu')`)
		e.exec(t, `UPDATE platform.idp SET kind = replace(kind, '_parked_r7', '') WHERE kind LIKE '%_parked_r7'`)
	})
}

func (f *connFixture) card(t *testing.T, user uuid.UUID) map[string]any {
	t.Helper()
	got := f.e.mustInvoke(t, principal(user), "platform.connector.mine", map[string]any{})
	items := got["items"].([]any)
	require.Len(t, items, 1)
	return items[0].(map[string]any)
}

func connReason(err error) string {
	if ce := contract.AsError(err); ce != nil && ce.Details != nil {
		r, _ := ce.Details["reason"].(string)
		return r
	}
	return ""
}

func TestConnectorFrameworkEndToEnd(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	ctx := context.Background()
	staff := principal(f.staff)

	// 1. 导入后默认对全员开放（ADR-493），但需要的企业应用没配：员工看到灰卡"管理员还没有开通"，沙箱不挂载。
	c := f.card(t, f.staff)
	assert.Equal(t, "not_enabled", c["status"])
	assert.Equal(t, "管理员还没有开通", c["statusText"])
	assert.Equal(t, "none", c["action"])
	assert.Equal(t, "演示连接器", c["title"])
	assert.Equal(t, []any{"查看日程", "改我的待办", "发消息"}, c["abilities"])
	assert.Contains(t, c["iconData"], "data:image/svg+xml;base64,")
	mounts, err := e.svc.connectorMounts(ctx, f.staff)
	require.NoError(t, err)
	assert.Empty(t, mounts)
	_, err = e.svc.ConnectorExec(ctx, f.staff, uuid.Nil, "demo")
	assert.Equal(t, ConnectorReasonNotEnabled, connReason(err))

	// 2. 管理员目录：已同步到 connector_package，需要的企业应用未配置。
	cat := e.mustInvoke(t, e.admin, "platform.connector.catalog", map[string]any{})
	assert.Equal(t, f.dir, cat["dir"])
	assert.Contains(t, cat["importCommand"], "zeokeel connector import")
	items := cat["items"].([]any)
	require.Len(t, items, 1)
	it := items[0].(map[string]any)
	assert.Equal(t, "MIT", it["license"])
	assert.Equal(t, map[string]any{"kind": "feishu", "title": "飞书", "configured": false}, it["enterpriseApp"])
	assert.Equal(t, []any{}, it["grants"])
	assert.Equal(t, map[string]any{"enabled": true, "allowPersonalAuth": false, "allowSessionRule": true}, it["options"])
	var pkgRows int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.connector_package WHERE name = 'demo' AND current`).Scan(&pkgRows)
	})
	assert.Equal(t, 1, pkgRows)

	// 3. 开放给市场部：企业应用没配，员工仍是"管理员还没有开通"。
	it = e.mustInvoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "demo", "grants": []any{map[string]any{"subjectType": "department", "subjectId": f.deptID}}})
	gs := it["grants"].([]any)
	require.Len(t, gs, 1)
	assert.NotEmpty(t, gs[0].(map[string]any)["label"])
	assert.Equal(t, "not_enabled", f.card(t, f.staff)["status"])

	// 4. 配置飞书企业应用（新建未启用的身份源，不开启登录）→ 市场部员工"可用"，其他人仍未开通。
	app := e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "appId": "cli_demo", "secret": "s3cret"})
	assert.Equal(t, true, app["configured"])
	uses := map[string]string{}
	for _, u := range app["uses"].([]any) {
		m := u.(map[string]any)
		uses[m["key"].(string)] = m["state"].(string)
	}
	assert.Equal(t, map[string]string{"login": "off", "directory": "off", "notify": "off", "connector": "on", "bot": "na"}, uses)
	c = f.card(t, f.staff)
	assert.Equal(t, "available", c["status"])
	assert.Equal(t, "可用", c["statusText"])
	assert.Equal(t, "org", c["mode"])
	assert.Equal(t, "通过公司演示连接器", c["modeText"])
	assert.Len(t, c["authOptions"], 1, "默认不允许个人授权（D5）")
	assert.Equal(t, "not_enabled", f.card(t, f.other)["status"])
	mounts, err = e.svc.connectorMounts(ctx, f.staff)
	require.NoError(t, err)
	require.Len(t, mounts, 1)
	assert.Equal(t, "/opt/zeokeel/connectors/demo", mounts[0].Target)
	assert.Equal(t, filepath.Join(f.dir, "demo", "1.0.0"), mounts[0].Source)
	ex, err := e.svc.ConnectorExec(ctx, f.staff, uuid.Nil, "demo")
	require.NoError(t, err)
	assert.Equal(t, "org", ex.Mode)
	assert.Contains(t, ex.Env, "DEMO_APP_ID=cli_demo")
	assert.Equal(t, "/opt/zeokeel/connectors/demo/bin/"+hostArch()+"/demo-cli", ex.Bin)
	assert.Len(t, ex.Commands, 2)

	// 5. 不允许个人授权时，员工发起个人授权被拒绝。
	_, err = e.invoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "demo", "mode": "personal"})
	assert.Equal(t, contract.CodeForbidden, kbErrCode(err))

	// 6. 允许个人授权 → 员工用设备码授权：pending → done → 已连接。
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "demo", "allowPersonalAuth": true})
	c = f.card(t, f.staff)
	assert.Len(t, c["authOptions"], 2)
	st := e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "demo", "mode": "personal"})
	assert.Equal(t, "pending", st["status"])
	assert.Equal(t, "device", st["kind"])
	assert.Equal(t, "https://open.example.com/device?code=ABCD", st["url"])
	state := st["state"].(string)
	p := e.mustInvoke(t, staff, "platform.connector.auth.poll", map[string]any{"name": "demo", "state": state})
	assert.Equal(t, "pending", p["status"])
	p = e.mustInvoke(t, staff, "platform.connector.auth.poll", map[string]any{"name": "demo", "state": state})
	assert.Equal(t, "done", p["status"])
	pc := p["card"].(map[string]any)
	assert.Equal(t, "available", pc["status"])
	assert.Equal(t, "已连接", pc["statusText"])
	assert.Equal(t, "personal", pc["mode"])
	var cipher string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT token_cipher FROM platform.connector_account WHERE user_id = $1 AND connector = 'demo'`, f.staff).Scan(&cipher)
	})
	assert.Equal(t, "v1:k:n:tok-"+state, cipher, "个人凭据加密保存")
	ex, err = e.svc.ConnectorExec(ctx, f.staff, uuid.Nil, "demo")
	require.NoError(t, err)
	assert.Contains(t, ex.Env, "DEMO_TOKEN=tok-"+state)

	// 7. 对方拒绝刷新 → 需要重新授权；助理调用得到"授权过期"。
	require.NoError(t, e.svc.ConnectorAccountEvent(ctx, f.staff, "demo", ConnectorEvent{Kind: ConnectorExpired}))
	c = f.card(t, f.staff)
	assert.Equal(t, "expired", c["status"])
	assert.Equal(t, "需要重新授权", c["statusText"])
	assert.Equal(t, "reauthorize", c["action"])
	_, err = e.svc.ConnectorExec(ctx, f.staff, uuid.Nil, "demo")
	assert.Equal(t, ConnectorReasonExpired, connReason(err))
	assert.Contains(t, contract.AsError(err).Message, "演示连接器授权已过期")
	assert.Equal(t, contract.CodeConflict, kbErrCode(e.svc.ConnectorAccountEvent(ctx, f.staff, "demo", ConnectorEvent{Kind: ConnectorRecovered})), "过期后不能直接恢复")

	// 8. 重新授权 → 调用出错 → 连接出错（带业务化原因）→ 调用成功恢复。
	require.NoError(t, e.svc.ConnectorAccountEvent(ctx, f.staff, "demo", ConnectorEvent{Kind: ConnectorAuthorized, Mode: "personal", Token: "tok2"}))
	require.NoError(t, e.svc.ConnectorAccountEvent(ctx, f.staff, "demo", ConnectorEvent{Kind: ConnectorFailed, Reason: "对方服务连不上"}))
	c = f.card(t, f.staff)
	assert.Equal(t, "error", c["status"])
	assert.Equal(t, "连接出错", c["statusText"])
	assert.Equal(t, "对方服务连不上", c["hint"])
	require.NoError(t, e.svc.ConnectorAccountEvent(ctx, f.staff, "demo", ConnectorEvent{Kind: ConnectorRecovered}))
	assert.Equal(t, "available", f.card(t, f.staff)["status"])

	// 9. 使用记录 → 详情"最近使用"、目录页使用情况。
	require.NoError(t, e.svc.RecordConnectorCall(ctx, ConnectorCall{UserID: f.staff, Connector: "demo", Kind: "read", Summary: "在演示连接器查看明天的日程", OK: true}))
	require.NoError(t, e.svc.RecordConnectorCall(ctx, ConnectorCall{UserID: f.staff, Connector: "demo", Kind: "outbound", Summary: "发消息给张三", OK: false}))
	d := e.mustInvoke(t, staff, "platform.connector.get", map[string]any{"name": "demo"})
	recent := d["recent"].([]any)
	require.Len(t, recent, 2)
	assert.Equal(t, "发消息给张三", recent[0].(map[string]any)["summary"])
	assert.Equal(t, map[string]any{"read": []any{"查看日程"}, "selfWrite": []any{"改我的待办"}, "outbound": []any{"发消息"}}, d["groups"])
	assert.Equal(t, "用你的演示连接器账号", d["method"])
	assert.Equal(t, []any{}, d["rules"])
	assert.Equal(t, "MIT", d["tech"].(map[string]any)["license"])
	assert.NotNil(t, d["lastUsedAt"])
	cat = e.mustInvoke(t, e.admin, "platform.connector.catalog", map[string]any{})
	assert.Equal(t, map[string]any{"connected": float64(1), "calls7d": float64(2), "outbound7d": float64(1)}, cat["items"].([]any)[0].(map[string]any)["usage"])

	// 10. 本次对话关掉 / 员工总开关。
	conv := uuid.Must(uuid.NewV7())
	e.mustInvoke(t, staff, "platform.connector.session.set", map[string]any{"conversationId": conv, "name": "demo", "enabled": false})
	mine := e.mustInvoke(t, staff, "platform.connector.mine", map[string]any{"conversationId": conv})
	assert.Equal(t, false, mine["items"].([]any)[0].(map[string]any)["sessionEnabled"])
	_, err = e.svc.ConnectorExec(ctx, f.staff, conv, "demo")
	assert.Contains(t, contract.AsError(err).Message, "关掉")
	_, err = e.svc.ConnectorExec(ctx, f.staff, uuid.Must(uuid.NewV7()), "demo")
	require.NoError(t, err, "只影响那一次对话")
	e.mustInvoke(t, staff, "platform.connector.session.set", map[string]any{"conversationId": conv, "name": "demo", "enabled": true})
	c = e.mustInvoke(t, staff, "platform.connector.set_enabled", map[string]any{"name": "demo", "enabled": false})
	assert.Equal(t, false, c["enabled"])
	_, err = e.svc.ConnectorExec(ctx, f.staff, uuid.Nil, "demo")
	assert.Equal(t, ConnectorReasonNotEnabled, connReason(err))
	e.mustInvoke(t, staff, "platform.connector.set_enabled", map[string]any{"name": "demo", "enabled": true})

	// 11. 断开：清除个人凭据，回到默认的公司凭据方式。
	c = e.mustInvoke(t, staff, "platform.connector.disconnect", map[string]any{"name": "demo"})
	assert.Equal(t, "available", c["status"])
	assert.Equal(t, "org", c["mode"])
	var n int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.connector_account WHERE user_id = $1 AND token_cipher IS NOT NULL`, f.staff).Scan(&n)
	})
	assert.Zero(t, n)

	// 12. 只允许个人授权时：未授权 → 未连接，调用得到"你还没有连接"。
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "demo", "allowPersonalAuth": false})
	assert.Equal(t, "org", f.card(t, f.staff)["mode"], "管理员关掉个人授权后回到公司凭据")

	// 13. 连通性检查。
	chk := e.mustInvoke(t, e.admin, "platform.connector.check", map[string]any{"name": "demo"})
	assert.Equal(t, true, chk["ok"])
}

func TestConnectorPersonalOnlyAndAuthCancel(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	ctx := context.Background()
	// 只支持个人授权、不需要企业应用的连接器
	files := demoConnectorFiles("solo", "2.0.0")
	files["solo/connector.yaml"] = strings.NewReplacer("  modes: [org, personal]\n  default: org\n", "  modes: [personal]\n", "enterprise_app: feishu\n", "").Replace(files["solo/connector.yaml"])
	_, err := ImportConnectors(ctx, ConnectorImportOptions{Dir: f.dir, TarPath: writeConnectorTar(t, files)})
	require.NoError(t, err)
	e.svc.RegisterConnectorDriver("solo", f.drv)
	e.mustInvoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "solo", "grants": []any{map[string]any{"subjectType": "all"}}})
	mine := e.mustInvoke(t, principal(f.other), "platform.connector.mine", map[string]any{})
	var solo map[string]any
	for _, it := range mine["items"].([]any) {
		if m := it.(map[string]any); m["name"] == "solo" {
			solo = m
		}
	}
	require.NotNil(t, solo)
	assert.Equal(t, "not_connected", solo["status"])
	assert.Equal(t, "未连接", solo["statusText"])
	assert.Equal(t, "authorize", solo["action"])
	assert.Contains(t, solo["hint"], "授权一次")
	assert.Equal(t, "solo", mine["items"].([]any)[0].(map[string]any)["name"], "开放的排在前面")
	_, err = e.svc.ConnectorExec(ctx, f.other, uuid.Nil, "solo")
	assert.Equal(t, ConnectorReasonNotConnected, connReason(err))

	st := e.mustInvoke(t, principal(f.other), "platform.connector.auth.start", map[string]any{"name": "solo"})
	e.mustInvoke(t, principal(f.other), "platform.connector.auth.cancel", map[string]any{"name": "solo", "state": st["state"]})
	assert.Equal(t, []string{st["state"].(string)}, f.drv.canceled)
	assert.Equal(t, "not_connected", e.mustInvoke(t, principal(f.other), "platform.connector.get", map[string]any{"name": "solo"})["status"], "取消不留半成品")

	f.drv.deny = true
	st = e.mustInvoke(t, principal(f.other), "platform.connector.auth.start", map[string]any{"name": "solo"})
	p := e.mustInvoke(t, principal(f.other), "platform.connector.auth.poll", map[string]any{"name": "solo", "state": st["state"]})
	assert.Equal(t, "denied", p["status"])
	assert.Contains(t, p["message"], "拒绝")

	// 没有驱动的连接器：授权给出业务化说明
	e.svc.RegisterConnectorDriver("solo", nil)
	_, err = e.invoke(t, principal(f.other), "platform.connector.auth.start", map[string]any{"name": "solo"})
	assert.Equal(t, contract.CodeUnavailable, kbErrCode(err))

	// 不存在的连接器
	_, err = e.invoke(t, principal(f.other), "platform.connector.get", map[string]any{"name": "nope"})
	assert.Equal(t, contract.CodeNotFound, kbErrCode(err))
	_, err = e.invoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "nope", "grants": []any{}})
	assert.Equal(t, contract.CodeNotFound, kbErrCode(err))
	_, err = e.invoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "solo", "grants": []any{map[string]any{"subjectType": "group", "subjectId": uuid.New()}}})
	assert.Equal(t, contract.CodeValidationFailed, kbErrCode(err))
	_, err = e.invoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "solo", "grants": []any{map[string]any{"subjectType": "department"}}})
	assert.Equal(t, contract.CodeValidationFailed, kbErrCode(err))
}

func TestEnterpriseApps(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	list := e.mustInvoke(t, e.admin, "platform.enterprise_app.list", map[string]any{})
	items := list["items"].([]any)
	require.Len(t, items, 4)
	kinds := []string{}
	for _, it := range items {
		m := it.(map[string]any)
		kinds = append(kinds, m["kind"].(string))
		assert.Equal(t, false, m["configured"])
	}
	assert.Equal(t, []string{"wecom", "dingtalk", "feishu", "wechat_mp"}, kinds)

	// 首次保存必须带 Secret；企业微信 agentId 必须是数字
	_, err := e.invoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "dingtalk", "appId": "ding123"})
	assert.Equal(t, contract.CodeValidationFailed, kbErrCode(err))
	_, err = e.invoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "wecom", "appId": "ww1", "secret": "s", "agentId": "abc"})
	assert.Equal(t, contract.CodeValidationFailed, kbErrCode(err))
	_, err = e.invoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "botId": "x", "botSecret": "y"})
	assert.Equal(t, contract.CodeValidationFailed, kbErrCode(err))

	// 企业微信：应用 + 智能机器人
	w := e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "wecom", "appId": "ww1", "secret": "app-s", "agentId": "1000002", "contactSecret": "c-s", "botId": "aibot1", "botSecret": "bot-s"})
	assert.Equal(t, true, w["configured"])
	assert.Equal(t, "ww1", w["appId"])
	assert.Equal(t, true, w["hasContactSecret"])
	assert.Equal(t, map[string]any{"botId": "aibot1", "hasSecret": true}, w["bot"])
	assert.NotContains(t, mustJSONText(t, w), "app-s", "不返回密钥")
	// 只改 agentId：Secret 保留
	w = e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "wecom", "agentId": "1000003"})
	assert.Equal(t, "1000003", w["agentId"])
	assert.Equal(t, true, w["hasSecret"])
	var enabled bool
	var secret string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT enabled, secret FROM platform.idp WHERE kind = 'wecom'`).Scan(&enabled, &secret)
	})
	assert.False(t, enabled, "企业应用页新建的身份源不开启登录")
	assert.Contains(t, secret, `"app":"app-s"`)
	assert.Contains(t, secret, `"contact":"c-s"`)

	// 检查连通性：未注入检查服务 / 成功 / 凭据被拒
	chk := e.mustInvoke(t, e.admin, "platform.enterprise_app.check", map[string]any{"kind": "wecom"})
	assert.Equal(t, false, chk["ok"])
	e.svc.SetEnterpriseAppProber(fakeAppProber{})
	chk = e.mustInvoke(t, e.admin, "platform.enterprise_app.check", map[string]any{"kind": "wecom"})
	ci := chk["items"].([]any)
	require.Len(t, ci, 2, "应用 + 智能机器人")
	assert.Equal(t, true, ci[0].(map[string]any)["ok"])
	assert.Equal(t, false, ci[1].(map[string]any)["ok"], "测试探测只放行 open.example.com")
	e.svc.SetEnterpriseAppProber(fakeAppProber{err: contract.Errorf(contract.CodeValidationFailed, "invalid credential")})
	chk = e.mustInvoke(t, e.admin, "platform.enterprise_app.check", map[string]any{"kind": "wecom"})
	assert.Contains(t, chk["items"].([]any)[0].(map[string]any)["message"], "拒绝了这组凭据")
	chk = e.mustInvoke(t, e.admin, "platform.enterprise_app.check", map[string]any{"kind": "dingtalk"})
	assert.Contains(t, chk["items"].([]any)[0].(map[string]any)["message"], "还没有填写")

	// 公众号
	mp := e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "wechat_mp", "appId": "wx123", "secret": "mp-s"})
	assert.Equal(t, true, mp["configured"])
	assert.Equal(t, "wx123", mp["appId"])
	chk = e.mustInvoke(t, e.admin, "platform.enterprise_app.check", map[string]any{"kind": "wechat_mp"})
	assert.Equal(t, "网络", chk["items"].([]any)[0].(map[string]any)["label"], "公众号只检查网络，不换取令牌")
	assert.Contains(t, chk["items"].([]any)[0].(map[string]any)["message"], "访问不到微信公众平台")
	mp = e.mustInvoke(t, e.admin, "platform.enterprise_app.clear", map[string]any{"kind": "wechat_mp"})
	assert.Equal(t, false, mp["configured"])
	w = e.mustInvoke(t, e.admin, "platform.enterprise_app.clear", map[string]any{"kind": "wecom", "item": "bot"})
	assert.Equal(t, map[string]any{"botId": "", "hasSecret": false}, w["bot"])
	assert.Equal(t, true, w["configured"], "清除机器人不影响应用凭据")
	_, err = e.invoke(t, e.admin, "platform.enterprise_app.clear", map[string]any{"kind": "feishu"})
	assert.Equal(t, contract.CodeValidationFailed, kbErrCode(err))

	// 已启用、开了同步和通知的身份源：用于登录 / 通讯录 / 通知都为"开"；机器人用途由 r7bot 注入
	e.exec(t, `UPDATE platform.idp SET enabled = true, sync = '{"provider":"wecom","enabled":true}', config = config || '{"messaging":true}' WHERE kind = 'wecom'`)
	e.svc.SetEnterpriseAppBotUsage(func(context.Context, pgx.Tx) (map[string]int, error) { return map[string]int{"wecom": 2}, nil })
	list = e.mustInvoke(t, e.admin, "platform.enterprise_app.list", map[string]any{})
	uses := map[string]string{}
	for _, u := range list["items"].([]any)[0].(map[string]any)["uses"].([]any) {
		m := u.(map[string]any)
		uses[m["key"].(string)] = m["state"].(string) + ":" + m["detail"].(string)
	}
	assert.Equal(t, "on:登录页显示企业微信扫码登录", uses["login"])
	assert.Equal(t, "on:按计划同步组织架构", uses["directory"])
	assert.Equal(t, "on:待办与通知推送到企业微信", uses["notify"])
	assert.Equal(t, "on:2 个机器人渠道", uses["bot"])
}

// ADR-385：沙箱执行只挂载开放给本人的连接器目录；凭据不进普通命令的环境变量。
func TestConnectorSandboxMounts(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	ctx := context.Background()
	eng := newRuntimeFakeEngine()
	e.svc.SetRuntimeEngine(eng)
	// ADR-403：只有连接器命令（connector_run / 授权登录，Connectors = true）的执行才挂载连接器目录，普通 bash 看不到连接器程序。
	runAs := func(user uuid.UUID, connectors bool) sandbox.ExecRequest {
		t.Helper()
		rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
		require.NoError(t, err)
		_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"true"}, Timeout: time.Second, Connectors: connectors})
		require.NoError(t, err)
		return eng.execs[len(eng.execs)-1]
	}
	run := func(user uuid.UUID) sandbox.ExecRequest { return runAs(user, true) }
	assert.Empty(t, run(f.staff).ReadOnlyMounts, "未开放时不挂载")
	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "appId": "cli_demo", "secret": "s3cret"})
	e.mustInvoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "demo", "grants": []any{map[string]any{"subjectType": "department", "subjectId": f.deptID}}})
	req := run(f.staff)
	assert.Equal(t, []sandbox.ReadOnlyMount{{Source: filepath.Join(f.dir, "demo", "1.0.0"), Target: "/opt/zeokeel/connectors/demo"}}, req.ReadOnlyMounts)
	for _, kv := range req.Env {
		assert.NotContains(t, kv, "DEMO_", "凭据只由 connector_run 注入")
	}
	assert.Empty(t, run(f.other).ReadOnlyMounts, "没有开放给他的连接器不可见")
	assert.Empty(t, runAs(f.staff, false).ReadOnlyMounts, "普通命令（bash）不挂载连接器目录")
}

// 连接器默认对全员开放（ADR-493）：没有开放范围 = 全员；管理员可以关闭，或限定部门 / 用户组。
func TestConnectorOpenByDefaultAndDisable(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	ctx := context.Background()
	files := demoConnectorFiles("solo", "2.0.0")
	files["solo/connector.yaml"] = strings.NewReplacer("  modes: [org, personal]\n  default: org\n", "  modes: [personal]\n", "enterprise_app: feishu\n", "").Replace(files["solo/connector.yaml"])
	_, err := ImportConnectors(ctx, ConnectorImportOptions{Dir: f.dir, TarPath: writeConnectorTar(t, files)})
	require.NoError(t, err)
	e.svc.RegisterConnectorDriver("solo", f.drv)
	soloOf := func(user uuid.UUID) map[string]any {
		return e.mustInvoke(t, principal(user), "platform.connector.get", map[string]any{"name": "solo"})
	}

	// 没设置过开放范围：任何员工都能自己授权
	assert.Equal(t, "not_connected", soloOf(f.other)["status"])
	assert.Equal(t, "not_connected", soloOf(f.staff)["status"])

	// 管理员关闭：员工看到"管理员已关闭"，不能授权、不能调用
	it := e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "solo", "enabled": false})
	assert.Equal(t, false, it["options"].(map[string]any)["enabled"])
	c := soloOf(f.other)
	assert.Equal(t, "not_enabled", c["status"])
	assert.Equal(t, "管理员已关闭", c["statusText"])
	_, err = e.invoke(t, principal(f.other), "platform.connector.auth.start", map[string]any{"name": "solo"})
	assert.Error(t, err)
	_, err = e.svc.ConnectorExec(ctx, f.other, uuid.Nil, "solo")
	assert.Equal(t, ConnectorReasonNotEnabled, connReason(err))

	// 重新打开并限定市场部：只有市场部员工可用
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "solo", "enabled": true})
	e.mustInvoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "solo", "grants": []any{map[string]any{"subjectType": "department", "subjectId": f.deptID}}})
	assert.Equal(t, "not_connected", soloOf(f.staff)["status"])
	c = soloOf(f.other)
	assert.Equal(t, "not_enabled", c["status"])
	assert.Equal(t, "没有开放给你", c["statusText"])

	// 清空开放范围 = 回到全员
	e.mustInvoke(t, e.admin, "platform.connector.grant.set", map[string]any{"name": "solo", "grants": []any{}})
	assert.Equal(t, "not_connected", soloOf(f.other)["status"])
}
