package auth

import "testing"

// 认证器 App、通行密钥对话框里看到的是产品显示名（ADR-047），不是产品代号。
func TestBrandDisplayName(t *testing.T) {
	if totpIssuer != "ZeoKeel" {
		t.Fatalf("TOTP issuer = %q，应为产品显示名 ZeoKeel", totpIssuer)
	}
	if rpDisplayName != "ZeoKeel" {
		t.Fatalf("WebAuthn 依赖方显示名 = %q，应为产品显示名 ZeoKeel", rpDisplayName)
	}
}
