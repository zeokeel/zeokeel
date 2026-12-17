package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeApps 是聚合端点的应用列表（规格第 10.10.2 节）。
type fakeApps struct {
	mu    sync.Mutex
	apps  []string
	err   error
	users []string
}

func (f *fakeApps) MCPApps(_ context.Context, p *contract.Principal) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users = append(f.users, p.UserID.String())
	return f.apps, f.err
}

// aggRegistry 在 fakeRegistry 上增加 "off" 阶段的应用与出错的应用。
type aggRegistry struct{ *fakeRegistry }

func (a aggRegistry) Endpoint(ctx context.Context, p *contract.Principal, app string) (*EndpointView, error) {
	switch app {
	case "off":
		return &EndpointView{Tools: crmTools("off"), Stage: StageOff, SnapshotNo: 3}, nil
	case "broken":
		return nil, contract.Errorf(contract.CodeUnavailable, "数据库不可用")
	}
	return a.fakeRegistry.Endpoint(ctx, p, app)
}

func newAggEnv(t *testing.T, apps *fakeApps) *env {
	t.Helper()
	var e *env
	e = newEnv(t, func(o *Options) {
		o.Registry = aggRegistry{o.Registry.(*fakeRegistry)}
		if apps != nil {
			o.Apps = apps
		}
	})
	return e
}

type catalogList struct {
	Tools []struct {
		Name, Title, Summary, Kind, Risk, Description string
	}
	NotFound []string
}

func callCatalog(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (*mcp.CallToolResult, catalogList) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var out catalogList
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &out)
	}
	return res, out
}

func namesOf(l catalogList) []string {
	var out []string
	for _, t := range l.Tools {
		out = append(out, t.Name)
	}
	return out
}

func TestAggregate_ToolsListOnlyCatalog(t *testing.T) {
	e := newAggEnv(t, &fakeApps{apps: []string{"crm", "ro"}})
	for _, v := range []string{v2026, v2025} {
		cs := e.connect(t, "/mcp", "t-read", v, nil)
		lt, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := toolNames(lt.Tools); !slices.Equal(got, []string{"catalog_describe", "catalog_invoke", "catalog_search"}) {
			t.Fatalf("%s: tools = %v", v, got)
		}
		if got := e.tokens.lastResource(); got != publicURL+"/mcp" {
			t.Fatalf("audience = %q", got)
		}
	}
	// 聚合端点不提供 resources、prompts
	cs := e.connect(t, "/mcp", "t-read", v2026, nil)
	if lp, err := cs.ListPrompts(t.Context(), nil); err == nil && len(lp.Prompts) > 0 {
		t.Errorf("aggregate endpoint lists prompts: %v", lp.Prompts)
	}
	if lr, err := cs.ListResources(t.Context(), nil); err == nil && len(lr.Resources) > 0 {
		t.Errorf("aggregate endpoint lists resources: %v", lr.Resources)
	}
	if lr, err := cs.ListResourceTemplates(t.Context(), nil); err == nil && len(lr.ResourceTemplates) > 0 {
		t.Errorf("aggregate endpoint lists resource templates: %v", lr.ResourceTemplates)
	}
}

func TestAggregate_NotConfigured404(t *testing.T) {
	e := newAggEnv(t, nil)
	r := e.raw(t, "/mcp", "t-read", v2026, "tools/list", nil, nil)
	if r.status != 404 {
		t.Fatalf("status = %d", r.status)
	}
}

func TestAggregate_Unauthenticated401(t *testing.T) {
	e := newAggEnv(t, &fakeApps{apps: []string{"crm"}})
	r := e.raw(t, "/mcp", "", v2026, "tools/list", nil, nil)
	want := `Bearer resource_metadata="https://paas.example.com/.well-known/oauth-protected-resource/mcp", scope="platform:read"`
	if r.status != 401 || r.header.Get("WWW-Authenticate") != want {
		t.Fatalf("%d %q", r.status, r.header.Get("WWW-Authenticate"))
	}
	r = e.raw(t, "/mcp", "bogus", v2026, "tools/list", nil, nil)
	if r.status != 401 || !strings.Contains(r.header.Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatalf("%d %q", r.status, r.header.Get("WWW-Authenticate"))
	}
}

