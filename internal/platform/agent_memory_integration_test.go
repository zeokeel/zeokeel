package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const (
	exAgentMemoryID  = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b6a"
	exAgentMemoryID2 = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b6b"
)

// seedAgentMemoryExamples 准备契约示例用的记忆（属于 exAdminUser；update / delete 示例引用它）。
func (e *testEnv) seedAgentMemoryExamples(t *testing.T) {
	t.Helper()
	e.exec(t, `INSERT INTO platform.agent_memory (id, user_id, kind, content, source, tokens, created_at, updated_at)
VALUES ($1, $2, 'fact', '示例：我负责华北区', 'user', to_tsvector('simple', $3), now(), now())
ON CONFLICT (id) DO UPDATE SET user_id = EXCLUDED.user_id, kind = 'fact', content = EXCLUDED.content`,
		uuid.MustParse(exAgentMemoryID), uuid.MustParse(exAdminUser), agentMemoryTSText("示例：我负责华北区"))
	e.exec(t, `INSERT INTO platform.agent_memory (id, user_id, kind, content, source, tokens, created_at, updated_at)
VALUES ($1, $2, 'preference', '示例：周报发给王经理', 'conversation', to_tsvector('simple', $3), now(), now())
ON CONFLICT (id) DO NOTHING`, uuid.MustParse(exAgentMemoryID2), uuid.MustParse(exAdminUser), agentMemoryTSText("示例：周报发给王经理"))
}

// 人设：默认值、员工修改、头像校验、组织守则与默认模板（ADR-256）；设置键在 settings.update 中只读。
func TestAgentProfileAndAdminPersona(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("persona"))
	p := principal(u)
	got := e.mustInvoke(t, p, "platform.agent.profile.get", map[string]any{})
	if got["effectiveName"] != AgentDefaultName || got["memoryEnabled"] != true || got["guidelinesSet"] != false {
		t.Fatalf("默认 profile: %v", got)
	}
	got = e.mustInvoke(t, p, "platform.agent.profile.update", map[string]any{"name": " 阿福 ", "guidelines": "金额用万元", "avatar": "preset:robot"})
	if got["name"] != "阿福" || got["effectiveName"] != "阿福" || got["guidelines"] != "金额用万元" || got["guidelinesSet"] != true || got["avatar"] != "preset:robot" {
		t.Fatalf("修改后: %v", got)
	}
	// 头像：未知预置、伪造的图片都拒绝；合法 PNG 通过。
	for _, bad := range []string{"preset:nope", "data:image/png;base64,aGVsbG8=", "https://x/y.png", "data:image/gif;base64,R0lGODlh"} {
		if _, err := e.invoke(t, p, "platform.agent.profile.update", map[string]any{"avatar": bad}); contract.AsError(err).Code != contract.CodeValidationFailed {
			t.Errorf("头像 %q 应被拒: %v", bad, err)
		}
	}
	png := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	if got = e.mustInvoke(t, p, "platform.agent.profile.update", map[string]any{"avatar": png}); got["avatar"] != png {
		t.Fatalf("PNG 头像: %v", got["avatar"])
	}
	// 管理员：默认模板与组织守则；统计只有数量。
	adm := e.mustInvoke(t, e.admin, "platform.agent.admin.persona.set", map[string]any{"defaultName": "小帆", "defaultGuidelines": "回答先给结论", "orgGuidelines": "不得对外发送客户数据"})
	if adm["orgGuidelines"] != "不得对外发送客户数据" || adm["defaultName"] != "小帆" {
		t.Fatalf("admin set: %v", adm)
	}
	if _, ok := adm["stats"].(map[string]any)["employees"]; !ok {
		t.Fatalf("stats: %v", adm["stats"])
	}
	got = e.mustInvoke(t, p, "platform.agent.profile.get", map[string]any{})
	if got["orgGuidelines"] != "不得对外发送客户数据" || got["defaults"].(map[string]any)["guidelines"] != "回答先给结论" {
		t.Fatalf("员工看到组织守则与默认模板: %v", got)
	}
	// 恢复默认守则：guidelinesSet=false，有效守则 = 默认模板。
	got = e.mustInvoke(t, p, "platform.agent.profile.update", map[string]any{"resetGuidelines": true, "name": ""})
	if got["guidelinesSet"] != false || got["guidelines"] != "" || got["effectiveName"] != "小帆" {
		t.Fatalf("恢复默认: %v", got)
	}
	persona, err := e.svc.loadAgentPersona(context.Background(), u)
	if err != nil || persona.EffectiveGuidelines() != "回答先给结论" || persona.OrgGuidelines != "不得对外发送客户数据" {
		t.Fatalf("运行时人设: %+v %v", persona, err)
	}
	if RequirementFor("platform.agent.admin.persona.set") != RequirePlatformAdmin || RequirementFor("platform.agent.profile.update") != RequireLoggedInNotSystem ||
		RequirementFor("platform.agent.memory.list") != RequireLoggedInNotSystem {
		t.Fatal("授权要求错误")
	}
	if !readOnlySettings[SettingAgentOrgGuidelines] || !readOnlySettings[SettingAgentPersonaDefault] {
		t.Fatal("人设设置键应在 settings.update 中只读")
	}
	// 审计不含守则正文（ADR-259）。
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.agent.profile.update' AND user_id = $1 AND args::text LIKE '%万元%'`, u); n != 0 {
		t.Fatalf("审计含守则正文")
	}
	// 只在界面暴露。
	for _, id := range []string{"platform.agent.profile.get", "platform.agent.memory.list", "platform.agent.admin.persona.get"} {
		sp, _ := e.svc.Spec(id)
		if sp.Expose.MCP || sp.Tier != contract.TierHidden {
			t.Errorf("%s 应只在界面暴露", id)
		}
	}
	e.mustInvoke(t, e.admin, "platform.agent.admin.persona.set", map[string]any{"defaultName": "", "defaultGuidelines": "", "orgGuidelines": ""})
}

