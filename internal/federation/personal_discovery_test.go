package federation

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// 第 23.5.6.1 节 / ADR-377：WWW-Authenticate 解析、资源元数据与授权服务器元数据发现、动态注册、探测。

func TestParseBearerChallenge(t *testing.T) {
	ch, ok := parseBearerChallenge([]string{`Basic realm="x"`, `Bearer resource_metadata="https://m.example.com/.well-known/oauth-protected-resource", scope="files:read files:write", error="invalid_token"`})
	if !ok || ch.ResourceMetadata != "https://m.example.com/.well-known/oauth-protected-resource" || ch.Scope != "files:read files:write" || ch.Error != "invalid_token" {
		t.Fatalf("解析错误：%+v %v", ch, ok)
	}
	// 同一个头里多个挑战（逗号分隔）、参数值不带引号
	ch, ok = parseBearerChallenge([]string{`Basic realm="a, b", bearer scope=read`})
	if !ok || ch.Scope != "read" {
		t.Fatalf("应识别不区分大小写的 Bearer 与不带引号的值：%+v %v", ch, ok)
	}
	if _, ok := parseBearerChallenge([]string{`Basic realm="x"`}); ok {
		t.Fatal("没有 Bearer 挑战应返回 false")
	}
}

func TestPRMCandidates(t *testing.T) {
	got := prmCandidates("https://Example.com/public/mcp", bearerChallenge{})
	want := []string{"https://example.com/.well-known/oauth-protected-resource/public/mcp", "https://example.com/.well-known/oauth-protected-resource"}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	if got := prmCandidates("https://example.com/", bearerChallenge{}); !slices.Equal(got, want[1:]) {
		t.Fatalf("根地址的 MCP 只试根上的元数据：%v", got)
	}
	got = prmCandidates("https://example.com/mcp", bearerChallenge{ResourceMetadata: "https://example.com/prm"})
	if got[0] != "https://example.com/prm" {
		t.Fatalf("挑战头给出的地址应排第一：%v", got)
	}
}

func TestASMetadataCandidates(t *testing.T) {
	got := asMetadataCandidates("https://auth.example.com/tenant1")
	want := []string{
		"https://auth.example.com/.well-known/oauth-authorization-server/tenant1",
		"https://auth.example.com/.well-known/openid-configuration/tenant1",
		"https://auth.example.com/tenant1/.well-known/openid-configuration",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("带路径：%v", got)
	}
	got = asMetadataCandidates("https://auth.example.com/")
	want = []string{"https://auth.example.com/.well-known/oauth-authorization-server", "https://auth.example.com/.well-known/openid-configuration"}
	if !slices.Equal(got, want) {
		t.Fatalf("不带路径：%v", got)
	}
}

