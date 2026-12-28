package auth

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 企业内部 CA 签发证书的 IdP（ADR-550）：平台默认不信任；在身份源配置 caCert 后可以登录。
// 连不上 IdP 时回到登录页并提示 idp_unavailable，不再输出 JSON。
func TestOIDCCustomCA(t *testing.T) {
	f := newFakeIdP(t, true)
	plain, err := outbound.New(outbound.Options{}) // 只信任系统根证书
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Outbound = plain })
	f.now = e.clock

	untrusted := e.oidcIdP(f, nil)
	r := e.do(http.MethodGet, "/auth/oidc/"+untrusted.String()+"/login?returnTo=%2F", nil)
	if got := loginError(r); got != "idp_unavailable" {
		t.Fatalf("不信任 IdP 证书时应回到登录页 error=idp_unavailable，得到 %s", got)
	}

	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw}))
	trusted := e.oidcIdP(f, map[string]any{"caCert": caPEM})
	res := e.oidcLogin(f, trusted, map[string]any{"sub": "sub-ca-1", "preferred_username": "causer1", "email": "ca1@example.com", "email_verified": true})
	if res.status != http.StatusFound {
		t.Fatalf("配置 caCert 后应登录成功: %+v", res)
	}
	if u, _ := url.Parse(res.header.Get("Location")); u.Path == "/login" {
		t.Fatalf("配置 caCert 后应登录成功，得到 %s", u)
	}
}

// IdP 不返回用户名时，自动创建的用户名取已验证邮箱的 @ 前部分，便于管理员辨认；邮箱未验证时仍按外部标识生成（ADR-550）。
func TestOIDCUsernameFromVerifiedEmail(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	idp := e.oidcIdP(f, nil)
	local := fmt.Sprintf("ann.lee%d", seq.Add(1))
	if r := e.oidcLogin(f, idp, map[string]any{"sub": "sub-em-1", "email": strings.ToUpper(local) + "@corp.example.com", "email_verified": true}); r.status != http.StatusFound {
		t.Fatalf("登录: %+v", r)
	}
	if got := e.queryString(`SELECT username FROM platform.users WHERE id = $1`, e.identityUser(idp, "sub-em-1")); got != local {
		t.Fatalf("用户名应取邮箱 @ 前部分 %q，得到 %q", local, got)
	}
	if r := e.oidcLogin(f, idp, map[string]any{"sub": "sub-em-2", "email": "nov" + local + "@corp.example.com"}); r.status != http.StatusFound {
		t.Fatalf("登录: %+v", r)
	}
	if got := e.queryString(`SELECT username FROM platform.users WHERE id = $1`, e.identityUser(idp, "sub-em-2")); !strings.HasPrefix(got, "oidc_") {
		t.Fatalf("邮箱未验证时不取邮箱，得到 %q", got)
	}
}

func (e *env) queryString(sql string, args ...any) (s string) {
	e.t.Helper()
	err := store.InTx(context.Background(), e.db.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(&s)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// 连不上目录（地址、证书）：503 且可重试，提示检查目录地址与证书，界面不显示成 "平台内部错误"（ADR-550）。
func TestLDAPUnreachableIsRetryable(t *testing.T) {
	e := newEnv(t)
	idp := e.newIdP("ldap", map[string]any{"url": "ldaps://127.0.0.1:1", "baseDn": "dc=example,dc=com"}, "")
	r := e.ldapLogin(idp, "someone", "pw")
	if r.status != http.StatusServiceUnavailable || r.body["retryable"] != true || !strings.Contains(fmt.Sprint(r.body["message"]), "证书") {
		t.Fatalf("连不上目录应 503 可重试并提示证书: %+v", r)
	}
}