func TestAggregate_SearchAcrossApps(t *testing.T) {
	apps := &fakeApps{apps: []string{"crm", "ro", "off", "gone"}}
	e := newAggEnv(t, apps)
	// 只有 offline_access 也能检索（不按 scope 裁剪）
	cs := e.connect(t, "/mcp", "t-min", v2026, nil)
	res, l := callCatalog(t, cs, "catalog_search", map[string]any{"query": "商机", "limit": 20})
	if res.IsError {
		t.Fatalf("search: %s", textOf(res))
	}
	got := namesOf(l)
	for _, want := range []string{"crm.opportunity.query", "crm.opportunity.win", "crm.opportunity.delete", "ro.opportunity.query"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	for _, n := range got {
		switch {
		case strings.HasPrefix(n, "off."):
			t.Errorf("stage off app listed: %s", n)
		case n == "ro.opportunity.win", n == "ro.opportunity.delete":
			t.Errorf("readonly app exposes mutation: %s", n)
		case strings.Contains(n, "secret"):
			t.Errorf("hidden capability listed: %s", n)
		}
	}
	// 平台能力也在目录中
	_, l = callCatalog(t, cs, "catalog_search", map[string]any{"query": "当前用户"})
	if !slices.Contains(namesOf(l), "platform.user.me") {
		t.Fatalf("platform capability missing: %v", namesOf(l))
	}
	if len(apps.users) == 0 || apps.users[0] != testUser.String() {
		t.Fatalf("lister principal = %v", apps.users)
	}
}

func TestAggregate_Describe(t *testing.T) {
	e := newAggEnv(t, &fakeApps{apps: []string{"crm", "ro"}})
	cs := e.connect(t, "/mcp", "t-read", v2026, nil)
	res, l := callCatalog(t, cs, "catalog_describe", map[string]any{
		"names": []string{"crm.opportunity.query", "ro.opportunity.win", "crm.secret.get", "opportunity_query"}})
	if res.IsError {
		t.Fatalf("describe: %s", textOf(res))
	}
	if !slices.Equal(namesOf(l), []string{"crm.opportunity.query"}) {
		t.Fatalf("tools = %v", namesOf(l))
	}
	if !slices.Equal(l.NotFound, []string{"ro.opportunity.win", "crm.secret.get", "opportunity_query"}) {
		t.Fatalf("notFound = %v", l.NotFound)
	}
	if strings.Contains(l.Tools[0].Description, "app://") {
		t.Fatalf("aggregate description must not reference app resources: %q", l.Tools[0].Description)
	}
}

func TestAggregate_Invoke(t *testing.T) {
	e := newAggEnv(t, &fakeApps{apps: []string{"crm", "ro"}})
	cs := e.connect(t, "/mcp", "t-write", v2026, nil)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "crm.opportunity.win", "arguments": map[string]any{"id": "9"}}})
	if err != nil || res.IsError {
		t.Fatalf("invoke: %v %s", err, textOf(res))
	}
	if c := e.reg.called(); c[len(c)-1] != "crm.opportunity.win" || e.reg.args[len(e.reg.args)-1] != `{"id":"9"}` {
		t.Fatalf("calls = %v %v", c, e.reg.args)
	}
	snap, _ := json.Marshal(res.Meta["com.example.paas/snapshot"])
	if string(snap) != `{"app":"crm","snapshot":42}` {
		t.Fatalf("_meta = %v", res.Meta)
	}
	// 结果未带快照号时取所属应用视图的快照号
	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "ro.opportunity.get", "arguments": map[string]any{"id": "missing"}}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), `"code":"not_found"`) {
		t.Fatalf("get missing: %v %s", err, textOf(res))
	}
	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "platform.user.me"}})
	if err != nil || res.IsError || !strings.Contains(textOf(res), testUser.String()) {
		t.Fatalf("platform: %v %s", err, textOf(res))
	}
	// 未找到、hidden、阶段不允许：-32602
	for _, name := range []string{"crm.secret.get", "ro.opportunity.win", "opportunity_win", "nope"} {
		_, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke", Arguments: map[string]any{"name": name}})
		var je *jsonrpc.Error
		if !errors.As(err, &je) || je.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	// 直接调用能力 ID 或端点工具名都不行
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_query"}); err == nil {
		t.Fatal("aggregate endpoint must only expose catalog tools")
	}
}

