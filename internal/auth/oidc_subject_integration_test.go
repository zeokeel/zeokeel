package auth

import (
	"fmt"
	"testing"
)

// claims.subject（第 9.4.1 节）：外部身份取指定声明（钉钉为 unionid），与组织同步写入的 user_identity.subject 一致。
func TestOIDCSubjectClaimMapping(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	idp := e.oidcIdP(f, map[string]any{"claims": map[string]any{"subject": "unionid"}})
	union := fmt.Sprintf("UN-%d", seq.Add(1))
	r := e.oidcLogin(f, idp, map[string]any{"sub": "openid-in-app", "unionid": union, "preferred_username": "u" + union[3:]})
	if r.cookie(CookieName) == nil {
		t.Fatalf("登录失败: %+v", r)
	}
	e.identityUser(idp, union) // user_identity.subject 应为 unionid（找不到时失败）
	// 缺少映射的声明：拒绝
	if r := e.oidcLogin(f, idp, map[string]any{"sub": "openid-2"}); loginError(r) != "oidc_failed" {
		t.Fatalf("缺少 subject 声明应拒绝: %+v", r)
	}
}
