package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestOAuthClientRegisteredLifecycle(t *testing.T) {
	rv := &testRevoker{}
	e := newTestEnv(t, func(d *Deps) { d.Revoker = rv })
	name := uniq("报表助手")
	c := e.mustInvoke(t, e.admin, "platform.oauth.client.create", map[string]any{
		"kind": "registered", "name": name, "redirectUris": []string{"https://agent.example.com/cb", "http://127.0.0.1:33418/cb"}})
	id := c["id"].(string)
	if c["kind"] != "registered" || c["status"] != "active" || c["tokenEndpointAuthMethod"] != "none" || c["clientSecret"] != nil {
		t.Fatalf("公共客户端: %v", c)
	}
	// 机密的登记客户端：密钥只在创建时返回一次，库中只存 SHA-256
	cc := e.mustInvoke(t, e.admin, "platform.oauth.client.create", map[string]any{
		"kind": "registered", "name": uniq("机密"), "redirectUris": []string{"https://x.example.com/cb"}, "confidential": true})
	secret, _ := cc["clientSecret"].(string)
	if len(secret) < 32 || cc["tokenEndpointAuthMethod"] != "client_secret_basic" {
		t.Fatalf("机密客户端: %v", cc)
	}
	sum := sha256.Sum256([]byte(secret))
	if n := e.count(t, `SELECT count(*) FROM platform.oauth_client WHERE id = $1 AND secret_hash = $2`, cc["id"], hex.EncodeToString(sum[:])); n != 1 {
		t.Fatal("应保存密钥的 SHA-256")
	}
	if g := e.mustInvoke(t, e.admin, "platform.oauth.client.get", map[string]any{"id": cc["id"]}); g["clientSecret"] != nil {
		t.Fatal("get 不返回密钥")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.oauth.client.create' AND result_summary::text LIKE '%' || $1 || '%'`, secret); n != 0 {
		t.Fatal("审计中不得出现密钥")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.idempotency WHERE result::text LIKE '%' || $1 || '%'`, secret); n != 0 {
		t.Fatal("幂等行中不得出现密钥")
	}

	list := e.mustInvoke(t, e.admin, "platform.oauth.client.list", map[string]any{"kind": "registered"})
	found := false
	for _, it := range list["items"].([]any) {
		m := it.(map[string]any)
		found = found || m["id"] == id
		if m["kind"] != "registered" {
			t.Fatalf("按 kind 过滤: %v", m)
		}
	}
	if !found {
		t.Fatal("list 应包含新客户端")
	}
	// 重定向地址必须是 https 或本机回调
	_, err := e.invoke(t, e.admin, "platform.oauth.client.create", map[string]any{"kind": "registered", "name": "x", "redirectUris": []string{"http://evil.example.com/cb"}})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.oauth.client.create", map[string]any{"kind": "registered", "name": "x"})
	wantCode(t, err, contract.CodeValidationFailed)

	r := e.mustInvoke(t, e.admin, "platform.oauth.client.revoke", map[string]any{"id": id})
	if r["status"] != "revoked" || !rv.has("client:"+id) {
		t.Fatalf("revoke: %v %v", r, rv.calls)
	}
	fp := uniq("first-party")
	e.exec(t, `INSERT INTO platform.oauth_client (id, kind, name, status, created_at) VALUES ($1, 'first_party', '控制台', 'active', now())`, fp)
	_, err = e.invoke(t, e.admin, "platform.oauth.client.revoke", map[string]any{"id": fp})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, "platform.oauth.client.get", map[string]any{"id": "no-such-client"})
	wantCode(t, err, contract.CodeNotFound)
}

func TestOAuthServiceClient(t *testing.T) {
	e := newTestEnv(t)
	name := uniq("ERP 同步")
	c := e.mustInvoke(t, e.admin, "platform.oauth.client.create", map[string]any{"kind": "service", "name": name})
	if c["clientSecret"] == nil || c["serviceUserId"] == nil || c["tokenEndpointAuthMethod"] != "client_secret_basic" {
		t.Fatalf("服务客户端: %v", c)
	}
	su := uuid.MustParse(c["serviceUserId"].(string))
	if n := e.count(t, `SELECT count(*) FROM platform.users WHERE id = $1 AND is_service AND status = 'active' AND display_name = $2 AND password_hash IS NULL`, su, name); n != 1 {
		t.Fatal("应创建对应的服务用户")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.oauth_client WHERE id = $1 AND service_user_id = $2 AND kind = 'service'`, c["id"], su); n != 1 {
		t.Fatal("客户端应绑定服务用户")
	}
	// 登记 JWKS（private_key_jwt）时不生成密钥
	jwks := map[string]any{"keys": []any{map[string]any{"kty": "EC", "crv": "P-256", "x": "f83OJ3D2xF1Bg8vub9tLe1gHMzV76e8Tus9uPHvRVEU", "y": "x_FEzRu9m36HLN_tue659LNpXW6pCyStikYjKIWI5a0", "kid": "k1"}}}
	k := e.mustInvoke(t, e.admin, "platform.oauth.client.create", map[string]any{"kind": "service", "name": uniq("jwt"), "jwks": jwks})
	if k["clientSecret"] != nil || k["tokenEndpointAuthMethod"] != "private_key_jwt" {
		t.Fatalf("private_key_jwt: %v", k)
	}
	_, err := e.invoke(t, e.admin, "platform.oauth.client.create", map[string]any{"kind": "service", "name": "x", "redirectUris": []string{"https://a.example.com/cb"}})
	wantCode(t, err, contract.CodeValidationFailed)

	// 吊销服务客户端时同一事务停用其服务用户，审计中注明
	e.exec(t, `INSERT INTO platform.web_session (id_hash, user_id, auth_time, auth_methods, created_at, last_seen, expires_at)
VALUES ($1, $2, now(), '{pwd}', now(), now(), now() + interval '1 hour')`, uniq("sess"), su)
	r := e.mustInvoke(t, e.admin, "platform.oauth.client.revoke", map[string]any{"id": c["id"]})
	if r["status"] != "revoked" || r["serviceUserDisabled"] != su.String() {
		t.Fatalf("revoke: %v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.users WHERE id = $1 AND status = 'disabled'`, su); n != 1 {
		t.Fatal("服务用户应停用")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.oauth.client.revoke' AND result_summary->>'serviceUserDisabled' = $1`, su.String()); n != 1 {
		t.Fatal("审计应注明停用的服务用户")
	}
}

func TestOAuthClientPolicy(t *testing.T) {
	e := newTestEnv(t)
	client := uniq("policy-client")
	e.exec(t, `INSERT INTO platform.oauth_client (id, kind, name, status, created_at) VALUES ($1, 'registered', 'p', 'active', now())`, client)
	up := e.mustInvoke(t, e.admin, "platform.oauth.client.policy.update", map[string]any{"clientId": client, "policy": map[string]any{"apps": []string{"crm"}, "maxStage": "readonly"}})
	if up["clientId"] != client {
		t.Fatalf("update: %v", up)
	}
	got := e.mustInvoke(t, e.admin, "platform.oauth.client.policy.get", map[string]any{"clientId": client})
	pol := got["policies"].(map[string]any)[client].(map[string]any)
	if pol["maxStage"] != "readonly" {
		t.Fatalf("get: %v", got)
	}
	all := e.mustInvoke(t, e.admin, "platform.oauth.client.policy.get", nil)
	if _, ok := all["policies"].(map[string]any)[client]; !ok {
		t.Fatal("不带 clientId 时返回全部")
	}
	// 与 settings 中的 mcp.client_policy 一致
	s := e.mustInvoke(t, e.admin, "platform.settings.get", map[string]any{"keys": []string{SettingClientPolicy}})
	if _, ok := s["settings"].(map[string]any)[SettingClientPolicy].(map[string]any)[client]; !ok {
		t.Fatalf("应写入 mcp.client_policy: %v", s)
	}
	_, err := e.invoke(t, e.admin, "platform.oauth.client.policy.update", map[string]any{"clientId": client, "policy": map[string]any{"maxStage": "bogus"}})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, "platform.oauth.client.policy.update", map[string]any{"clientId": "no-such", "policy": map[string]any{"maxStage": "off"}})
	wantCode(t, err, contract.CodeValidationFailed)
	// policy 为 null 表示删除该客户端的策略
	e.mustInvoke(t, e.admin, "platform.oauth.client.policy.update", map[string]any{"clientId": client, "policy": nil})
	if got := e.mustInvoke(t, e.admin, "platform.oauth.client.policy.get", map[string]any{"clientId": client}); len(got["policies"].(map[string]any)) != 0 {
		t.Fatalf("删除后: %v", got)
	}
}
