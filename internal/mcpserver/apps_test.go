package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func uiTools(app string) []ToolSpec {
	write := []string{"app:" + app + ":write"}
	return []ToolSpec{
		{Name: "opportunity_create", CapabilityID: app + ".opportunity.create", Kind: contract.KindMutation, Verb: contract.VerbCreate, Object: "opportunity",
			Title: "新建商机", Description: "新建一条商机", Input: objSchema, Output: outSchema,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierCore, Scopes: write},
		{Name: "opportunity_update", CapabilityID: app + ".opportunity.update", Kind: contract.KindMutation, Verb: contract.VerbUpdate, Object: "opportunity",
			Title: "修改商机", Description: "修改商机", Input: objSchema, Output: outSchema,
			Risk: contract.RiskHigh, Confirm: contract.ConfirmNone, Tier: contract.TierCore, Scopes: write},
		{Name: "approval_decide", CapabilityID: app + ".approval.decide", Kind: contract.KindMutation, Verb: contract.VerbAction,
			Title: "审批", Description: "处理审批任务", Input: objSchema, Output: outSchema,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierCore, Scopes: write},
	}
}

type fakeUIPages struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeUIPages) UIPage(_ context.Context, app, name string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, app+"/"+name)
	f.mu.Unlock()
	if name == "approval_decide" {
		return "", contract.Errorf(contract.CodeUnavailable, "页面未构建")
	}
	return "<!doctype html><title>" + name + "</title>", nil
}

func uiMeta(withUI bool) map[string]any {
	caps := map[string]any{}
	if withUI {
		caps["extensions"] = map[string]any{"io.modelcontextprotocol/ui": map[string]any{"mimeTypes": []string{mimeMCPApp}}}
	}
	return map[string]any{
		"io.modelcontextprotocol/protocolVersion":    v2026,
		"io.modelcontextprotocol/clientCapabilities": caps,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "raw", "version": "1"},
	}
}

// uiRefs 返回 tools/list 中带 _meta.ui.resourceUri 的工具名 → URI。
func uiRefs(t *testing.T, e *env, path string, withUI bool) map[string]string {
	t.Helper()
	r := e.raw(t, path, "t-read", v2026, "tools/list", map[string]any{"_meta": uiMeta(withUI)}, nil)
	res, ok := r.rpc["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/list: %s", r.body)
	}
	out := map[string]string{}
	for _, x := range res["tools"].([]any) {
		tool := x.(map[string]any)
		if m, ok := tool["_meta"].(map[string]any); ok {
			if u, ok := m["ui"].(map[string]any); ok {
				out[tool["name"].(string)] = u["resourceUri"].(string)
			}
		}
	}
	return out
}

func TestMCPApps_ToolUIReferences(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.UIPages = &fakeUIPages{} })
	got := uiRefs(t, e, "/mcp/apps/ui", true)
	want := map[string]string{
		"opportunity_create": "ui://ui/opportunity_create", // create
		"opportunity_win":    "ui://ui/opportunity_win",    // 流转
		"approval_decide":    "ui://ui/approval_decide",    // approvalDecideConfirm = none
	}
	if len(got) != len(want) {
		t.Fatalf("ui refs = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q", k, got[k])
		}
	}
	// 客户端未声明扩展：按普通工具返回（同一用户，缓存键区分）
	if got := uiRefs(t, e, "/mcp/apps/ui", false); len(got) != 0 {
		t.Fatalf("no-ui client got %v", got)
	}
	// write_confirm 阶段：所有写操作都要确认，不提供 UI
	if got := uiRefs(t, e, "/mcp/apps/uic", true); len(got) != 0 {
		t.Fatalf("write_confirm got %v", got)
	}
	// approvalDecideConfirm = human（默认）：审批不提供 UI
	if got := uiRefs(t, e, "/mcp/apps/uid", true); got["approval_decide"] != "" || got["opportunity_create"] == "" {
		t.Fatalf("uid got %v", got)
	}
	// 平台端点不提供
	if got := uiRefs(t, e, "/mcp/platform", true); len(got) != 0 {
		t.Fatalf("platform got %v", got)
	}
}

func TestMCPApps_DisabledWithoutUIPages(t *testing.T) {
	e := newEnv(t)
	if got := uiRefs(t, e, "/mcp/apps/ui", true); len(got) != 0 {
		t.Fatalf("ui refs = %v", got)
	}
	r := e.raw(t, "/mcp/apps/ui", "t-read", v2026, "server/discover", nil, nil)
	if strings.Contains(r.body, "io.modelcontextprotocol/ui") {
		t.Fatalf("discover = %s", r.body)
	}
}

