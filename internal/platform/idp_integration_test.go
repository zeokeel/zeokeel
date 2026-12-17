package platform

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func encrypter(d *Deps) {
	d.EncryptSecret = func(purpose, p string) (string, error) { return "v1:dek_" + purpose + ":n:" + p, nil }
}

func TestIdPLifecycle(t *testing.T) {
	e := newTestEnv(t, encrypter)
	e.resetIdPSync(t) // 同一提供方只能有一个 IdP 启用同步（第 9.4.2 节）
	name := uniq("企业微信")
	l := e.listen(t)
	created := e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{
		"kind": "oidc", "name": name, "enabled": true, "secret": "oidc-client-secret",
		"config": map[string]any{"issuer": "https://login.example.com", "clientId": "zeokeel", "linkEmail": true},
		"sync":   map[string]any{"provider": "wecom", "enabled": true, "corpId": "ww123"},
	})
	id := created["id"].(string)
	cfg := created["config"].(map[string]any)
	if created["hasSecret"] != true || created["kind"] != "oidc" || cfg["linkEmail"] != true || len(cfg["scopes"].([]any)) != 3 {
		t.Fatalf("create: %v", created)
	}
	if sc := created["sync"].(map[string]any); sc["schedule"] != "0 2 * * *" || sc["provider"] != "wecom" {
		t.Fatalf("同步配置默认每天 02:00: %v", sc)
	}
	if strings.Contains(mustJSONText(t, created), "oidc-client-secret") {
		t.Fatal("结果不得包含密钥")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.idp WHERE id = $1 AND secret = 'v1:dek_idp:n:oidc-client-secret'`, id); n != 1 {
		t.Fatal("密钥应以信封加密保存")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.idp.create' AND args::text LIKE '%oidc-client-secret%'`); n != 0 {
		t.Fatal("审计中不得出现密钥")
	}
	found := false
	for _, ev := range eventsOf(l.drain(t), store.EventCacheInvalidate) {
		found = found || (ev.Cache == "idp" && ev.Key == id)
	}
	if !found {
		t.Fatal("修改身份提供方应通知 cache_invalidate")
	}

	list := e.mustInvoke(t, e.admin, "platform.idp.list", nil)
	if len(list["items"].([]any)) == 0 {
		t.Fatal("list")
	}
	got := e.mustInvoke(t, e.admin, "platform.idp.get", map[string]any{"id": id})
	if got["name"] != name || got["linkedUsers"] != float64(0) {
		t.Fatalf("get: %v", got)
	}
	up := e.mustInvoke(t, e.admin, "platform.idp.update", map[string]any{"id": id, "enabled": false, "secret": nil, "sync": nil})
	if up["enabled"] != false || up["hasSecret"] != false || up["sync"] != nil {
		t.Fatalf("update: %v", up)
	}
	// 已有关联用户时不能删除（应先停用）
	u := e.seedUser(t, uniq("ou"))
	e.exec(t, `INSERT INTO platform.user_identity (idp_id, subject, user_id) VALUES ($1, 'sub-1', $2)`, id, u)
	_, err := e.invoke(t, e.admin, "platform.idp.delete", map[string]any{"id": id})
	wantCode(t, err, contract.CodeConflict)
	e.exec(t, `DELETE FROM platform.user_identity WHERE idp_id = $1`, id)
	e.mustInvoke(t, e.admin, "platform.idp.delete", map[string]any{"id": id})
	_, err = e.invoke(t, e.admin, "platform.idp.get", map[string]any{"id": id})
	wantCode(t, err, contract.CodeNotFound)
}

