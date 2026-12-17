package platform

import (
	"encoding/json"
	"testing"
)

// 第 9.1.1 节：IdP 配置字段一律 camelCase；platform 与 auth 共用 OIDCConfig / LDAPConfig。
func TestNormalizeIdPConfigCamelCase(t *testing.T) {
	ok := map[string]struct{ kind, cfg string }{
		"oidc 发现": {IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","linkEmail":true,"existingUsersOnly":true}`},
		"oidc 手工端点": {IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","endpoints":{"authorizationEndpoint":"https://idp.example.com/a",` +
			`"tokenEndpoint":"https://idp.example.com/t","jwksUri":"https://idp.example.com/k","userinfoEndpoint":"https://idp.example.com/u",` +
			`"idTokenSigningAlgValuesSupported":["ES256"]},"claims":{"subject":"unionid","username":"nick","email":"mail","emailVerified":"mv","name":"n"},` +
			`"useUserInfo":true,"tokenAuthMethod":"client_secret_post"}`},
		"ldaps": {IdPKindLDAP, `{"url":"ldaps://ldap.example.com","baseDn":"dc=example,dc=com","linkUsername":true}`},
		"ldap+tls": {IdPKindLDAP, `{"url":"ldap://ldap.example.com","startTls":true,"bindDn":"cn=x","baseDn":"dc=x","userFilter":"(sAMAccountName={username})",` +
			`"attributes":{"subject":"objectGUID","username":"sAMAccountName","email":"mail","name":"cn"},"emailVerified":true}`},
		"ldap 明文显式允许": {IdPKindLDAP, `{"url":"ldap://ldap.example.com","allowInsecure":true,"baseDn":"dc=x"}`},
	}
	for name, c := range ok {
		out, err := normalizeIdPConfig(c.kind, json.RawMessage(c.cfg))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if c.kind == IdPKindLDAP {
			var l LDAPConfig
			_ = json.Unmarshal(out, &l)
			if l.UserFilter == "" && name == "ldaps" {
				t.Errorf("%s: 未补 userFilter 默认值", name)
			}
		}
	}
	bad := map[string]struct{ kind, cfg string }{
		"snake_case":      {IdPKindOIDC, `{"issuer":"https://idp.example.com","client_id":"c"}`},
		"非 https issuer":  {IdPKindOIDC, `{"issuer":"http://idp.example.com","clientId":"c"}`},
		"缺 clientId":      {IdPKindOIDC, `{"issuer":"https://idp.example.com"}`},
		"scopes 无 openid": {IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","scopes":["profile"]}`},
		"认证方式":            {IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","tokenAuthMethod":"private_key_jwt"}`},
		"端点非 https":       {IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","endpoints":{"authorizationEndpoint":"https://a","tokenEndpoint":"http://t","jwksUri":"https://k"}}`},
		"ldap 明文":         {IdPKindLDAP, `{"url":"ldap://ldap.example.com","baseDn":"dc=x"}`},
		"ldap 缺 baseDn":   {IdPKindLDAP, `{"url":"ldaps://ldap.example.com"}`},
		"userFilter 无占位符": {IdPKindLDAP, `{"url":"ldaps://ldap.example.com","baseDn":"dc=x","userFilter":"(uid=*)"}`},
		"旧字段":             {IdPKindLDAP, `{"url":"ldaps://ldap.example.com","baseDn":"dc=x","usernameAttribute":"uid"}`},
	}
	for name, c := range bad {
		if _, err := normalizeIdPConfig(c.kind, json.RawMessage(c.cfg)); err == nil {
			t.Errorf("%s 应拒绝", name)
		}
	}
}

// LDAP 默认过滤器必须含 {username}，否则 auth 无法使用 platform 保存的配置。
func TestLDAPDefaultsUsable(t *testing.T) {
	out, err := normalizeIdPConfig(IdPKindLDAP, json.RawMessage(`{"url":"ldaps://ldap.example.com","baseDn":"dc=x"}`))
	if err != nil {
		t.Fatal(err)
	}
	var c LDAPConfig
	if err := json.Unmarshal(out, &c); err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("规范化后的配置应能通过 Validate: %v", err)
	}
	if c.SubjectAttr() != "entryUUID" || c.UsernameAttr() != "uid" || c.EmailAttr() != "mail" || c.NameAttr() != "displayName" {
		t.Fatalf("属性默认值: %+v", c)
	}
}
