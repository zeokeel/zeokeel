package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// nativeSearchModel 是支持模型自带联网搜索的假模型（ADR-477）。
type nativeSearchModel struct{ *agentFakeModel }

func (nativeSearchModel) SupportsModelWebSearch(context.Context, string) bool { return true }

func serverToolBlock(raw string) AgentContentBlock {
	return AgentContentBlock{Type: AgentBlockServerTool, Raw: json.RawMessage(raw)}
}

// 模型自带搜索：管理员选 "模型自带搜索" 后，请求带 WebSearch、不再下发客户端 web_search；
// 模型暂停（pause_turn）时原样回传继续；每次成功搜索按次计量一行、写审计与步骤事件，任务标记外部内容。
func TestAgentNativeWebSearchRuntime(t *testing.T) {
	e := newAgentWebEnv(t)
	ctx := context.Background()
	e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{"search": map[string]any{"enabled": true, "provider": "model", "maxUses": 3}})
	view := e.mustInvoke(t, e.admin, "platform.assistant.web.get", map[string]any{})
	if !strings.Contains(mustMarshalString(t, view), `"maxUses":3`) || !strings.Contains(mustMarshalString(t, view), `"ready":true`) {
		t.Fatalf("设置视图: %s", mustMarshalString(t, view))
	}
	fake := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return &AgentModelResponse{StopReason: "pause_turn", Usage: AgentUsage{InputTokens: 10, OutputTokens: 5}, Content: []AgentContentBlock{
				serverToolBlock(`{"type":"server_tool_use","id":"srv1","name":"web_search","input":{"query":"差旅住宿标准"}}`),
				serverToolBlock(`{"type":"web_search_tool_result","tool_use_id":"srv1","content":[{"type":"web_search_result","title":"差旅标准 2026","url":"https://intra.example/policy"}]}`),
				serverToolBlock(`{"type":"server_tool_use","id":"srv2","name":"web_search","input":{"query":"一线城市"}}`),
			}}, nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return &AgentModelResponse{StopReason: "end_turn", Usage: AgentUsage{InputTokens: 10, OutputTokens: 5}, Content: []AgentContentBlock{
				serverToolBlock(`{"type":"web_search_tool_result","tool_use_id":"srv2","content":[{"type":"web_search_result","title":"一线城市名单","url":"https://intra.example/cities"}]}`),
				{Type: AgentBlockText, Text: "一线城市住宿标准为 500 元。"},
			}}, nil
		},
	}}
	inv := &agentFakeInvoker{}
	task, cat := agentRuntimeSetup(t, e, nil, fake, inv, func(in *CreateTaskInput) { in.Goal = "查一下差旅住宿标准" })
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: nativeSearchModel{fake}, Invoker: inv, Tools: cat})
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	req0 := fake.request(t, 0)
	if req0.WebSearch == nil || req0.WebSearch.MaxUses != 3 || slices.Contains(agentToolNames(req0.Tools), AgentToolWebSearch) || !strings.Contains(req0.System, "模型自带的联网搜索") {
		t.Fatalf("请求应带模型自带搜索且不下发客户端 web_search: %+v / %v", req0.WebSearch, agentToolNames(req0.Tools))
	}
	req1 := fake.request(t, 1)
	last := req1.Messages[len(req1.Messages)-1]
	if last.Role != AgentRoleAssistant || !strings.Contains(agentHistoryJSON(t, last), "srv2") {
		t.Fatalf("pause_turn 后应把暂停的回复原样作为最后一条 assistant 消息继续: %s", agentHistoryJSON(t, last))
	}
	cur, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.State != TaskDone || cur.Origin != TaskOriginAutonomous || !slices.Contains(cur.Source, SourceBrowserPage) {
		t.Fatalf("任务应完成并标记外部内容: state=%s origin=%s source=%v", cur.State, cur.Origin, cur.Source)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE task_id = $1 AND purpose = 'web_search' AND model_id = 'web_search:model' AND settled AND cost = 0`, task.ID); n != 2 {
		t.Fatalf("两次搜索应各计量一行: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.web.search' AND user_id = $1 AND args->>'provider' = 'model'`, task.UserID); n != 2 {
		t.Fatalf("搜索审计: %d", n)
	}
	var queries []string
	for _, ev := range agentEventsOfType(mustEvents(t, e, task.ID), TaskEventToolResult) {
		if w, ok := mustEventPayload(t, ev)["web"].(map[string]any); ok && w["kind"] == "search" && w["native"] == true {
			queries = append(queries, w["query"].(string))
		}
	}
	if !slices.Equal(queries, []string{"差旅住宿标准", "一线城市"}) {
		t.Fatalf("搜索步骤事件: %v", queries)
	}
}

// 模型不支持（OpenAI 兼容协议）时不带模型自带搜索，也不下发客户端 web_search。
func TestAgentNativeWebSearchUnsupportedModel(t *testing.T) {
	e := newAgentWebEnv(t)
	ctx := context.Background()
	e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{"search": map[string]any{"enabled": true, "provider": "model"}})
	fake := &agentFakeModel{}
	task, _ := agentRuntimeSetup(t, e, nil, fake, &agentFakeInvoker{})
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	req0 := fake.request(t, 0)
	if req0.WebSearch != nil || slices.Contains(agentToolNames(req0.Tools), AgentToolWebSearch) || strings.Contains(req0.System, "web_search") {
		t.Fatalf("不支持的模型不应带搜索: %+v / %v", req0.WebSearch, agentToolNames(req0.Tools))
	}
}