func TestIdPValidation(t *testing.T) {
	e := newTestEnv(t, encrypter)
	e.resetIdPSync(t) // 同一提供方只能有一个 IdP 启用同步（第 9.4.2 节）
	bad := []map[string]any{
		{"kind": "oidc", "name": "x", "config": map[string]any{"issuer": "http://insecure.example.com", "clientId": "a"}},
		{"kind": "oidc", "name": "x", "config": map[string]any{"issuer": "https://a.example.com"}},
		{"kind": "oidc", "name": "x", "config": map[string]any{"issuer": "https://a.example.com", "clientId": "a", "scopes": []string{"profile"}}},
		{"kind": "oidc", "name": "x", "config": map[string]any{"issuer": "https://a.example.com", "clientId": "a", "unknown": 1}},
		{"kind": "oidc", "name": "x", "config": map[string]any{"issuer": "https://a.example.com", "clientId": "a"}, "sync": map[string]any{"provider": "ldap", "enabled": true}},
		{"kind": "ldap", "name": "x", "config": map[string]any{"url": "https://ldap.example.com", "baseDn": "dc=example,dc=com"}},
		{"kind": "ldap", "name": "x", "config": map[string]any{"url": "ldaps://ldap.example.com"}},
		{"kind": "ldap", "name": "x", "config": map[string]any{"url": "ldaps://ldap.example.com", "baseDn": "dc=x"}, "sync": map[string]any{"provider": "ldap", "enabled": true, "schedule": "every day"}},
	}
	for i, in := range bad {
		_, err := e.invoke(t, e.admin, "platform.idp.create", in)
		if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed && ce.Code != contract.CodeInvalidInput {
			t.Errorf("#%d 应拒绝: %v", i, ce)
		}
	}
	ldap := e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{"kind": "ldap", "name": uniq("AD"), "secret": "bind-pw",
		"config": map[string]any{"url": "ldaps://ad.example.com", "bindDn": "cn=svc,dc=example,dc=com", "baseDn": "dc=example,dc=com"},
		"sync":   map[string]any{"provider": "ldap", "enabled": true, "schedule": "30 1 * * *"}})
	if c := ldap["config"].(map[string]any); c["userFilter"] != "(&(objectClass=person)(uid={username}))" {
		t.Fatalf("LDAP 默认值: %v", c)
	}
	// 修改配置时 kind 不变，按原 kind 校验
	_, err := e.invoke(t, e.admin, "platform.idp.update", map[string]any{"id": ldap["id"], "config": map[string]any{"issuer": "https://a.example.com", "clientId": "a"}})
	wantCode(t, err, contract.CodeValidationFailed)

	none := newTestEnv(t)
	_, err = none.invoke(t, none.admin, "platform.idp.create", map[string]any{"kind": "ldap", "name": "x", "secret": "pw",
		"config": map[string]any{"url": "ldaps://ad.example.com", "baseDn": "dc=example,dc=com"}})
	wantCode(t, err, contract.CodeUnavailable)
}

func TestIdPSyncEnqueuesJob(t *testing.T) {
	e := newTestEnv(t, encrypter)
	e.resetIdPSync(t) // 同一提供方只能有一个 IdP 启用同步（第 9.4.2 节）
	withSync := e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{"kind": "oidc", "name": uniq("钉钉"),
		"config": map[string]any{"issuer": "https://login.dingtalk.com", "clientId": "ding"},
		"sync":   map[string]any{"provider": "dingtalk", "enabled": true}})
	id := withSync["id"].(string)
	j1 := e.mustInvoke(t, e.admin, "platform.idp.sync", map[string]any{"id": id})
	if j1["status"] != "queued" {
		t.Fatalf("sync: %v", j1)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.job WHERE id = $1 AND kind = $2 AND queue = 'maintenance' AND unique_key = $3 AND payload->>'idpId' = $4`,
		j1["jobId"], JobKindIdPSync, "idp.sync:"+id, id); n != 1 {
		t.Fatal("应入队同步任务")
	}
	// 已有排队中的同步任务时返回同一任务
	if j2 := e.mustInvoke(t, e.admin, "platform.idp.sync", map[string]any{"id": id}); j2["jobId"] != j1["jobId"] {
		t.Fatalf("去重: %v %v", j1, j2)
	}
	noSync := e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{"kind": "oidc", "name": uniq("o"),
		"config": map[string]any{"issuer": "https://a.example.com", "clientId": "a"}})
	_, err := e.invoke(t, e.admin, "platform.idp.sync", map[string]any{"id": noSync["id"]})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, "platform.idp.sync", map[string]any{"id": uuid.NewString()})
	wantCode(t, err, contract.CodeNotFound)
}
