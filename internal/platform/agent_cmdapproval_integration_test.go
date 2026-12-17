package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// egressShell 返回一个按命令判定是否出网的 shell：命令含 curl/wget/pip install 视为访问了外部网站（ADR-241）。
func egressShell() *agentHookShell {
	sh := &agentHookShell{}
	sh.hook = func(_ context.Context, _ *Task) (*AgentShellResult, error) {
		sh.mu.Lock()
		cmd := sh.cmds[len(sh.cmds)-1]
		sh.mu.Unlock()
		net := strings.Contains(cmd, "curl") || strings.Contains(cmd, "wget") || strings.Contains(cmd, "pip install")
		if strings.Contains(cmd, "pip install") {
			// 走查 B1/U4：pip 下载超时被杀（exit 137），但已经访问过 pypi.org
			return &AgentShellResult{ExitCode: 137, Stderr: "Killed", Egress: true}, nil
		}
		return &AgentShellResult{ExitCode: 0, Stdout: "ok", Egress: net}, nil
	}
	return sh
}

func bashStep(id, cmd string) func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
	return func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock(id, "bash", string(b))), nil
	}
}

func textStep(text string) func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
	return func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
		return agentTextResponse(text), nil
	}
}

// 试用环境实测场景（ADR-241）：python 计算写文件、cat 文件、查 node 版本——都没有出网，不标记、不弹审批，一次跑完。
func TestAgentRuntimeLocalCommandsNotTainted(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		bashStep("b1", `cd /mnt/workspace && python3 -c "print(sum(range(1,101)))" > sum.txt`),
		bashStep("b2", "cd /mnt/workspace && ls -l sum.txt && cat sum.txt"),
		bashStep("b3", "node --version"),
		textStep("1 到 100 的和是 5050，已写入 sum.txt；node 版本 v22"),
	}}
	inv := &agentFakeInvoker{}
	sh := egressShell()
	task, cat := agentRuntimeSetup(t, e, nil, model, inv, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone || sh.count() != 3 {
		t.Fatalf("三条本地命令应直接执行并完成：state=%s 执行 %d 条", res.Task.State, sh.count())
	}
	if res.Task.Origin != TaskOriginUserDirective || len(res.Task.Source) != 1 {
		t.Fatalf("没有外部内容不应标记：origin=%s source=%v", res.Task.Origin, res.Task.Source)
	}
	evs, _ := e.svc.ListTaskEvents(context.Background(), task.ID, 0, 300)
	if n := len(agentEventsOfType(evs, TaskEventOriginChanged)); n != 0 {
		t.Fatalf("不应写 origin_changed：%d", n)
	}
}

// 走查 U4（ADR-364）：联网命令（pip install）失败一次后，本地只读命令（python3 -c "import docx"、ls、cat）
// 直接执行，不再逐条要员工确认；会执行脚本 / 写文件的命令仍先问员工。
func TestAgentRuntimeReadOnlyCommandsAfterEgressNoApproval(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		bashStep("b1", "pip install python-docx"),
		bashStep("b2", `python3 -c "import docx"`),
		bashStep("b3", "cd /mnt/workspace && ls -l && cat notes.txt"),
		bashStep("b4", "python3 make_doc.py"),
		textStep("完成"),
	}}
	inv := &agentFakeInvoker{}
	sh := egressShell()
	task, cat := agentRuntimeSetup(t, e, nil, model, inv, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if sh.count() != 3 {
		t.Fatalf("pip 之后的两条只读命令应直接执行（共 3 条），实际执行 %d 条：%v", sh.count(), sh.cmds)
	}
	if res.Task.State != TaskWaitingUser || res.Task.WaitingFor == nil ||
		res.Task.WaitingFor.ID != agentBashApprovePrefix+agentCommandHash("python3 make_doc.py") {
		t.Fatalf("执行脚本的命令仍应先问员工：state=%s waiting=%+v", res.Task.State, res.Task.WaitingFor)
	}
}

