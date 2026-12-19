package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

func loggedIn(t *testing.T, f *fakeServer) *Client {
	t.Helper()
	c := NewClient(f.srv.URL, f.origin)
	if err := c.Login(context.Background(), "admin", "admin-pass"); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClientLoginAndCall(t *testing.T) {
	f := newFakeServer(t)
	c := NewClient(f.srv.URL, f.origin)
	if err := c.Login(context.Background(), "admin", "wrong"); err == nil {
		t.Fatal("错误密码应失败")
	}
	var out struct{ Items []any }
	err := c.Call(context.Background(), "platform.user.list", map[string]any{}, &out)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 401 || ae.Code != "unauthenticated" {
		t.Fatalf("未登录应 401：%v", err)
	}
	c = loggedIn(t, f)
	if err := c.Call(context.Background(), "platform.user.list", map[string]any{}, &out); err != nil {
		t.Fatal(err)
	}
}

// 需要确认的能力：Call 自动以发起人身份确认（platform.confirmation.decide），返回执行结果。
func TestClientApprovesConfirmations(t *testing.T) {
	f := newFakeServer(t)
	c := loggedIn(t, f)
	var u struct{ ID, Username string }
	if err := c.Call(context.Background(), "platform.user.create", map[string]any{"username": "u1", "displayName": "U1", "password": "Perf-pass-2026"}, &u); err != nil {
		t.Fatal(err)
	}
	if u.ID == "" || u.Username != "u1" || f.confirms != 1 {
		t.Fatalf("结果 %+v，确认 %d 次", u, f.confirms)
	}
	// 确认后执行失败：返回执行错误。
	err := c.Call(context.Background(), "platform.user.create", map[string]any{"username": "u1", "displayName": "U1", "password": "Perf-pass-2026"}, nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != "conflict" {
		t.Fatalf("重复用户名应返回 conflict：%v", err)
	}
}

func TestClientRetriesUnavailable(t *testing.T) {
	f := newFakeServer(t)
	c := loggedIn(t, f)
	c.RetryDelay = time.Millisecond
	f.failOnce["platform.group.list"] = true
	if err := c.Call(context.Background(), "platform.group.list", map[string]any{}, nil); err != nil {
		t.Fatalf("unavailable 应重试：%v", err)
	}
	if f.calls["platform.group.list"] != 2 {
		t.Fatalf("调用次数 %d", f.calls["platform.group.list"])
	}
}

func TestClientTokenWithAssertion(t *testing.T) {
	f := newFakeServer(t)
	c := loggedIn(t, f)
	k, _ := NewAssertionKey()
	var cl struct{ ID string }
	if err := c.Call(context.Background(), "platform.oauth.client.create", map[string]any{"kind": "service", "name": "x", "jwks": k.JWKS()}, &cl); err != nil {
		t.Fatal(err)
	}
	issuer, err := c.Issuer(context.Background())
	if err != nil || issuer != f.origin {
		t.Fatalf("issuer = %q %v", issuer, err)
	}
	tok, err := c.TokenWithAssertion(context.Background(), cl.ID, k, issuer, f.origin+"/mcp/apps/a", "app:a:write")
	if err != nil || tok != "tok:"+f.origin+"/mcp/apps/a" {
		t.Fatalf("token = %q %v", tok, err)
	}
	other, _ := NewAssertionKey()
	if _, err := c.TokenWithAssertion(context.Background(), cl.ID, other, issuer, f.origin+"/mcp/apps/a", "app:a:write"); err == nil {
		t.Fatal("未登记的密钥应失败")
	}
}

// 压测应用的 DSL 必须能通过平台校验（M1 功能集合，各里程碑的部署都能发布）：对象、索引、角色与 MCP 阶段。
func TestPerfDSLValid(t *testing.T) {
	src := PerfDSL("perf01", "app_01JG2K8M4N6P8R0T2V4X6Z8B00")
	r := dsl.ValidateSource([]byte(src), dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesM1}) // M1 起的部署都能发布
	if !r.OK() {
		t.Fatalf("压测 DSL 不合法：\n%s\n%s", r.Diagnostics.Errors().Error(), src)
	}
	if r.App == nil || len(r.App.Objects) != 1 || r.App.Objects[0].Metadata.Name != PerfObject {
		t.Fatalf("对象 = %+v", r.App)
	}
}

func TestAppKeysAndUsernames(t *testing.T) {
	cfg := Config{Apps: 3, Users: 2, KeyPrefix: "perf", UserPrefix: "pu"}
	if got := strings.Join(cfg.AppKeys(), ","); got != "perf01,perf02,perf03" {
		t.Fatal(got)
	}
	if got := strings.Join(cfg.Usernames(), ","); got != "pu00001,pu00002" {
		t.Fatal(got)
	}
}

func TestGenerateEndToEnd(t *testing.T) {
	f := newFakeServer(t)
	c := loggedIn(t, f)
	cfg := Config{Apps: 2, Users: 150, RowsPerApp: 30, Workers: 4, KeyPrefix: "perf", UserPrefix: "pu", Password: "Perf-pass-2026",
		Group: "perf-users", MCP: true, PollInterval: time.Millisecond, Samples: 10}
	m, err := Generate(context.Background(), c, cfg, &HTTPSeeder{Client: c, Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.users) != 151 || len(f.members) != 151 { // 150 个用户 + 服务账号，都在组内
		t.Fatalf("用户 %d，组成员 %d", len(f.users), len(f.members))
	}
	if !f.members[f.users["svc-perf"]] || f.members[""] {
		t.Fatalf("服务账号应加入用户组：%v", f.members)
	}
	for _, k := range []string{"perf01", "perf02"} {
		a := f.apps[k]
		if a == nil || a.status != "active" || !strings.Contains(a.source, "kind: Object") || len(a.items) != 30 {
			t.Fatalf("应用 %s = %+v", k, a)
		}
		if len(a.bindings) != 1 || !strings.HasPrefix(a.bindings[0], "member/group/"+f.groups["perf-users"]) {
			t.Fatalf("角色绑定 = %v", a.bindings)
		}
	}
	if len(m.Apps) != 2 || len(m.Apps[0].SampleIDs) != 10 || m.Apps[0].MCPToken == "" || m.Apps[0].Object != PerfObject {
		t.Fatalf("清单 = %+v", m.Apps)
	}
	if len(m.Users) != 150 || m.Password != cfg.Password {
		t.Fatalf("清单用户 %d", len(m.Users))
	}
	if !strings.Contains(strings.Join(f.tokens, ";"), "/mcp/apps/perf01 app:perf01:write") {
		t.Fatalf("令牌请求 = %v", f.tokens)
	}
	b, err := json.Marshal(m)
	if err != nil || !strings.Contains(string(b), `"sampleIds"`) {
		t.Fatalf("清单 JSON = %s %v", b, err)
	}

	// 再次运行是幂等的：已有用户、组、应用沿用，只补足记录数。
	calls := f.calls["platform.user.create"]
	m2, err := Generate(context.Background(), c, cfg, &HTTPSeeder{Client: c, Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	if f.calls["platform.user.create"] != calls || len(f.apps["perf01"].items) != 30 || len(m2.Users) != 150 {
		t.Fatalf("重复运行不应重复创建：user.create %d→%d，记录 %d", calls, f.calls["platform.user.create"], len(f.apps["perf01"].items))
	}
}

// MCP 令牌有效期 10 分钟（第 9 章）：造数可能远超 10 分钟，令牌应在全部应用造完数之后统一签发，
// 否则先造完的应用的令牌在压测开始前就已过期（snapshot 场景的冷启动 tools/list 返回 401）。
func TestGenerateIssuesMCPTokensLast(t *testing.T) {
	f := newFakeServer(t)
	c := loggedIn(t, f)
	cfg := Config{Apps: 3, Users: 1, RowsPerApp: 4, Workers: 1, KeyPrefix: "perf", UserPrefix: "pu", Password: "Perf-pass-2026",
		Group: "perf-users", MCP: true, PollInterval: time.Millisecond, Samples: 2}
	m, err := Generate(context.Background(), c, cfg, &HTTPSeeder{Client: c, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.itemsAtToken) != 3 {
		t.Fatalf("令牌 %v", f.tokens)
	}
	for _, n := range f.itemsAtToken {
		if n != 12 {
			t.Fatalf("签发令牌时记录总数 %v，应在全部 12 条写完之后", f.itemsAtToken)
		}
	}
	for _, a := range m.Apps {
		if a.MCPToken == "" {
			t.Fatalf("清单 = %+v", m.Apps)
		}
	}
}

// 发布完成后注册表异步加载新快照（EventDSLPublished），刚发布的应用能力可能短暂不存在，应等待而不是失败。
func TestGenerateWaitsForPublishedCapabilities(t *testing.T) {
	f := newFakeServer(t)
	c := loggedIn(t, f)
	f.notYet["perf01.item.aggregate"] = 3
	f.notYet["perf01.dsl.get"] = 2 // 建库完成（active）后应用能力同样异步注册
	cfg := Config{Apps: 1, Users: 1, RowsPerApp: 5, Workers: 2, KeyPrefix: "perf", UserPrefix: "pu", Password: "Perf-pass-2026",
		Group: "perf-users", PollInterval: time.Millisecond, PollTimeout: time.Second, Samples: 2}
	if _, err := Generate(context.Background(), c, cfg, &HTTPSeeder{Client: c, Workers: 2}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.apps["perf01"].items); n != 5 {
		t.Fatalf("记录数 %d", n)
	}
}

// 调用频率限制按用户计（第 8.12 节，默认读 20、写 5 次/秒）：压测环境可提高，避免压测工具本身被限流。
func TestGenerateRaisesRateLimits(t *testing.T) {
	f := newFakeServer(t)
	c := loggedIn(t, f)
	cfg := Config{Apps: 1, Users: 1, KeyPrefix: "perf", UserPrefix: "pu", Password: "Perf-pass-2026", Group: "g",
		PollInterval: time.Millisecond, RateLimitRead: 5000, RateLimitWrite: 1000}
	if _, err := Generate(context.Background(), c, cfg, &HTTPSeeder{Client: c}); err != nil {
		t.Fatal(err)
	}
	if f.settings["ratelimit.read_rps"] != float64(5000) || f.settings["ratelimit.write_rps"] != float64(1000) {
		t.Fatalf("设置 = %v", f.settings)
	}
	cfg.RateLimitRead, cfg.RateLimitWrite = 0, 0
	f.settings = map[string]any{}
	if _, err := Generate(context.Background(), c, cfg, &HTTPSeeder{Client: c}); err != nil {
		t.Fatal(err)
	}
	if len(f.settings) != 0 {
		t.Fatalf("未指定时不应修改设置：%v", f.settings)
	}
}

// private_key_jwt（RFC 7523）：断言为 ES256 JWS，iss = sub = client_id，aud = 授权服务器 issuer，带 jti 与 exp。
func TestAssertion(t *testing.T) {
	k, err := NewAssertionKey()
	if err != nil {
		t.Fatal(err)
	}
	jwks := k.JWKS()
	keys, _ := jwks["keys"].([]map[string]any)
	if len(keys) != 1 || keys[0]["kty"] != "EC" || keys[0]["crv"] != "P-256" || keys[0]["kid"] != k.KID || keys[0]["alg"] != "ES256" {
		t.Fatalf("JWKS = %v", jwks)
	}
	now := time.Unix(1_800_000_000, 0)
	a, err := k.Assertion("svc-x", "https://paas.example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := verifyES256(a, keys[0])
	if err != nil {
		t.Fatal(err)
	}
	if claims["iss"] != "svc-x" || claims["sub"] != "svc-x" || claims["aud"] != "https://paas.example.com" || claims["jti"] == "" ||
		claims["exp"].(float64) != float64(now.Add(2*time.Minute).Unix()) {
		t.Fatalf("claims = %v", claims)
	}
	b, _ := k.Assertion("svc-x", "https://paas.example.com", now)
	if b == a {
		t.Fatal("每个断言的 jti 应不同")
	}
}