func TestMCPApps_DiscoverDeclaresExtension(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.UIPages = &fakeUIPages{} })
	r := e.raw(t, "/mcp/apps/ui", "t-read", v2026, "server/discover", nil, nil)
	caps, _ := json.Marshal(r.rpc["result"].(map[string]any)["capabilities"])
	if !strings.Contains(string(caps), `"io.modelcontextprotocol/ui"`) {
		t.Fatalf("app discover = %s", caps)
	}
	r = e.raw(t, "/mcp/platform", "t-read", v2026, "server/discover", nil, nil)
	if strings.Contains(r.body, "io.modelcontextprotocol/ui") {
		t.Fatalf("platform discover = %s", r.body)
	}
}

func TestMCPApps_UIResources(t *testing.T) {
	pages := &fakeUIPages{}
	e := newEnv(t, func(o *Options) { o.UIPages = pages })
	r := e.raw(t, "/mcp/apps/ui", "t-read", v2026, "resources/list", map[string]any{"_meta": uiMeta(true)}, nil)
	var uis []map[string]any
	for _, x := range r.rpc["result"].(map[string]any)["resources"].([]any) {
		if m := x.(map[string]any); strings.HasPrefix(m["uri"].(string), "ui://") {
			uis = append(uis, m)
		}
	}
	if len(uis) != 3 || uis[0]["mimeType"] != mimeMCPApp {
		t.Fatalf("ui resources = %v", uis)
	}
	// 不声明扩展时不列出
	r = e.raw(t, "/mcp/apps/ui", "t-read", v2026, "resources/list", map[string]any{"_meta": uiMeta(false)}, nil)
	if strings.Contains(r.body, "ui://") {
		t.Fatalf("no-ui resources/list = %s", r.body)
	}
	// 读取
	uri := "ui://ui/opportunity_create"
	r = e.raw(t, "/mcp/apps/ui", "t-read", v2026, "resources/read", map[string]any{"uri": uri, "_meta": uiMeta(true)}, map[string]string{"Mcp-Name": uri})
	res, ok := r.rpc["result"].(map[string]any)
	if !ok {
		t.Fatalf("read: %s", r.body)
	}
	c := res["contents"].([]any)[0].(map[string]any)
	if c["mimeType"] != mimeMCPApp || c["text"] != "<!doctype html><title>opportunity_create</title>" || c["uri"] != uri {
		t.Fatalf("contents = %v", c)
	}
	pages.mu.Lock()
	if len(pages.calls) != 1 || pages.calls[0] != "ui/opportunity_create" {
		t.Fatalf("UIPage calls = %v", pages.calls)
	}
	pages.mu.Unlock()
	// 页面源出错：-32603
	uri = "ui://ui/approval_decide"
	r = e.raw(t, "/mcp/apps/ui", "t-read", v2026, "resources/read", map[string]any{"uri": uri, "_meta": uiMeta(true)}, map[string]string{"Mcp-Name": uri})
	if r.rpc["error"] == nil || r.rpc["error"].(map[string]any)["code"] != float64(-32603) {
		t.Fatalf("broken page: %s", r.body)
	}
	// 不提供 UI 的能力：资源不存在
	uri = "ui://ui/opportunity_update"
	r = e.raw(t, "/mcp/apps/ui", "t-read", v2026, "resources/read", map[string]any{"uri": uri, "_meta": uiMeta(true)}, map[string]string{"Mcp-Name": uri})
	if r.rpc["error"] == nil || r.rpc["error"].(map[string]any)["code"] != float64(-32602) {
		t.Fatalf("no-ui tool: %s", r.body)
	}
}

func TestPeekRequest_ClientDeclaresUI(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.UIPages = &fakeUIPages{} })
	// 2025-11-25 无状态请求没有逐请求的客户端能力：不带 UI
	r := e.raw(t, "/mcp/apps/ui", "t-read", v2025, "tools/list", nil, nil)
	if strings.Contains(r.body, "ui://") {
		t.Fatalf("2025 tools/list = %s", r.body)
	}
}

func TestMCPApps_UIResourceRequiresBaseScope(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.UIPages = &fakeUIPages{} })
	uri := "ui://crm/opportunity_win"
	r := e.raw(t, "/mcp/apps/crm", "t-min", v2026, "resources/read", map[string]any{"uri": uri, "_meta": uiMeta(true)}, map[string]string{"Mcp-Name": uri})
	if r.status != 403 || !strings.Contains(r.header.Get("WWW-Authenticate"), `scope="app:crm:read"`) {
		t.Fatalf("%d %q", r.status, r.header.Get("WWW-Authenticate"))
	}
}