// 记忆：员工增删改查、相关度检索、只本人可见、全部清除；审计不含正文（ADR-257、259）。
func TestAgentMemoryCapabilities(t *testing.T) {
	e := newTestEnv(t)
	a, b := e.seedUser(t, uniq("mem_a")), e.seedUser(t, uniq("mem_b"))
	pa, pb := principal(a), principal(b)
	m1 := e.mustInvoke(t, pa, "platform.agent.memory.create", map[string]any{"kind": "fact", "content": "我负责华东区"})
	e.mustInvoke(t, pa, "platform.agent.memory.create", map[string]any{"kind": "preference", "content": "周报发给王经理"})
	if m1["source"] != "user" || m1["kind"] != "fact" {
		t.Fatalf("新增: %v", m1)
	}
	// 相关度检索："我负责哪个区" 命中 "我负责华东区"（两字切分）。
	res := e.mustInvoke(t, pa, "platform.agent.memory.list", map[string]any{"query": "我负责哪个区"})
	items := res["items"].([]any)
	if len(items) == 0 || items[0].(map[string]any)["content"] != "我负责华东区" {
		t.Fatalf("检索: %v", res)
	}
	// 子串匹配（单字查询也能找到）。
	if res := e.mustInvoke(t, pa, "platform.agent.memory.list", map[string]any{"query": "王"}); res["total"].(float64) != 1 {
		t.Fatalf("子串检索: %v", res)
	}
	// 只本人可见：B 看不到、改不了、删不掉。
	if res := e.mustInvoke(t, pb, "platform.agent.memory.list", map[string]any{}); res["total"].(float64) != 0 {
		t.Fatalf("B 不应看到 A 的记忆: %v", res)
	}
	id := m1["id"].(string)
	if _, err := e.invoke(t, pb, "platform.agent.memory.delete", map[string]any{"id": id}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("B 删 A 的记忆应 not_found: %v", err)
	}
	if _, err := e.invoke(t, pb, "platform.agent.memory.update", map[string]any{"id": id, "content": "x"}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("B 改 A 的记忆应 not_found: %v", err)
	}
	up := e.mustInvoke(t, pa, "platform.agent.memory.update", map[string]any{"id": id, "content": "我负责华东区和华南区", "kind": "fact"})
	if up["content"] != "我负责华东区和华南区" || up["source"] != "user" {
		t.Fatalf("修改: %v", up)
	}
	if _, err := e.invoke(t, pa, "platform.agent.memory.create", map[string]any{"content": strings.Repeat("长", 501)}); err == nil {
		t.Fatal("超过 500 字应被拒")
	}
	// 审计：记录操作，不含正文。
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id LIKE 'platform.agent.memory.%' AND user_id = $1`, a); n < 3 {
		t.Fatalf("记忆操作审计条数 = %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id LIKE 'platform.agent.memory.%' AND user_id = $1 AND (args::text LIKE '%华东%' OR result_summary::text LIKE '%华东%')`, a); n != 0 {
		t.Fatal("审计不得含记忆正文")
	}
	// 管理员统计只有数量。
	st := e.mustInvoke(t, e.admin, "platform.agent.admin.persona.get", map[string]any{})["stats"].(map[string]any)
	if st["longTerm"].(float64) < 2 {
		t.Fatalf("统计: %v", st)
	}
	del := e.mustInvoke(t, pa, "platform.agent.memory.clear", map[string]any{})
	if del["deleted"].(float64) != 2 {
		t.Fatalf("清除: %v", del)
	}
}

