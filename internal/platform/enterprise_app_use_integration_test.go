package platform

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func appUses(t *testing.T, v map[string]any) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, u := range v["uses"].([]any) {
		m := u.(map[string]any)
		out[m["key"].(string)] = m["state"].(string)
	}
	return out
}

// withoutOtherLogins 让测试里"还剩哪些登录方式"可控：暂时去掉所有本地密码、停用其他 OIDC / LDAP 身份源，结束后恢复。
func withoutOtherLogins(t *testing.T, e *testEnv) {
	t.Helper()
	type pw struct{ id, hash string }
	var parked []pw
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, password_hash FROM platform.users WHERE password_hash IS NOT NULL`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p pw
			if err := rows.Scan(&p.id, &p.hash); err != nil {
				return err
			}
			parked = append(parked, p)
		}
		return rows.Err()
	})
	e.exec(t, `UPDATE platform.users SET password_hash = NULL WHERE password_hash IS NOT NULL`)
	e.exec(t, `UPDATE platform.idp SET kind = kind || '_parked_r8' WHERE kind IN ('oidc','ldap') AND enabled`)
	t.Cleanup(func() {
		for _, p := range parked {
			e.exec(t, `UPDATE platform.users SET password_hash = $2 WHERE id = $1::uuid`, p.id, p.hash)
		}
		e.exec(t, `UPDATE platform.idp SET kind = replace(kind, '_parked_r8', '') WHERE kind LIKE '%_parked_r8'`)
	})
}

func TestEnterpriseAppSetUse(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	set := func(kind, use string, on bool) (map[string]any, error) {
		res, err := e.invoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": kind, "use": use, "on": on})
		if err != nil {
			return nil, err
		}
		return res.Value.(map[string]any), nil
	}
	idpRow := func(kind string) (enabled bool, cfg IMConfig, sync OrgSyncConfig) {
		var c, s []byte
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT enabled, config, coalesce(sync, '{}') FROM platform.idp WHERE kind = $1`, kind).Scan(&enabled, &c, &s)
		})
		require.NoError(t, json.Unmarshal(c, &cfg))
		require.NoError(t, json.Unmarshal(s, &sync))
		return
	}

	// 没有凭据时不能开启登录（凭据必填）
	_, err := set("feishu", "login", true)
	require.Error(t, err)
	assert.Equal(t, contract.CodeValidationFailed, kbErrCode(err))
	assert.Contains(t, contract.AsError(err).Message, "应用凭据")
	// 公众号没有登录用途（输入模式只允许三种 IM）
	_, err = set("wechat_mp", "login", true)
	assert.Equal(t, contract.CodeInvalidInput, kbErrCode(err))

	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "appId": "cli_demo", "secret": "s3cret"})
	en, _, _ := idpRow("feishu")
	assert.False(t, en, "保存凭据不开启登录")

	// 开启扫码登录：身份源启用、扫码打开；通讯录、通知仍关闭
	v, err := set("feishu", "login", true)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"login": "on", "directory": "off", "notify": "off", "connector": "off", "bot": "na"}, appUses(t, v))
	en, cfg, _ := idpRow("feishu")
	assert.True(t, en)
	assert.True(t, cfg.QR())

	// 开启通讯录同步
	v, err = set("feishu", "directory", true)
	require.NoError(t, err)
	assert.Equal(t, "on", appUses(t, v)["directory"])
	_, _, sync := idpRow("feishu")
	assert.Equal(t, SyncProviderFeishu, sync.Provider)
	assert.True(t, sync.Enabled)

	// 关闭登录：其他登录方式还在（本地密码），可以关闭；通讯录继续，身份源保持启用但登录页不再列出
	v, err = set("feishu", "login", false)
	require.NoError(t, err)
	assert.Equal(t, "off", appUses(t, v)["login"])
	assert.Equal(t, "on", appUses(t, v)["directory"])
	en, cfg, _ = idpRow("feishu")
	assert.True(t, en)
	assert.False(t, cfg.QR())
	assert.False(t, cfg.InApp())

	// 关闭通讯录：三项都关，身份源停用
	_, err = set("feishu", "directory", false)
	require.NoError(t, err)
	en, _, _ = idpRow("feishu")
	assert.False(t, en)

	// 钉钉开启通知缺 AgentId：业务话术提示去填
	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "dingtalk", "appId": "dingk", "secret": "ds"})
	_, err = set("dingtalk", "notify", true)
	require.Error(t, err)
	assert.Contains(t, contract.AsError(err).Message, "AgentId")
}

