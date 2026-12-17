package oauth

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

func TestPKCE(t *testing.T) {
	// RFC 7636 附录 B 的示例
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge := "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if !validCodeChallenge(challenge) {
		t.Fatal("合法 challenge 被拒绝")
	}
	if !verifyPKCE(challenge, verifier) {
		t.Fatal("正确的 verifier 应通过")
	}
	if verifyPKCE(challenge, verifier+"x") || verifyPKCE(challenge, "") {
		t.Fatal("错误的 verifier 应失败")
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 129), strings.Repeat("a", 42) + "+"} {
		if validCodeChallenge(bad) {
			t.Errorf("challenge %q 应被拒绝", bad)
		}
	}
	if verifyPKCE(challenge, "a b") {
		t.Fatal("verifier 字符集非法应失败")
	}
}

func TestScopeSubset(t *testing.T) {
	if !subset([]string{"a"}, []string{"a", "b"}) || subset([]string{"c"}, []string{"a"}) || !subset(nil, []string{"a"}) {
		t.Fatal("subset 错误")
	}
}

func TestTokenHash(t *testing.T) {
	tok, h, err := newOpaqueToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) != 43 || hashToken(tok) != h || len(h) != 64 {
		t.Fatalf("令牌或哈希格式错误: %s %s", tok, h)
	}
	tok2, _, _ := newOpaqueToken()
	if tok == tok2 {
		t.Fatal("令牌必须随机")
	}
}

func TestCacheLifetime(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := func(kv ...string) http.Header {
		x := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			x.Set(kv[i], kv[i+1])
		}
		return x
	}
	cases := []struct {
		h    http.Header
		want time.Duration
	}{
		{h(), 24 * time.Hour},
		{h("Cache-Control", "public, max-age=600"), 10 * time.Minute},
		{h("Cache-Control", "max-age=999999"), 24 * time.Hour},
		{h("Cache-Control", "no-store"), 0},
		{h("Cache-Control", "no-cache"), 0},
		{h("Expires", now.Add(time.Hour).Format(http.TimeFormat)), time.Hour},
		{h("Expires", now.Add(48*time.Hour).Format(http.TimeFormat)), 24 * time.Hour},
		{h("Expires", "0"), 0},
		{h("Cache-Control", "max-age=60", "Expires", now.Add(time.Hour).Format(http.TimeFormat)), time.Minute},
	}
	for i, c := range cases {
		if got := cacheLifetime(c.h, now); got != c.want {
			t.Errorf("用例 %d: %v，期望 %v", i, got, c.want)
		}
	}
}

func TestValidateCIMD(t *testing.T) {
	id := "https://client.example.com/oauth/client.json"
	good := cimdDocument{ClientID: id, ClientName: "Demo", RedirectURIs: []string{"http://127.0.0.1:3000/cb"}}
	if err := good.validate(id); err != nil {
		t.Fatal(err)
	}
	bad := []cimdDocument{
		{ClientID: id + "/", RedirectURIs: []string{"https://x/cb"}},
		{ClientID: "HTTPS://client.example.com/oauth/client.json", RedirectURIs: []string{"https://x/cb"}},
		{ClientID: id},
		{ClientID: id, RedirectURIs: []string{"https://x/cb"}, TokenEndpointAuthMethod: "client_secret_basic"},
		{ClientID: id, RedirectURIs: []string{"https://x/cb"}, TokenEndpointAuthMethod: "client_secret_post"},
		{ClientID: id, RedirectURIs: []string{"https://x/cb"}, ClientSecret: "s"},
		// private_key_jwt 必须声明 jwks 或 jwks_uri
		{ClientID: id, RedirectURIs: []string{"https://x/cb"}, TokenEndpointAuthMethod: "private_key_jwt"},
	}
	for i, d := range bad {
		if err := d.validate(id); err == nil {
			t.Errorf("用例 %d 应被拒绝", i)
		}
	}
	for _, m := range []string{"", "none", "private_key_jwt"} {
		d := good
		d.TokenEndpointAuthMethod = m
		if m == "private_key_jwt" {
			d.JWKSURI = "https://client.example.com/jwks.json"
		}
		if err := d.validate(id); err != nil {
			t.Errorf("认证方式 %q 应允许: %v", m, err)
		}
	}
}

func TestCIMDClientIDURL(t *testing.T) {
	if !isCIMDClientID("https://c.example.com/x.json") {
		t.Fatal("应识别为 CIMD client_id")
	}
	for _, bad := range []string{"my-client", "http://c.example.com/x", "https://c.example.com", "https://c.example.com/", "https://u@c.example.com/x", "https://c.example.com/a/../x", "https://c.example.com/x#f"} {
		if isCIMDClientID(bad) {
			t.Errorf("%s 不应被视为 CIMD client_id", bad)
		}
	}
}

func TestDomainAllowed(t *testing.T) {
	if !domainAllowed("https://c.example.com/x", nil) {
		t.Fatal("空白名单 = 允许全部")
	}
	allow := []string{"example.com", "Tools.Example.org"}
	for _, ok := range []string{"https://example.com/x", "https://c.example.com/x", "https://tools.example.org/x"} {
		if !domainAllowed(ok, allow) {
			t.Errorf("%s 应允许", ok)
		}
	}
	for _, no := range []string{"https://badexample.com/x", "https://example.org/x", "https://evil.com/x"} {
		if domainAllowed(no, allow) {
			t.Errorf("%s 应拒绝", no)
		}
	}
}

func TestLocalhostOnly(t *testing.T) {
	if !allLocalhost([]string{"http://localhost:1/cb", "http://127.0.0.1/cb", "http://[::1]:8/cb"}) {
		t.Fatal("全部为本机回调")
	}
	if allLocalhost([]string{"http://localhost/cb", "https://app.example.com/cb"}) || allLocalhost(nil) {
		t.Fatal("包含非本机回调")
	}
}

func TestParseQueries(t *testing.T) {
	m := sqlfile.Parse("-- 注释\n-- name: a\nSELECT 1;\n\n-- name: b\nSELECT\n  2;\n")
	if m["a"] != "SELECT 1;" || m["b"] != "SELECT\n  2;" || len(m) != 2 {
		t.Fatalf("%q", m)
	}
	for _, n := range []string{"get_client", "lock_grant", "revoke_family", "list_signing_keys"} {
		if q(n) == "" {
			t.Fatalf("缺少查询 %s", n)
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("未定义的查询应 panic")
		}
	}()
	q("nope")
}
