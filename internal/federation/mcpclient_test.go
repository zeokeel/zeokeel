package federation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestListMCPToolsNormalizes(t *testing.T) {
	f := newFakeMCP(t,
		objSchemaTool("get_issue", "读取工单", readOnlyAnn()),
		objSchemaTool("delete_issue", "删除工单", nil))
	defs, err := listMCPTools(context.Background(), testDoer(t), f.URL(), credential{})
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 2 {
		t.Fatalf("工具数 %d", len(defs))
	}
	byName := map[string]ToolDef{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	g := byName["get_issue"]
	if g.Description != "读取工单" || g.Kind() != "query" {
		t.Fatalf("get_issue 定义错误: %+v", g)
	}
	if !strings.Contains(string(g.InputSchema), `"id"`) {
		t.Fatalf("inputSchema 丢失: %s", g.InputSchema)
	}
	if byName["delete_issue"].Kind() != "mutation" {
		t.Fatal("无注解的工具应为 mutation")
	}
	for _, a := range f.seenAuth() {
		if a != "" {
			t.Fatalf("type none 的服务不应带 Authorization: %q", a)
		}
	}
}

func TestListMCPToolsPaginatesUpToLimit(t *testing.T) {
	var tools []*mcp.Tool
	for i := 0; i < 5; i++ {
		tools = append(tools, objSchemaTool(fmt.Sprintf("t%d", i), "d", readOnlyAnn()))
	}
	f := newFakeMCP(t, tools...)
	defs, err := listMCPToolsLimit(context.Background(), testDoer(t), f.URL(), credential{}, 3)
	if err == nil || len(defs) != 0 {
		t.Fatalf("超过上限应报错，得到 %d 个、err=%v", len(defs), err)
	}
}

func TestCallMCPToolSendsOnlyExternalToken(t *testing.T) {
	f := newFakeMCP(t, objSchemaTool("get_issue", "读取", readOnlyAnn()))
	f.requireToken = "ext-token"
	res, err := callMCPTool(context.Background(), testDoer(t), f.URL(), bearer("ext-token"), "get_issue", json.RawMessage(`{"id":"A-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	text, structured := mcpResultContent(res)
	if !strings.Contains(text, `echo {"id":"A-1"}`) || !strings.Contains(text, "[image 内容已省略]") {
		t.Fatalf("文本内容错误: %q", text)
	}
	if structured == nil {
		t.Fatal("应带结构化内容")
	}
	for _, a := range f.seenAuth() {
		if a != "Bearer ext-token" {
			t.Fatalf("Authorization 应只为外部令牌: %q", a)
		}
	}
	for _, c := range f.cookies {
		if c != "" {
			t.Fatalf("不应带 Cookie: %q", c)
		}
	}
}

func TestCallMCPToolUnauthorized(t *testing.T) {
	f := newFakeMCP(t, objSchemaTool("get_issue", "读取", readOnlyAnn()))
	f.requireToken = "ext-token"
	if _, err := callMCPTool(context.Background(), testDoer(t), f.URL(), bearer("wrong"), "get_issue", json.RawMessage(`{}`)); err == nil {
		t.Fatal("令牌错误时应失败")
	}
}

// 内网 MCP 服务不需要出站白名单（第 16.6 节、ADR-027）。
func TestMCPLoopbackAllowedWithoutAllowlist(t *testing.T) {
	f := newFakeMCP(t, objSchemaTool("x", "d", nil))
	plain := testDoer(t)
	if _, err := listMCPTools(context.Background(), plain, f.URL(), credential{}); err != nil {
		t.Fatalf("回环地址的 MCP 服务应可访问：%v", err)
	}
}

func TestMCPAPIKeyHeader(t *testing.T) {
	f := newFakeMCP(t, objSchemaTool("get_issue", "读取", readOnlyAnn()))
	f.requireHeader = [2]string{"X-API-Key", "k1"}
	if _, err := listMCPTools(context.Background(), testDoer(t), f.URL(), credential{Key: "k1", In: "header", Name: "X-API-Key"}); err != nil {
		t.Fatal(err)
	}
	if _, err := listMCPTools(context.Background(), testDoer(t), f.URL(), credential{}); err == nil {
		t.Fatal("缺少 API key 应失败")
	}
}