// ADR-423：关闭最后一个可用的登录方式时阻止（卡片开关与身份源修改、删除同一条规则）。
func TestLastLoginMethodGuard(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "appId": "cli_demo", "secret": "s3cret"})
	_, err := e.invoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": "feishu", "use": "login", "on": true})
	require.NoError(t, err)
	withoutOtherLogins(t, e)

	_, err = e.invoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": "feishu", "use": "login", "on": false})
	require.Error(t, err)
	assert.Equal(t, contract.CodeConflict, kbErrCode(err))
	assert.Contains(t, contract.AsError(err).Message, "最后一个")

	var id string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text FROM platform.idp WHERE kind = 'feishu'`).Scan(&id)
	})
	_, err = e.invoke(t, e.admin, "platform.idp.update", map[string]any{"id": id, "enabled": false})
	assert.Equal(t, contract.CodeConflict, kbErrCode(err), "身份源页停用同样受保护")
	_, err = e.invoke(t, e.admin, "platform.idp.update", map[string]any{"id": id, "config": map[string]any{"clientId": "cli_demo", "qrLogin": false, "inAppLogin": false}})
	assert.Equal(t, contract.CodeConflict, kbErrCode(err), "改配置关闭登录同样受保护")
	_, err = e.invoke(t, e.admin, "platform.idp.delete", map[string]any{"id": id})
	assert.Equal(t, contract.CodeConflict, kbErrCode(err), "删除同样受保护")

	// 有了另一种登录方式后可以关闭
	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "dingtalk", "appId": "dingk", "secret": "ds"})
	_, err = e.invoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": "dingtalk", "use": "login", "on": true})
	require.NoError(t, err)
	_, err = e.invoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": "feishu", "use": "login", "on": false})
	require.NoError(t, err)
}

// 账号密码也是一种可开关的登录方式（ADR-423）：关闭前要有其他登录方式；关闭后它不再算作"还剩的登录方式"。
func TestPasswordLoginSwitch(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	get := func() map[string]any {
		return e.mustInvoke(t, e.admin, "platform.login.password.get", map[string]any{})
	}
	// 共用数据库：其他用例（如能力示例）可能写过这个设置，先清掉
	e.exec(t, `DELETE FROM platform.setting WHERE key = $1`, SettingPasswordLogin)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.setting WHERE key = $1`, SettingPasswordLogin) })
	assert.Equal(t, true, get()["on"], "未设置时默认开启")
	assert.Greater(t, get()["accounts"], float64(0), "有密码的账号数")

	// 没有其他登录方式：不能关闭账号密码
	e.exec(t, `UPDATE platform.idp SET kind = kind || '_parked_r8' WHERE kind IN ('oidc','ldap') AND enabled`)
	t.Cleanup(func() {
		e.exec(t, `UPDATE platform.idp SET kind = replace(kind, '_parked_r8', '') WHERE kind LIKE '%_parked_r8'`)
	})
	// 页面据此直接说明 "不能关闭"，不先问 "确定关闭吗"（r8 复走查）
	assert.Equal(t, false, get()["canTurnOff"], "没有其他登录方式时不能关闭")
	_, err := e.invoke(t, e.admin, "platform.login.password.set", map[string]any{"on": false})
	require.Error(t, err)
	assert.Equal(t, contract.CodeConflict, kbErrCode(err))
	assert.Contains(t, contract.AsError(err).Message, "账号密码")

	// 开启飞书扫码登录后可以关闭账号密码
	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "appId": "cli_demo", "secret": "s3cret"})
	e.mustInvoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": "feishu", "use": "login", "on": true})
	assert.Equal(t, true, get()["canTurnOff"], "有其他登录方式时可以关闭")
	assert.Greater(t, get()["adminAccounts"], float64(0), "有本地密码的平台管理员数")

	// 保留管理员登录（ADR-551）：没有设了本地密码的平台管理员时不能关闭，否则外部登录失效后管理员也进不来
	type pw struct {
		id   uuid.UUID
		hash string
	}
	var saved []pw
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT u.id, u.password_hash FROM platform.users u
WHERE u.password_hash IS NOT NULL AND u.id IN (SELECT subject_id FROM platform.role_binding WHERE role = 'platform_admin' AND subject_type = 'user')`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x pw
			if err := rows.Scan(&x.id, &x.hash); err != nil {
				return err
			}
			saved = append(saved, x)
		}
		return rows.Err()
	})
	restore := func() {
		for _, x := range saved {
			e.exec(t, `UPDATE platform.users SET password_hash = $2 WHERE id = $1`, x.id, x.hash)
		}
	}
	t.Cleanup(restore)
	for _, x := range saved {
		e.exec(t, `UPDATE platform.users SET password_hash = NULL WHERE id = $1`, x.id)
	}
	assert.Equal(t, float64(0), get()["adminAccounts"])
	assert.Equal(t, false, get()["canTurnOff"], "没有带本地密码的平台管理员时不能关闭")
	_, err = e.invoke(t, e.admin, "platform.login.password.set", map[string]any{"on": false})
	assert.Equal(t, contract.CodeConflict, kbErrCode(err))
	assert.Contains(t, contract.AsError(err).Message, "平台管理员")
	restore()

	v := e.mustInvoke(t, e.admin, "platform.login.password.set", map[string]any{"on": false})
	assert.Equal(t, false, v["on"])
	assert.Equal(t, false, get()["on"])
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		on, err := PasswordLoginOn(ctx, tx)
		assert.False(t, on)
		return err
	})

	// 账号密码已关：飞书成了最后一个登录方式，即使还有带密码的账号也不能关
	_, err = e.invoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": "feishu", "use": "login", "on": false})
	assert.Equal(t, contract.CodeConflict, kbErrCode(err))

	// 重新开启账号密码后，飞书可以关
	e.mustInvoke(t, e.admin, "platform.login.password.set", map[string]any{"on": true})
	_, err = e.invoke(t, e.admin, "platform.enterprise_app.set_use", map[string]any{"kind": "feishu", "use": "login", "on": false})
	require.NoError(t, err)

	// 账号密码开关只能经专用能力修改
	_, err = e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingPasswordLogin, "value": false})
	require.Error(t, err)
}
