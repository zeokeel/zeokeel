package platform

import (
	"encoding/json"
	"testing"
)

// 模型自带联网搜索（ADR-477）：服务端工具块原样进入检查点（不当作要执行的工具调用），并能配对出每次搜索的查询词与结果。
func TestNormalizeAgentModelResponseKeepsServerBlocks(t *testing.T) {
	resp := &AgentModelResponse{Content: []AgentContentBlock{
		{Type: AgentBlockServerTool, Raw: json.RawMessage(`{"type":"server_tool_use","id":"srv1","name":"web_search","input":{"query":"上海天气"}}`)},
		{Type: AgentBlockServerTool, Raw: json.RawMessage(`{"type":"web_search_tool_result","tool_use_id":"srv1","content":[{"type":"web_search_result","title":"天气","url":"https://w.example/sh","page_age":"1 天"}]}`)},
		{Type: AgentBlockText, Text: "晴"},
	}}
	blocks, calls, text := normalizeAgentModelResponse(resp, 1)
	if len(calls) != 0 || text != "晴" || len(blocks) != 3 || blocks[0].Type != AgentBlockServerTool || len(blocks[1].Raw) == 0 {
		t.Fatalf("blocks=%+v calls=%v text=%q", blocks, calls, text)
	}
	got := agentServerWebSearches(blocks)
	if len(got) != 1 || got[0].ID != "srv1" || got[0].Query != "上海天气" || !got[0].OK || len(got[0].Sources) != 1 || got[0].Sources[0]["url"] != "https://w.example/sh" {
		t.Fatalf("搜索配对: %+v", got)
	}
}

func TestAgentServerWebSearchesErrorAndPending(t *testing.T) {
	blocks := []AgentContentBlock{
		{Type: AgentBlockServerTool, Raw: json.RawMessage(`{"type":"server_tool_use","id":"a","name":"web_search","input":{"query":"x"}}`)},
		{Type: AgentBlockServerTool, Raw: json.RawMessage(`{"type":"web_search_tool_result","tool_use_id":"a","content":{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}}`)},
		{Type: AgentBlockServerTool, Raw: json.RawMessage(`{"type":"server_tool_use","id":"b","name":"web_search","input":{"query":"y"}}`)},
	}
	got := agentServerWebSearches(blocks)
	if len(got) != 2 || got[0].OK || got[0].ErrorCode != "max_uses_exceeded" || got[1].ID != "b" || !got[1].Pending {
		t.Fatalf("错误与未返回结果: %+v", got)
	}
}

func TestWebSearchConfigModelProvider(t *testing.T) {
	c := WebSearchConfig{Enabled: true, Provider: webSearchProviderModel}
	if err := c.validate(); err != nil {
		t.Fatalf("模型自带搜索不需要地址: %v", err)
	}
	if !webSearchReady(c, false) {
		t.Fatal("模型自带搜索不需要 API Key")
	}
	if c.maxUses() != webSearchDefaultMaxUses {
		t.Fatalf("默认次数: %d", c.maxUses())
	}
	if err := (WebSearchConfig{Enabled: true, Provider: webSearchProviderModel, MaxUses: 99}).validate(); err == nil {
		t.Fatal("次数上限应校验")
	}
}

// 回复引用（ADR-481）：文本块的 citations 随块保留；按出现顺序、按网址去重整理为来源链接。
func TestAgentReplyCitations(t *testing.T) {
	resp := &AgentModelResponse{Content: []AgentContentBlock{
		{Type: AgentBlockText, Text: "上海今天晴，", Citations: json.RawMessage(`[{"type":"web_search_result_location","url":"https://w.example/sh","title":"上海天气","cited_text":"晴"}]`)},
		{Type: AgentBlockText, Text: "气温 8 度。", Citations: json.RawMessage(`[{"type":"web_search_result_location","url":"https://w.example/sh","title":"上海天气"},{"type":"web_search_result_location","url":"https://b.example/t"},{"type":"char_location","document_index":0},{"type":"web_search_result_location","url":"javascript:alert(1)"}]`)},
		{Type: AgentBlockText, Text: "完"},
	}}
	blocks, _, text := normalizeAgentModelResponse(resp, 1)
	if text != "上海今天晴，气温 8 度。完" || len(blocks) != 3 || len(blocks[0].Citations) == 0 {
		t.Fatalf("blocks=%+v text=%q", blocks, text)
	}
	got := agentReplyCitations(blocks)
	if len(got) != 2 || got[0]["url"] != "https://w.example/sh" || got[0]["title"] != "上海天气" ||
		got[1]["url"] != "https://b.example/t" || got[1]["title"] != "b.example" {
		t.Fatalf("引用来源: %+v", got)
	}
	if agentReplyCitations([]AgentContentBlock{{Type: AgentBlockText, Text: "x"}}) != nil {
		t.Fatal("没有引用时应为 nil")
	}
}
