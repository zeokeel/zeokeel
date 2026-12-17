package federation

import (
	"net/http"
	"testing"
)

func TestCredentialApply(t *testing.T) {
	newReq := func() *http.Request {
		r, _ := http.NewRequest("GET", "https://api.example.com/x?a=1&api_key=forged", nil)
		r.Header.Set("Authorization", "Bearer platform-token")
		r.Header.Set("Cookie", "zeokeel_session=s")
		return r
	}
	cases := []struct {
		name string
		c    credential
		chk  func(r *http.Request) string
	}{
		{"无凭据：去掉所有凭据头", credential{}, func(r *http.Request) string {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				return "残留凭据头"
			}
			return ""
		}},
		{"OAuth 访问令牌", credential{Bearer: "ext"}, func(r *http.Request) string {
			if r.Header.Get("Authorization") != "Bearer ext" {
				return r.Header.Get("Authorization")
			}
			return ""
		}},
		{"API key 请求头", credential{Key: "k1", In: "header", Name: "X-API-Key"}, func(r *http.Request) string {
			if r.Header.Get("X-API-Key") != "k1" || r.Header.Get("Authorization") != "" {
				return "请求头错误"
			}
			return ""
		}},
		{"API key 在 Authorization 带前缀", credential{Key: "k1", In: "header", Name: "Authorization", Scheme: "Token"}, func(r *http.Request) string {
			if r.Header.Get("Authorization") != "Token k1" {
				return r.Header.Get("Authorization")
			}
			return ""
		}},
		{"API key 查询参数覆盖", credential{Key: "k1", In: "query", Name: "api_key"}, func(r *http.Request) string {
			if q := r.URL.Query(); q.Get("api_key") != "k1" || len(q["api_key"]) != 1 || q.Get("a") != "1" {
				return r.URL.RawQuery
			}
			return ""
		}},
		{"API key Cookie", credential{Key: "k1", In: "cookie", Name: "sid"}, func(r *http.Request) string {
			if r.Header.Get("Cookie") != "sid=k1" {
				return r.Header.Get("Cookie")
			}
			return ""
		}},
	}
	for _, c := range cases {
		r := newReq()
		c.c.apply(r)
		if msg := c.chk(r); msg != "" {
			t.Errorf("%s: %s", c.name, msg)
		}
	}
}

func TestValidAuthAPIKey(t *testing.T) {
	ok := []AuthConfig{
		{Type: AuthAPIKey, In: "header", Name: "X-API-Key", Per: PerServer},
		{Type: AuthAPIKey, In: "header", Name: "Authorization", Scheme: "Bearer", Per: PerUser},
		{Type: AuthAPIKey, In: "query", Name: "api_key", Per: PerServer},
		{Type: AuthAPIKey, In: "cookie", Name: "sid", Per: PerUser},
	}
	for _, a := range ok {
		if err := validAuth(a, KindOpenAPI); err != nil {
			t.Errorf("%+v: %v", a, err)
		}
	}
	bad := map[string]struct {
		a    AuthConfig
		kind string
	}{
		"缺少 name":       {AuthConfig{Type: AuthAPIKey, In: "header", Per: PerServer}, KindOpenAPI},
		"位置不合法":         {AuthConfig{Type: AuthAPIKey, In: "body", Name: "k", Per: PerServer}, KindOpenAPI},
		"per 不合法":       {AuthConfig{Type: AuthAPIKey, In: "header", Name: "k", Per: "team"}, KindOpenAPI},
		"禁止的请求头":        {AuthConfig{Type: AuthAPIKey, In: "header", Name: "Host", Per: PerServer}, KindOpenAPI},
		"请求头名非法":        {AuthConfig{Type: AuthAPIKey, In: "header", Name: "X Key", Per: PerServer}, KindOpenAPI},
		"MCP 只支持请求头":    {AuthConfig{Type: AuthAPIKey, In: "query", Name: "k", Per: PerServer}, KindMCP},
		"scheme 只用于请求头": {AuthConfig{Type: AuthAPIKey, In: "query", Name: "k", Scheme: "Bearer", Per: PerServer}, KindOpenAPI},
		"oauth2 字段混入":   {AuthConfig{Type: AuthAPIKey, In: "header", Name: "k", Per: PerServer, ClientID: "c"}, KindOpenAPI},
		"apikey 字段混入":   {AuthConfig{Type: AuthNone, Name: "k"}, KindOpenAPI},
	}
	for name, c := range bad {
		if err := validAuth(c.a, c.kind); err == nil {
			t.Errorf("%s: 应不合法", name)
		}
	}
}