// curl 外部网站后再执行命令：弹命令审批（三选一）；「本次对话内都允许」写入会话规则，之后同一对话的命令不再询问，
// 但能力写操作仍按 autonomous 走确认；撤销规则后重新询问。
func TestAgentRuntimeCommandApprovalSessionRule(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		bashStep("b1", "curl -s https://example.com -o page.html"),
		bashStep("b2", "python3 parse.py page.html"),
		// 员工回答后模型继续下一步（被询问的那条由模型按回答重新决定）
		bashStep("b3", "python3 summarize.py page.html"),
		bashStep("b4", "node build.js"),
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("u1", "crm_customer_update", `{"id":1}`)), nil
		},
		textStep("完成"),
	}}
	inv := &agentFakeInvoker{}
	sh := egressShell()
	tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
	task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{contract.AgentAllCaps}
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Shell: sh})
	ctx := context.Background()
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskWaitingUser || sh.count() != 1 {
		t.Fatalf("curl 之后的命令应先问员工：state=%s 执行 %d 条", res.Task.State, sh.count())
	}
	if !strings.HasPrefix(res.Task.WaitingFor.ID, agentBashApprovePrefix) {
		t.Fatalf("等待的应是命令审批：%s", res.Task.WaitingFor.ID)
	}
	if e.svc.conversationAllowsCommands(ctx, task.ConversationID) {
		t.Fatal("回答前不应有会话规则")
	}
	me := task.UserID
	if _, err := e.svc.AnswerAgentUserQuestion(ctx, task.ID, json.RawMessage(`{"`+res.Task.WaitingFor.ID+`":"本次对话内都允许"}`), &me); err != nil {
		t.Fatalf("answer: %v", err)
	}
	if !e.svc.conversationAllowsCommands(ctx, task.ConversationID) {
		t.Fatal("选择「本次对话内都允许」后应写入会话规则")
	}
	res, err = e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if sh.count() != 3 || sh.cmds[1] != "python3 summarize.py page.html" || sh.cmds[2] != "node build.js" {
		t.Fatalf("会话规则下后续命令应直接执行：%v", sh.cmds)
	}
	if inv.callCount() != 1 || inv.call(t, 0).Principal.AgentOrigin != contract.AgentOriginAutonomous {
		t.Fatal("会话规则不放宽能力写操作：仍应以 autonomous 调用（走确认卡）")
	}
	if res.Task.State != TaskDone {
		t.Fatalf("任务应完成：%s", res.Task.State)
	}

	// 会话详情返回规则；撤销后规则消失
	pa := principal(task.UserID)
	got := e.mustInvoke(t, pa, "platform.assistant.conversation.get", map[string]any{"conversationId": task.ConversationID.String()})
	rule, ok := got["commandRule"].(map[string]any)
	if !ok || rule["allowCommands"] != true || rule["grantedAt"] == nil {
		t.Fatalf("conversation.get 应返回 commandRule：%v", got["commandRule"])
	}
	out := e.mustInvoke(t, pa, "platform.assistant.command_rule.revoke", map[string]any{"conversationId": task.ConversationID.String()})
	if out["revoked"] != true {
		t.Fatalf("revoke = %v", out)
	}
	if e.svc.conversationAllowsCommands(ctx, task.ConversationID) {
		t.Fatal("撤销后不应再有会话规则")
	}
	got = e.mustInvoke(t, pa, "platform.assistant.conversation.get", map[string]any{"conversationId": task.ConversationID.String()})
	if _, has := got["commandRule"]; has {
		t.Fatalf("撤销后不应返回 commandRule：%v", got["commandRule"])
	}
	// 他人不能撤销
	other := e.seedUser(t, uniq("cmdrule_other"))
	_, err = e.invoke(t, principal(other), "platform.assistant.command_rule.revoke", map[string]any{"conversationId": task.ConversationID.String()})
	wantCode(t, err, contract.CodeNotFound)
}

// 「不执行」：命令不执行，也不写会话规则；「允许执行」只放行这一条。
func TestAgentRuntimeCommandApprovalDeclineAndOnce(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		bashStep("b1", "curl -s https://example.com"),
		bashStep("b2", "python3 tidy.py"),
		bashStep("b3", "python3 tidy.py"),
		bashStep("b4", "python3 tidy.py"),
		bashStep("b5", "python3 tidy.py"),
		textStep("好的"),
	}}
	inv := &agentFakeInvoker{}
	sh := egressShell()
	task, cat := agentRuntimeSetup(t, e, nil, model, inv, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Shell: sh})
	ctx := context.Background()
	me := task.UserID
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil || res.Task.State != TaskWaitingUser {
		t.Fatalf("应等待审批：%v %+v", err, res.Task)
	}
	if _, err := e.svc.AnswerAgentUserQuestion(ctx, task.ID, json.RawMessage(`{"`+res.Task.WaitingFor.ID+`":"不执行"}`), &me); err != nil {
		t.Fatalf("answer: %v", err)
	}
	res, err = e.svc.RunTask(ctx, task.ID)
	if err != nil || res.Task.State != TaskWaitingUser {
		t.Fatalf("模型换了一条命令，仍应先问：%v %+v", err, res.Task)
	}
	if sh.count() != 1 || e.svc.conversationAllowsCommands(ctx, task.ConversationID) {
		t.Fatalf("「不执行」不应执行命令、不应写规则：%v", sh.cmds)
	}
	if _, err := e.svc.AnswerAgentUserQuestion(ctx, task.ID, json.RawMessage(`{"`+res.Task.WaitingFor.ID+`":"允许执行"}`), &me); err != nil {
		t.Fatalf("answer: %v", err)
	}
	// 下一步执行同一命令（消费许可），再下一步又是同一命令：许可已用掉，重新询问
	res, err = e.svc.RunTask(ctx, task.ID)
	if err != nil || res.Task.State != TaskWaitingUser {
		t.Fatalf("「允许执行」只放行一次，再次执行同一命令仍应询问：%v %+v", err, res.Task)
	}
	if sh.count() != 2 || sh.cmds[1] != "python3 tidy.py" {
		t.Fatalf("允许后的命令应执行一次：%v", sh.cmds)
	}
}

// 撤销命令许可：仅界面、登录用户（handler 内校验本人）、低风险免确认（ADR-242）。
func TestAssistantCommandRuleRevokeSpec(t *testing.T) {
	e := newTestEnv(t)
	sp, ok := e.svc.Spec("platform.assistant.command_rule.revoke")
	if !ok {
		t.Fatal("缺少 platform.assistant.command_rule.revoke")
	}
	if sp.Tier != contract.TierHidden || !sp.Expose.UI || sp.Expose.MCP || sp.Kind != contract.KindMutation || sp.Risk != contract.RiskLow {
		t.Fatalf("规格异常：%+v", sp)
	}
	if RequirementFor(sp.ID) != RequireLoggedIn {
		t.Fatalf("授权要求 = %v，want RequireLoggedIn（员工撤销本人会话的许可）", RequirementFor(sp.ID))
	}
}
