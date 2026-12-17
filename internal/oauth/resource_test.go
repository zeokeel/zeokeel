package oauth

import (
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestNormalizeResource(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://ZeoKeel.Example.com/mcp/apps/crm", "https://zeokeel.example.com/mcp/apps/crm"},
		{"HTTPS://zeokeel.example.com:443/mcp/platform/", "https://zeokeel.example.com/mcp/platform"},
		{"http://localhost:80/mcp/platform", "http://localhost/mcp/platform"},
		{"https://h.example.com:8443/mcp/apps/crm", "https://h.example.com:8443/mcp/apps/crm"},
		{"https://h.example.com/mcp/apps/CRM", "https://h.example.com/mcp/apps/CRM"}, // 路径大小写敏感
		{"https://h.example.com", "https://h.example.com"},
	}
	for _, c := range cases {
		got, err := NormalizeResource(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("NormalizeResource(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"", "/mcp/platform", "mcp", "https://h/x#frag", "ftp://h/x", "https:///x"} {
		if _, err := NormalizeResource(bad); err == nil {
			t.Errorf("NormalizeResource(%q) 应失败", bad)
		}
	}
}

func TestParseEndpoint(t *testing.T) {
	r := Resources{PublicURL: "https://zeokeel.example.com"}
	ep, ok := r.Parse("https://ZEOKEEL.example.com/mcp/platform/")
	if !ok || ep.App != "" || ep.URL != "https://zeokeel.example.com/mcp/platform" {
		t.Fatalf("平台端点解析错误: %+v %v", ep, ok)
	}
	ep, ok = r.Parse("https://zeokeel.example.com/mcp/apps/crm")
	if !ok || ep.App != "crm" || ep.URL != "https://zeokeel.example.com/mcp/apps/crm" {
		t.Fatalf("应用端点解析错误: %+v %v", ep, ok)
	}
	ep, ok = r.Parse("https://zeokeel.example.com/mcp/apps/crm/test")
	if !ok || ep.App != "crm" || ep.Env != contract.EnvTest || ep.URL != "https://zeokeel.example.com/mcp/apps/crm/test" {
		t.Fatalf("测试环境端点解析错误: %+v %v", ep, ok)
	}
	if r.PRMURL(ep) != "https://zeokeel.example.com/.well-known/oauth-protected-resource/mcp/apps/crm/test" {
		t.Fatal(r.PRMURL(ep))
	}
	for _, bad := range []string{
		"https://zeokeel.example.com/mcp/apps/crm/test/x",
		"https://other.example.com/mcp/platform",
		"https://zeokeel.example.com/mcp/apps/",
		"https://zeokeel.example.com/mcp/apps/crm/x",
		"https://zeokeel.example.com/mcp/apps/CRM",
		"https://zeokeel.example.com/api/call/x",
	} {
		if _, ok := r.Parse(bad); ok {
			t.Errorf("%s 不应是合法端点", bad)
		}
	}
}

func TestEndpointScopes(t *testing.T) {
	p := Endpoint{URL: "https://h/mcp/platform"}
	if got := p.ScopesSupported(); !slices.Equal(got, []string{"platform:read", "platform:write", "platform:admin", "offline_access"}) {
		t.Fatalf("平台端点 scope: %v", got)
	}
	if p.BaseScope() != "platform:read" {
		t.Fatal(p.BaseScope())
	}
	a := Endpoint{URL: "https://h/mcp/apps/crm", App: "crm"}
	if got := a.ScopesSupported(); !slices.Equal(got, []string{"app:crm:read", "app:crm:write", "app:crm:admin", "offline_access"}) {
		t.Fatalf("应用端点 scope: %v", got)
	}
	if a.BaseScope() != "app:crm:read" {
		t.Fatal(a.BaseScope())
	}
	if err := a.CheckScopes([]string{"app:crm:read", "offline_access"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{nil, {"platform:read"}, {"app:oa:read"}, {"openid"}, {"offline_access"}} {
		if err := a.CheckScopes(bad); err == nil {
			t.Errorf("%v 应被拒绝", bad)
		}
	}
}

func TestPRMURL(t *testing.T) {
	r := Resources{PublicURL: "https://zeokeel.example.com/"}
	if got := r.PRMURL(Endpoint{URL: "https://zeokeel.example.com/mcp/apps/crm", App: "crm"}); got != "https://zeokeel.example.com/.well-known/oauth-protected-resource/mcp/apps/crm" {
		t.Fatal(got)
	}
	if got := r.Issuer(); got != "https://zeokeel.example.com" {
		t.Fatal(got)
	}
}

// 聚合端点 /mcp（第 9.3.4 节、第 10.10.2 节）：PRM 只列平台 scope，另可申请任意 app:<key>:*。
func TestAggregateEndpoint(t *testing.T) {
	r := Resources{PublicURL: "https://zeokeel.example.com"}
	ep, ok := r.Parse("https://zeokeel.example.com/mcp/")
	if !ok || !ep.Aggregate || ep.App != "" || ep.URL != "https://zeokeel.example.com/mcp" {
		t.Fatalf("聚合端点解析错误: %+v %v", ep, ok)
	}
	if p, _ := r.Parse("https://zeokeel.example.com/mcp/platform"); p.Aggregate {
		t.Fatal("平台端点不是聚合端点")
	}
	if got := ep.ScopesSupported(); !slices.Equal(got, []string{"platform:read", "platform:write", "platform:admin", "offline_access"}) {
		t.Fatalf("聚合端点 scope: %v", got)
	}
	if ep.BaseScope() != "platform:read" {
		t.Fatal(ep.BaseScope())
	}
	if got := r.PRMURL(ep); got != "https://zeokeel.example.com/.well-known/oauth-protected-resource/mcp" {
		t.Fatal(got)
	}
	for _, good := range [][]string{
		{"platform:read"},
		{"platform:read", "app:crm:read", "app:oa:write", "offline_access"},
		{"app:crm:admin"},
	} {
		if err := ep.CheckScopes(good); err != nil {
			t.Errorf("%v 应被接受: %v", good, err)
		}
	}
	for _, bad := range [][]string{nil, {"offline_access"}, {"openid"}, {"app:CRM:read"}, {"app:crm:delete"}, {"app::read"}, {"app:crm"}} {
		if err := ep.CheckScopes(bad); err == nil {
			t.Errorf("%v 应被拒绝", bad)
		}
	}
}