func TestAggregate_InvokeScope(t *testing.T) {
	e := newAggEnv(t, &fakeApps{apps: []string{"crm", "ro"}})
	cs := e.connect(t, "/mcp", "t-read", v2026, nil)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "crm.opportunity.win"}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), `"code":"insufficient_scope"`) || !strings.Contains(textOf(res), "app:crm:write") {
		t.Fatalf("%v %s", err, textOf(res))
	}
	// 只有 crm 写 scope 的令牌不能读 ro
	cs = e.connect(t, "/mcp", "t-other", v2026, nil)
	res, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "ro.opportunity.query"}})
	if !res.IsError || !strings.Contains(textOf(res), "app:ro:read") {
		t.Fatalf("ro with crm-only token: %s", textOf(res))
	}
	// 平台能力未声明 scope 之外的情况：user_me 需要 platform:read
	res, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "platform.user.me"}})
	if !res.IsError || !strings.Contains(textOf(res), "platform:read") {
		t.Fatalf("platform with app-only token: %s", textOf(res))
	}
	for _, c := range e.reg.called() {
		if c == "crm.opportunity.win" || c == "ro.opportunity.query" || c == "platform.user.me" {
			t.Fatalf("registry called despite insufficient scope: %v", e.reg.called())
		}
	}
}

func TestAggregate_Confirmation(t *testing.T) {
	e := newAggEnv(t, &fakeApps{apps: []string{"crm"}})
	cs := e.connect(t, "/mcp", "t-write", v2026, nil)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "crm.opportunity.confirm"}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), `"confirmUrl"`) {
		t.Fatalf("%v %s", err, textOf(res))
	}
	// MRTR 重试：已执行的确认返回结果，快照信息取自所属应用
	e.confs.set(&Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm",
		Status: ConfirmationExecuted, Result: &contract.Result{Value: map[string]any{"done": true}}})
	cs = e.connect(t, "/mcp", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	args := map[string]any{"name": "crm.opportunity.confirm", "arguments": map[string]any{}}
	first, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke", Arguments: args})
	if err != nil || !first.NeedsInput() {
		t.Fatalf("first: %v %+v", err, first)
	}
	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke", Arguments: args, RequestState: first.RequestState})
	if err != nil || res.IsError || !strings.Contains(textOf(res), `"done":true`) {
		t.Fatalf("retry: %v %s", err, textOf(res))
	}
	snap, _ := json.Marshal(res.Meta["com.example.paas/snapshot"])
	if string(snap) != `{"app":"crm","snapshot":41}` {
		t.Fatalf("_meta = %v", res.Meta)
	}
}

func TestAggregate_ListerAndViewErrors(t *testing.T) {
	e := newAggEnv(t, &fakeApps{err: contract.Errorf(contract.CodeUnavailable, "数据库不可用")})
	if r := e.raw(t, "/mcp", "t-read", v2026, "tools/list", nil, nil); r.status != 503 {
		t.Fatalf("lister error: status %d", r.status)
	}
	e = newAggEnv(t, &fakeApps{apps: []string{"crm", "broken"}})
	if r := e.raw(t, "/mcp", "t-read", v2026, "tools/list", nil, nil); r.status != 503 {
		t.Fatalf("view error: status %d", r.status)
	}
}
