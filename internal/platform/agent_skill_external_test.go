package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计第十轮 H1 复核：Skill 外部资料消息只用于本次请求，不进入检查点/不重复追加；撤回后下一回合不再出现。
func TestAgentSkillExternalPromptNotPersistedOrRepeated(t *testing.T) {
	infos := []AgentToolInfo{
		agentToolInfo("platform.agent.task.list", "我的任务", contract.KindQuery),
		agentToolInfo("crm.contract.get", "读取合同", contract.KindQuery),
	}
	cat := &agentFakeCatalog{infos: infos}
	e := newTestEnv(t, func(d *Deps) { d.Catalog = cat })
	ctx := context.Background()
	user := e.seedUser(t, uniq("skill_ext_u"))
	conv := e.seedAgentConversation(t, user)
	skillName := uniq("contract-ext")
	spec := skillYAMLWithCaps(e.env.APIGroup, skillName, "合同审核", []string{"crm.contract.get"})
	skillID := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": skillName, "spec": spec})["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": skillID, "subjectType": "user", "subjectId": user.String()})

	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-ls", AgentToolLoadSkill, `{"name":"`+skillName+`"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-get", "crm.contract.get", `{"id":"c1"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已完成"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(_ context.Context, _ *contract.Principal, capID string, _ json.RawMessage) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"cap": capID, "id": "c1"}}, nil
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
		in.Goal = "审核合同"
		in.AllowedCaps = []string{"platform.agent.task.list", "crm.contract.get"}
		in.Source = []string{SourceConsoleInput}
	})
	lease := e.svc.d.Now().Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	// Turn 1：load_skill（本回合无 external 消息）；Turn 2：读取合同（本回合恰好 1 条 external 消息）。
	if res, err := e.svc.AdvanceTask(ctx, task.ID); err != nil || res.Task.State != TaskRunning {
		t.Fatalf("Advance 1: state=%v err=%v", res.Task.State, err)
	}
	if res, err := e.svc.AdvanceTask(ctx, task.ID); err != nil || res.Task.State != TaskRunning {
		t.Fatalf("Advance 2: state=%v err=%v", res.Task.State, err)
	}
	extCount := func(req AgentModelRequest) (int, bool) {
		n, hasPrompt := 0, false
		for _, m := range req.Messages {
			if m.Role == AgentRoleExternal {
				n++
				for _, b := range m.Content {
					if strings.Contains(b.Text, "合同审核专家") {
						hasPrompt = true
					}
				}
			}
		}
		return n, hasPrompt
	}
	// req0（load 回合）无 external；req1（读取回合）恰好 1 条且含 prompt。
	if n, _ := extCount(model.request(t, 0)); n != 0 {
		t.Fatalf("加载回合不应有 external 消息: %d", n)
	}
	if n, hp := extCount(model.request(t, 1)); n != 1 || !hp {
		t.Fatalf("加载后回合应恰好 1 条 external 且含 prompt: n=%d hasPrompt=%v", n, hp)
	}
	// 检查点不得持久化 external（避免每回合重复追加/撤回后残留）。
	var cpText string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COALESCE(string_agg(messages::text, ''), '') FROM platform.agent_checkpoint WHERE task_id = $1`, task.ID).Scan(&cpText)
	})
	if strings.Contains(cpText, `"role": "external"`) || strings.Contains(cpText, `"role":"external"`) {
		t.Fatalf("检查点不应包含 external 消息: %s", cpText)
	}
	// Turn 2 之后撤回 Skill：Turn 3 不应再有 external 消息、系统提示不含 prompt、消息历史不含 prompt。
	e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": skillID})
	if res, err := e.svc.AdvanceTask(ctx, task.ID); err != nil || res.Task.State != TaskDone {
		t.Fatalf("Advance 3: state=%v err=%v", res.Task.State, err)
	}
	req2 := model.request(t, 2)
	if n, _ := extCount(req2); n != 0 {
		t.Fatalf("撤回后不应再有 external 消息: %d", n)
	}
	if strings.Contains(req2.System, "合同审核专家") {
		t.Fatalf("撤回后系统提示不应含 Skill prompt: %s", req2.System)
	}
	msgsJSON, _ := json.Marshal(req2.Messages)
	if strings.Contains(string(msgsJSON), "合同审核专家") {
		t.Fatalf("撤回后请求消息不应残留旧 Skill prompt: %s", msgsJSON)
	}
}