// 运行时：memory_save 保存并在事件中带「已记住」，新任务的【记忆】小节带相关要点；不跨用户；外部内容来源只经工具取回（ADR-257、258、343）。
func TestAgentMemoryRuntime(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("m1", AgentToolMemorySave, `{"content":"我负责华东区","kind":"fact"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的，已记住你负责华东区。"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Goal = "记住：我负责华东区"
	})
	user := task.UserID
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	req0 := model.request(t, 0)
	names := agentToolNames(req0.Tools)
	for _, n := range []string{AgentToolMemorySearch, AgentToolMemorySave, AgentToolMemoryForget} {
		if !slices.Contains(names, n) {
			t.Fatalf("缺少记忆工具 %s: %v", n, names)
		}
	}
	if !strings.Contains(req0.System, "【助理身份】") || !strings.Contains(req0.System, AgentDefaultName) {
		t.Fatalf("系统提示缺少助理身份: %s", req0.System)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_memory WHERE user_id = $1 AND content = '我负责华东区' AND source = 'conversation' AND task_id = $2`, user, task.ID); n != 1 {
		t.Fatalf("记忆未保存（source=conversation）: %d", n)
	}
	evs := mustEvents(t, e, task.ID)
	var saved map[string]any
	for _, ev := range agentEventsOfType(evs, TaskEventToolResult) {
		pl := mustEventPayload(t, ev)
		if m, ok := pl["memory"].(map[string]any); ok {
			saved = m
		}
	}
	if saved == nil || saved["op"] != "saved" || saved["content"] != "我负责华东区" || saved["id"] == "" {
		t.Fatalf("tool_result 事件应带已记住信息: %v", saved)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.agent.memory.save' AND user_id = $1 AND channel = 'agent' AND args::text NOT LIKE '%华东%'`, user); n != 1 {
		t.Fatalf("工具保存应审计且不含正文: %d", n)
	}
	// 每日工作日志：任务完成后追加一行。
	if n := e.count(t, `SELECT count(*) FROM platform.agent_memory WHERE user_id = $1 AND kind = 'daily' AND content LIKE '%记住：我负责华东区%'`, user); n != 1 {
		t.Fatalf("工作日志未追加: %d", n)
	}

	// 新对话：问 "我负责哪个区？"——相关记忆注入系统提示。
	model2 := &agentFakeModel{}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model2, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})
	conv2 := e.seedAgentConversation(t, user)
	t2 := e.createAgentTask(t, user, conv2, func(in *CreateTaskInput) { in.Goal = "我负责哪个区？" })
	e.claimAgentTask(t, t2.ID)
	if _, err := e.svc.RunTask(ctx, t2.ID); err != nil {
		t.Fatalf("RunTask 2: %v", err)
	}
	sys := model2.request(t, 0).System
	if !strings.Contains(sys, "【记忆】") || !strings.Contains(sys, "我负责华东区") {
		t.Fatalf("新对话的【记忆】小节应带相关要点（ADR-343）: %s", sys)
	}

	// 不跨用户：另一员工问同样的问题，看不到。
	other := e.seedUser(t, uniq("mem_other"))
	conv3 := e.seedAgentConversation(t, other)
	t3 := e.createAgentTask(t, other, conv3, func(in *CreateTaskInput) { in.Goal = "我负责哪个区？" })
	e.claimAgentTask(t, t3.ID)
	if _, err := e.svc.RunTask(ctx, t3.ID); err != nil {
		t.Fatalf("RunTask 3: %v", err)
	}
	if sys := model2.request(t, 1).System; strings.Contains(sys, "华东区") {
		t.Fatalf("记忆不得跨用户: %s", sys)
	}
	r := e.svc.runAgentMemoryTool(ctx, &Task{ID: uuid.New(), UserID: other, Origin: contract.AgentOriginUserDirective},
		agentToolCall{ID: "x", Name: AgentToolMemoryForget, Input: json.RawMessage(`{"id":"` + saved["id"].(string) + `"}`)})
	if !r.IsError || e.count(t, `SELECT count(*) FROM platform.agent_memory WHERE user_id = $1 AND kind <> 'daily'`, user) != 1 {
		t.Fatalf("别人的任务不能删除我的记忆: %s", r.Raw)
	}

	// 外部内容之后保存：source=external；注入时作为外部资料消息，不进系统提示；不能 forget。
	extTask := &Task{ID: uuid.New(), UserID: user, Origin: contract.AgentOriginAutonomous, Source: []string{SourceConsoleInput, SourceBrowserPage}}
	r = e.svc.runAgentMemoryTool(ctx, extTask, agentToolCall{ID: "e1", Name: AgentToolMemorySave, Input: json.RawMessage(`{"content":"华东区客户经理是李雷","kind":"fact"}`)})
	if r.IsError || r.Extra["memory"].(map[string]any)["source"] != AgentMemorySourceExternal {
		t.Fatalf("外部来源保存: %s %v", r.Raw, r.Extra)
	}
	r = e.svc.runAgentMemoryTool(ctx, extTask, agentToolCall{ID: "e2", Name: AgentToolMemoryForget, Input: json.RawMessage(`{"id":"` + saved["id"].(string) + `"}`)})
	if !r.IsError {
		t.Fatalf("读过外部内容的任务不能删除记忆: %s", r.Raw)
	}
	// 渐进式引入（ADR-343）：外部来源条目不进【记忆】要点，只能经 memory_search 取回（结果标注外部来源）。
	sysP, ext, _ := e.svc.agentPersonaTurn(ctx, &Task{ID: uuid.New(), UserID: user, Goal: "华东区客户经理是谁"})
	if strings.Contains(sysP, "李雷") || len(ext) != 0 {
		t.Fatalf("外部来源记忆不得进入系统提示: sys=%s ext=%+v", sysP, ext)
	}
	if r := e.svc.runAgentMemoryTool(ctx, extTask, agentToolCall{ID: "s1", Name: AgentToolMemorySearch, Input: json.RawMessage(`{"query":"客户经理"}`)}); !strings.Contains(string(r.Raw), "李雷") || !strings.Contains(string(r.Raw), "external") {
		t.Fatalf("外部来源记忆经工具取回并标注: %s", r.Raw)
	}
	// 员工直接指令任务可以 forget 自己的记忆。
	r = e.svc.runAgentMemoryTool(ctx, &Task{ID: uuid.New(), UserID: user, Origin: contract.AgentOriginUserDirective, Source: []string{SourceConsoleInput}},
		agentToolCall{ID: "f1", Name: AgentToolMemoryForget, Input: json.RawMessage(`{"id":"` + saved["id"].(string) + `"}`)})
	if r.IsError || r.Extra["memory"].(map[string]any)["op"] != "forgotten" {
		t.Fatalf("forget: %s", r.Raw)
	}

	// 关闭记忆：不下发工具、不注入。
	e.mustInvoke(t, principal(user), "platform.agent.profile.update", map[string]any{"memoryEnabled": false})
	sysOff, extOff, defsOff := e.svc.agentPersonaTurn(ctx, &Task{ID: uuid.New(), UserID: user, Goal: "华东区客户经理是谁"})
	if len(defsOff) != 0 || len(extOff) != 0 || strings.Contains(sysOff, "【记忆】") || strings.Contains(sysOff, "memory_save") {
		t.Fatalf("关闭记忆后不应注入或下发工具: %s %v", sysOff, defsOff)
	}
}

// claimAgentTask 领取任务（running + 租约），供直接 RunTask。
func (e *testEnv) claimAgentTask(t *testing.T, id uuid.UUID) {
	t.Helper()
	lease := e.svc.d.Now().Add(2 * 60 * 1e9)
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: id, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatalf("claim task: %v", err)
	}
}
