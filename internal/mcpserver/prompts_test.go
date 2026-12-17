package mcpserver

import (
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func crmPrompts() []PromptSpec {
	return []PromptSpec{
		{Name: "weekly_report", Title: "销售周报", Description: "汇总我负责的商机本周进展",
			Arguments: []PromptArgument{{Name: "week", Description: "周的起始日期 YYYY-MM-DD"}, {Name: "owner", Description: "负责人", Required: true}},
			Messages: []PromptMessage{
				{Role: "user", Text: "使用 opportunity_query 查询 {{owner}} 负责且本周（从 {{week}} 开始）有更新的商机。保留 {{unknown}}。"},
				{Role: "assistant", Text: "好的"},
			}},
	}
}

func TestPrompts_List(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	lp, err := cs.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(lp.Prompts) != 1 {
		t.Fatalf("prompts = %v", lp.Prompts)
	}
	p := lp.Prompts[0]
	if p.Name != "weekly_report" || p.Title != "销售周报" || p.Description != "汇总我负责的商机本周进展" || len(p.Arguments) != 2 ||
		p.Arguments[0].Name != "week" || p.Arguments[0].Required || !p.Arguments[1].Required {
		t.Fatalf("prompt = %+v", p)
	}
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "prompts/list", nil, nil)
	res := r.rpc["result"].(map[string]any)
	if res["cacheScope"] != "private" || res["ttlMs"] != float64(60000) {
		t.Fatalf("prompts/list cache = %v", res)
	}
	// 没有提示词的端点返回空列表
	cs = e.connect(t, "/mcp/platform", "t-read", v2026, nil)
	if lp, err := cs.ListPrompts(t.Context(), nil); err != nil || len(lp.Prompts) != 0 {
		t.Fatalf("platform prompts = %v %v", lp, err)
	}
}

func TestPrompts_Get(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	gp, err := cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "weekly_report", Arguments: map[string]string{"owner": "张三", "week": "2026-12-07"}})
	if err != nil {
		t.Fatal(err)
	}
	if gp.Description != "汇总我负责的商机本周进展" || len(gp.Messages) != 2 {
		t.Fatalf("result = %+v", gp)
	}
	txt := gp.Messages[0].Content.(*mcp.TextContent).Text
	if txt != "使用 opportunity_query 查询 张三 负责且本周（从 2026-12-07 开始）有更新的商机。保留 {{unknown}}。" || gp.Messages[0].Role != "user" {
		t.Fatalf("text = %q", txt)
	}
	if gp.Messages[1].Role != "assistant" {
		t.Fatalf("role = %q", gp.Messages[1].Role)
	}
	// 可选参数缺省时替换为空
	gp, err = cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "weekly_report", Arguments: map[string]string{"owner": "李四"}})
	if err != nil || !strings.Contains(gp.Messages[0].Content.(*mcp.TextContent).Text, "（从  开始）") {
		t.Fatalf("optional: %v %v", gp, err)
	}
	// 必填参数缺失、未知参数、未知提示词：-32602
	for _, p := range []*mcp.GetPromptParams{
		{Name: "weekly_report"},
		{Name: "weekly_report", Arguments: map[string]string{"owner": "x", "bogus": "y"}},
		{Name: "nope"},
	} {
		_, err := cs.GetPrompt(t.Context(), p)
		var je *jsonrpc.Error
		if !errors.As(err, &je) || je.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("%+v: err = %v", p, err)
		}
	}
}
