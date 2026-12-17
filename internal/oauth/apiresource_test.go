package oauth

import (
	"slices"
	"testing"
)

// ADR-080：开放 API 的资源 <base>/api，可申请 platform:* 与任意格式合法的 app:<key>:*。
func TestParseAPIEndpoint(t *testing.T) {
	r := Resources{PublicURL: "https://zeokeel.example.com"}
	ep, ok := r.Parse("https://ZEOKEEL.example.com/api/")
	if !ok || !ep.API || ep.App != "" || ep.URL != "https://zeokeel.example.com/api" {
		t.Fatalf("开放 API 资源: %+v %v", ep, ok)
	}
	if r.PRMURL(ep) != "https://zeokeel.example.com/.well-known/oauth-protected-resource/api" {
		t.Fatal(r.PRMURL(ep))
	}
	if _, ok := r.Parse("https://zeokeel.example.com/api/call"); ok {
		t.Fatal("/api/call 不是资源")
	}
	if err := ep.CheckScopes([]string{"platform:read", "app:crm:write"}); err != nil {
		t.Fatal(err)
	}
	if err := ep.CheckScopes([]string{"app:CRM:write"}); err == nil {
		t.Fatal("格式不合法的应用 scope")
	}
	if !slices.Contains(ep.ScopesSupported(), "platform:admin") {
		t.Fatal(ep.ScopesSupported())
	}
}
