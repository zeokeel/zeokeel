package platform

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// resetIdPSync 关闭全部 IdP 的组织同步（测试共用一个部署，同一提供方只能有一个 IdP 启用同步）。
func (e *testEnv) resetIdPSync(t *testing.T) {
	t.Helper()
	e.exec(t, `UPDATE platform.idp SET sync = jsonb_set(sync, '{enabled}', 'false') WHERE sync IS NOT NULL`)
}

// 第 9.4.2 节：同一提供方同时只能有一个 IdP 启用组织同步。
func TestIdPSyncProviderUnique(t *testing.T) {
	e := newTestEnv(t, encrypter)
	e.resetIdPSync(t)
	t.Cleanup(func() { e.resetIdPSync(t) })
	cfg := map[string]any{"issuer": "https://open.work.weixin.qq.com", "clientId": "ww1"}
	a := e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{"kind": "oidc", "name": uniq("企业微信 A"), "config": cfg,
		"sync": map[string]any{"provider": "wecom", "enabled": true, "corpId": "ww1"}})
	_, err := e.invoke(t, e.admin, "platform.idp.create", map[string]any{"kind": "oidc", "name": uniq("企业微信 B"), "config": cfg,
		"sync": map[string]any{"provider": "wecom", "enabled": true, "corpId": "ww2"}})
	wantCode(t, err, contract.CodeConflict)
	// 未启用同步的同提供方配置、其他提供方允许
	b := e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{"kind": "oidc", "name": uniq("企业微信 B"), "config": cfg,
		"sync": map[string]any{"provider": "wecom", "enabled": false}})
	e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{"kind": "oidc", "name": uniq("钉钉"), "config": cfg,
		"sync": map[string]any{"provider": "dingtalk", "enabled": true}})
	_, err = e.invoke(t, e.admin, "platform.idp.update", map[string]any{"id": b["id"], "sync": map[string]any{"provider": "wecom", "enabled": true}})
	wantCode(t, err, contract.CodeConflict)
	// 修改自己的同步配置不冲突；关闭 A 后 B 可以启用
	e.mustInvoke(t, e.admin, "platform.idp.update", map[string]any{"id": a["id"], "sync": map[string]any{"provider": "wecom", "enabled": true, "schedule": "0 3 * * *"}})
	e.mustInvoke(t, e.admin, "platform.idp.update", map[string]any{"id": a["id"], "sync": nil})
	e.mustInvoke(t, e.admin, "platform.idp.update", map[string]any{"id": b["id"], "sync": map[string]any{"provider": "wecom", "enabled": true}})
}