func TestDiscoverViaChallengeAndIssuerPath(t *testing.T) {
	as := newFakeAS(t)
	as.issuerPath = "/tenant1"
	m := protectedMCP(t, as)
	p := probePersonal(context.Background(), testDoer(t), m.URL(), TransportStreamable, credential{})
	if p.Kind != probeAuth {
		t.Fatalf("受保护的服务应探测为需要登录授权：%+v", p)
	}
	d, err := discoverAuth(context.Background(), testDoer(t), m.URL(), p.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	if d.AuthorizationEndpoint != as.srv.URL+"/authorize" || d.TokenEndpoint != as.srv.URL+"/token" ||
		d.RegistrationEndpoint != as.srv.URL+"/register" || d.Resource != m.URL() {
		t.Fatalf("发现结果错误：%+v", d)
	}
	if !slices.Equal(d.Scopes, []string{"issues:read"}) {
		t.Fatalf("挑战头的 scope 优先：%v", d.Scopes)
	}
}

func TestDiscoverWellKnownFallbackAndScopesSupported(t *testing.T) {
	as := newFakeAS(t)
	as.metaPath = "/.well-known/openid-configuration" // 只提供 OIDC 发现
	m := protectedMCP(t, as)
	m.wwwAuth = "Bearer" // 不带 resource_metadata 与 scope
	d, err := discoverAuth(context.Background(), testDoer(t), m.URL(), bearerChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if d.TokenEndpoint != as.srv.URL+"/token" {
		t.Fatalf("%+v", d)
	}
	if !slices.Equal(d.Scopes, []string{"issues:read", "issues:write"}) {
		t.Fatalf("没有挑战 scope 时用 scopes_supported：%v", d.Scopes)
	}
}

func TestDiscoverLegacyServer(t *testing.T) {
	// 2025-03-26 版：没有资源元数据，授权服务器元数据在 MCP 根地址
	m := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", nil))
	m.requireToken = "x"
	m.jsonRoute("/.well-known/oauth-authorization-server", map[string]any{
		"issuer": m.origin(), "authorization_endpoint": m.origin() + "/authorize", "token_endpoint": m.origin() + "/token",
	})
	d, err := discoverAuth(context.Background(), testDoer(t), m.URL(), bearerChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if d.AuthorizationEndpoint != m.origin()+"/authorize" || d.Resource != m.URL() || d.RegistrationEndpoint != "" {
		t.Fatalf("%+v", d)
	}
}

func TestDiscoverNoMetadata(t *testing.T) {
	m := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", nil))
	m.requireToken = "x"
	if _, err := discoverAuth(context.Background(), testDoer(t), m.URL(), bearerChallenge{}); !errors.Is(err, errNoAuthMetadata) {
		t.Fatalf("没有元数据应返回 errNoAuthMetadata：%v", err)
	}
}

func TestDiscoverRequiresPKCE(t *testing.T) {
	as := newFakeAS(t)
	as.noPKCE = true
	m := protectedMCP(t, as)
	if _, err := discoverAuth(context.Background(), testDoer(t), m.URL(), bearerChallenge{}); !errors.Is(err, errNoPKCE) {
		t.Fatalf("经资源元数据发现、缺 code_challenge_methods_supported 时必须拒绝：%v", err)
	}
}

func TestRegisterPersonalClient(t *testing.T) {
	as := newFakeAS(t)
	id, secret, err := registerPersonalClient(context.Background(), testDoer(t), as.srv.URL+"/register", "https://paas.example.com/federation/mcp-callback")
	if err != nil || id == "" || secret != "" {
		t.Fatalf("%q %q %v", id, secret, err)
	}
	reg := as.registrations()[0]
	if reg["client_name"] != "ZeoKeel" || reg["token_endpoint_auth_method"] != "none" {
		t.Fatalf("注册请求：%v", reg)
	}
	if uris, _ := reg["redirect_uris"].([]any); len(uris) != 1 || uris[0] != "https://paas.example.com/federation/mcp-callback" {
		t.Fatalf("回调地址：%v", reg["redirect_uris"])
	}
	if _, _, err := registerPersonalClient(context.Background(), testDoer(t), as.srv.URL+"/nope", "https://p/cb"); err == nil {
		t.Fatal("注册地址不可用应返回错误")
	}
}

func TestProbeKinds(t *testing.T) {
	ctx := context.Background()
	open := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", nil))
	if p := probePersonal(ctx, testDoer(t), open.URL(), TransportStreamable, credential{}); p.Kind != probeReady || len(p.Tools) != 1 {
		t.Fatalf("不需要凭据的服务应为 ready：%+v", p)
	}
	tok := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", nil))
	tok.requireToken = "secret"
	if p := probePersonal(ctx, testDoer(t), tok.URL(), TransportStreamable, credential{}); p.Kind != probeAuth {
		t.Fatalf("401 应进入授权判定（由发现决定授权还是令牌）：%+v", p)
	}
	if p := probePersonal(ctx, testDoer(t), tok.URL(), TransportStreamable, bearer("secret")); p.Kind != probeReady {
		t.Fatalf("带对令牌应为 ready：%+v", p)
	}
	if p := probePersonal(ctx, testDoer(t), "http://127.0.0.1:1/mcp", TransportStreamable, credential{}); p.Kind != probeUnreachable || p.Err == "" {
		t.Fatalf("连不上应为 unreachable 并给出原因：%+v", p)
	}
}
