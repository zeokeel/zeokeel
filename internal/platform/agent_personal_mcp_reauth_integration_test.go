package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// reauthPersonalMCP 的调用一律返回 "需要重新授权"（federation.errPersonalReauth 的结构，ADR-380）。
type reauthPersonalMCP struct {
	owner  uuid.UUID
	server uuid.UUID
}

func (f *reauthPersonalMCP) PersonalTools(_ context.Context, userID, _ uuid.UUID) ([]AgentPersonalMCPTool, error) {
	if userID != f.owner {
		return nil, nil
	}
	return []AgentPersonalMCPTool{{ServerID: f.server, Connection: "工单系统", Name: "mcp__jira__get_issue", Tool: "get_issue", ReadOnly: true}}, nil
}

func (f *reauthPersonalMCP) CallPersonalTool(context.Context, uuid.UUID, string, string, uuid.UUID, string, json.RawMessage) (*AgentPersonalMCPResult, error) {
	e := contract.Errorf(contract.CodeForbidden, "「工单系统」的授权已过期，需要你重新授权")
	link := "/me/mcp-connections?reauthorize=" + f.server.String()
	e.Details = map[string]any{"reauthorize": true, "connectionId": f.server.String(), "connection": "工单系统", "connectUrl": link}
	return nil, e
}

// 授权过期：工具结果是可识别的 reauth_required，时间线事件带 reauth 与 connectUrl（前端据此显示重新授权入口）。
func TestAgentPersonalMCPReauthRequired(t *testing.T) {
	fake := &reauthPersonalMCP{server: uuid.New()}
	e := newTestEnv(t, func(d *Deps) { d.PersonalMCP = fake })
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("m1", "mcp__jira__get_issue", `{}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("工单系统的授权过期了，请先重新授权。"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "查工单" })
	fake.owner = task.UserID
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	req1 := model.request(t, 1)
	s := agentHistoryJSON(t, req1.Messages[len(req1.Messages)-1])
	if !strings.Contains(s, "reauth_required") || !strings.Contains(s, "重新授权") {
		t.Fatalf("模型应收到 reauth_required：%s", s)
	}
	link := "/me/mcp-connections?reauthorize=" + fake.server.String()
	var result map[string]any
	for _, ev := range mustEvents(t, e, task.ID) {
		if pl := mustEventPayload(t, ev); ev.Type == TaskEventToolResult && pl["callId"] == "m1" {
			result = pl
		}
	}
	if result == nil || result["ok"] != false || result["connectUrl"] != link {
		t.Fatalf("结果事件应带重新授权地址：%v", result)
	}
	ra, _ := result["reauth"].(map[string]any)
	if ra["kind"] != "mcp" || ra["connectionId"] != fake.server.String() || ra["connection"] != "工单系统" || ra["url"] != link {
		t.Fatalf("结果事件应带 reauth 结构：%v", result["reauth"])
	}
}

// 登录授权相关能力：员工本人自助（已登录即可）。
func TestPersonalMCPOAuthCapsLoggedIn(t *testing.T) {
	for _, id := range []string{"platform.federation.mine.connect", "platform.federation.mine.reauthorize",
		"platform.federation.mine.auth.finish", "platform.federation.mine.auth.status", "platform.federation.mine.auth.cancel"} {
		if RequirementFor(id) != RequireLoggedIn {
			t.Errorf("%s 授权要求 = %v，want RequireLoggedIn", id, RequirementFor(id))
		}
	}
}
