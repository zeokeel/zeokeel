package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/web"
)

func mcpAppsSnapshot(t *testing.T) *registry.Snapshot {
	t.Helper()
	h := func(context.Context, *contract.Call) (*contract.Result, error) { return &contract.Result{}, nil }
	spec := func(id string, verb contract.Verb) contract.CapabilitySpec {
		return contract.CapabilitySpec{ID: id, Scope: contract.ScopeApp, App: "crm", Kind: contract.KindMutation, Verb: verb,
			Title: "标题 " + id, Description: "说明",
			Input:    json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","title":"名称"},"idempotency_key":{"type":"string"}},"additionalProperties":false}`),
			Output:   json.RawMessage(`{"type":"object"}`),
			Examples: []contract.Example{{Title: "示例", Input: json.RawMessage(`{"name":"x"}`)}},
			Risk:     contract.RiskMedium, Idempotent: true, Tier: contract.TierCore, Expose: contract.Exposure{MCP: true, UI: true}, Handler: h,
			Scopes: []string{"app:crm:write"}}
	}
	ps, err := registry.BuildPlatformSet(nil)
	if err != nil {
		t.Fatal(err)
	}
	as, err := registry.BuildAppSet(registry.AppCapabilities{App: "crm", SnapshotNo: 3, Specs: []contract.CapabilitySpec{
		spec("crm.customer.create", contract.VerbCreate), spec("crm.approval.decide", contract.VerbOther)}})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := registry.NewSnapshot(ps, as)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func pageConfig(t *testing.T, html string) map[string]any {
	t.Helper()
	const open = `id="zeokeel-mcp-app">`
	i := strings.Index(html, open)
	if i < 0 {
		t.Fatalf("缺少页面配置: %s", html)
	}
	rest := html[i+len(open):]
	var cfg map[string]any
	if err := json.Unmarshal([]byte(rest[:strings.Index(rest, "</script>")]), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// MCP Apps（第 12.8 节）：ui://<app>/<工具名> 的页面配置取自注册表快照中的能力（输入 Schema、标题），不含记录数据与令牌。
func TestMCPUIPages(t *testing.T) {
	snap := mcpAppsSnapshot(t)
	app, err := web.LoadMCPApp(fstest.MapFS{"mcpapp.js": {Data: []byte(`/*js*/`)}})
	if err != nil {
		t.Fatal(err)
	}
	pages := mcpUIPages{snapshot: func() *registry.Snapshot { return snap }, app: app}
	ctx := t.Context()
	create, _ := snap.ToolName("crm", "crm.customer.create")
	html, err := pages.UIPage(ctx, "crm", create)
	if err != nil {
		t.Fatal(err)
	}
	cfg := pageConfig(t, html)
	if cfg["app"] != "crm" || cfg["tool"] != create || cfg["capability"] != "crm.customer.create" || cfg["kind"] != "form" ||
		cfg["title"] != "标题 crm.customer.create" || cfg["inputSchema"].(map[string]any)["type"] != "object" {
		t.Fatalf("配置: %v", cfg)
	}
	if !strings.Contains(html, "/*js*/") || !strings.Contains(html, "<title>标题 crm.customer.create</title>") {
		t.Fatalf("页面: %s", html)
	}
	decide, _ := snap.ToolName("crm", "crm.approval.decide")
	html, err = pages.UIPage(ctx, "crm", decide)
	if err != nil {
		t.Fatal(err)
	}
	if cfg := pageConfig(t, html); cfg["kind"] != "approval" {
		t.Fatalf("审批卡片: %v", cfg)
	}
	if _, err := pages.UIPage(ctx, "crm", "no_such_tool"); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不存在的工具: %v", err)
	}
	if _, err := pages.UIPage(ctx, "hr", create); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不存在的应用: %v", err)
	}
}

// 未构建 MCP Apps 页面时不提供 UIPages（mcpserver 据此不声明扩展）。
func TestNewMCPUIPages(t *testing.T) {
	if p := newMCPUIPages(fstest.MapFS{".keep": {}}, nil); p != nil {
		t.Fatal("未构建时应为 nil")
	}
	if p := newMCPUIPages(fstest.MapFS{"mcpapp.js": {Data: []byte(`x`)}}, func() *registry.Snapshot { return nil }); p == nil {
		t.Fatal("构建后应提供")
	}
}
