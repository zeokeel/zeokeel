package auth

import (
	"encoding/json"
	"testing"
)

func TestValidateIdPConfig(t *testing.T) {
	ok := map[string]string{
		"oidc 发现":   `{"issuer":"https://idp.example.com","clientId":"c"}`,
		"oidc 手工端点": `{"issuer":"https://idp.example.com","clientId":"c","endpoints":{"authorizationEndpoint":"https://idp.example.com/a","tokenEndpoint":"https://idp.example.com/t","jwksUri":"https://idp.example.com/k"},"tokenAuthMethod":"client_secret_post"}`,
		"ldaps":     `{"url":"ldaps://ldap.example.com","baseDn":"dc=example,dc=com"}`,
		"ldap+tls":  `{"url":"ldap://ldap.example.com","startTls":true,"baseDn":"dc=x","userFilter":"(sAMAccountName={username})"}`,
	}
	for name, cfg := range ok {
		kind := IdPKindOIDC
		if name[:4] == "ldap" {
			kind = IdPKindLDAP
		}
		if err := ValidateIdPConfig(kind, json.RawMessage(cfg)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := []struct{ kind, cfg string }{
		{IdPKindOIDC, `{"issuer":"http://idp.example.com","clientId":"c"}`},
		{IdPKindOIDC, `{"issuer":"https://idp.example.com"}`},
		{IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","scopes":["profile"]}`},
		{IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","tokenAuthMethod":"private_key_jwt"}`},
		{IdPKindOIDC, `{"issuer":"https://idp.example.com","clientId":"c","endpoints":{"authorizationEndpoint":"https://a","tokenEndpoint":"http://t","jwksUri":"https://k"}}`},
		{IdPKindOIDC, `not json`},
		{IdPKindLDAP, `{"url":"ldap://ldap.example.com","baseDn":"dc=x"}`},
		{IdPKindLDAP, `{"url":"https://ldap.example.com","baseDn":"dc=x"}`},
		{IdPKindLDAP, `{"url":"ldaps://ldap.example.com"}`},
		{IdPKindLDAP, `{"url":"ldaps://ldap.example.com","baseDn":"dc=x","userFilter":"(uid=*)"}`},
		{"saml", `{}`},
	}
	for _, c := range bad {
		if err := ValidateIdPConfig(c.kind, json.RawMessage(c.cfg)); err == nil {
			t.Errorf("%s %s 应拒绝", c.kind, c.cfg)
		}
	}
}

func TestLDAPFilters(t *testing.T) {
	cfg := LDAPConfig{}
	if got := userFilter(cfg, "a*)(uid=x"); got != `(&(objectClass=person)(uid=a\2a\29\28uid=x))` {
		t.Fatalf("用户名必须转义: %s", got)
	}
	if got, _ := subjectFilter(cfg, "abc"); got != "(entryUUID=abc)" {
		t.Fatal(got)
	}
	ad := LDAPConfig{Attributes: LDAPAttributes{Subject: "objectGUID"}}
	if got, err := subjectFilter(ad, "0a1b"); err != nil || got != `(objectGUID=\0a\1b)` {
		t.Fatalf("二进制标识按字节转义: %s %v", got, err)
	}
	if _, err := subjectFilter(ad, "zz"); err == nil {
		t.Fatal("非十六进制应报错")
	}
}

func TestTOTPDataFormat(t *testing.T) {
	if d := parseTOTPData([]byte("JBSWY3DPEHPK3PXP")); d.Secret != "JBSWY3DPEHPK3PXP" || len(d.Recovery) != 0 {
		t.Fatalf("早期格式: %+v", d)
	}
	if d := parseTOTPData([]byte(`{"v":1,"secret":"S","recovery":["h"]}`)); d.Secret != "S" || len(d.Recovery) != 1 {
		t.Fatalf("JSON 格式: %+v", d)
	}
	plain, hashes, err := newRecoveryCodes()
	if err != nil || len(plain) != RecoveryCodeCount || len(hashes) != RecoveryCodeCount {
		t.Fatal(err)
	}
	if hashRecovery(plain[0]) != hashes[0] || hashRecovery(" "+toUpper(plain[0])) != hashes[0] {
		t.Fatal("恢复码比较忽略大小写、空格与连字符")
	}
}

func toUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	return string(b)
}

func TestTOTPDefaultDataKey(t *testing.T) {
	// 规格第 4.4 节：TOTP 种子用 dek_platform_secrets 加密（与 platform.EncryptSecret 一致）。
	if DefaultTOTPKeyID != "dek_platform_secrets" {
		t.Fatalf("默认 DEK 应为 dek_platform_secrets，实际 %s", DefaultTOTPKeyID)
	}
}
