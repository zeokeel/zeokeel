package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// autoRuleTools 是 "总是允许" 集成测试的能力目录：低风险新建、中风险修改、删除、Confirm=human 的修改。
func autoRuleTools() []AgentToolInfo {
	mk := func(id, title string, verb contract.Verb, risk contract.Risk, confirm contract.ConfirmPolicy) AgentToolInfo {
		return AgentToolInfo{ID: id, Title: title, App: "crm", Kind: contract.KindMutation, Verb: verb, Risk: risk, Confirm: confirm,
			Input: json.RawMessage(`{"type":"object"}`)}
	}
	return []AgentToolInfo{
		{ID: "crm.customer.query", Title: "查询客户", App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Input: json.RawMessage(`{"type":"object"}`)},
		mk("crm.customer.create", "新建客户", contract.VerbCreate, contract.RiskLow, contract.ConfirmNone),
		mk("crm.customer.update", "修改客户", contract.VerbUpdate, contract.RiskMedium, contract.ConfirmNone),
		mk("crm.customer.delete", "删除客户", contract.VerbDelete, contract.RiskMedium, contract.ConfirmNone),
	}
}

// registryLikeInvoker 模拟 registry 的 ChannelAgent 确认规则：autonomous 的写操作、删除、高风险都创建待确认记录并返回 confirmation_required。
func registryLikeInvoker(t *testing.T, e *testEnv, tools []AgentToolInfo) *agentFakeInvoker {
	byID := map[string]AgentToolInfo{}
	for _, i := range tools {
		byID[i.ID] = i
	}
	return &agentFakeInvoker{fn: func(ctx context.Context, p *contract.Principal, capID string, args json.RawMessage) (*contract.Result, error) {
		info := byID[capID]
		need := info.Kind != contract.KindQuery &&
			(p.AgentOrigin != contract.AgentOriginUserDirective || info.Verb == contract.VerbDelete || info.Risk >= contract.RiskHigh || info.Confirm != contract.ConfirmNone)
		if !need {
			return &contract.Result{Value: map[string]any{"ok": true, "cap": capID}}, nil
		}
		now := time.Now().UTC()
		pc := &PendingConfirmation{
			ID: uuid.Must(uuid.NewV7()), UserID: p.UserID, ClientID: p.ClientID, Scopes: []string{}, Channel: contract.ChannelAgent,
			AllowedCaps: p.AllowedCaps, AgentOrigin: p.AgentOrigin, CapabilityID: capID, Args: args, ArgsHash: "h",
			Risk: info.Risk, Status: ConfirmationPending, CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute),
		}
		if err := e.svc.CreateConfirmation(ctx, pc); err != nil {
			t.Errorf("CreateConfirmation: %v", err)
			return nil, err
		}
		ce := contract.Errorf(contract.CodeConfirmationRequired, "需要确认")
		ce.Details = map[string]any{"confirmationId": pc.ID.String()}
		return nil, ce
	}}
}

func invokeStep(id, tool string) func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
	return func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
		return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock(id, tool, `{"name":"甲公司"}`)), nil
	}
}

// 端到端：读过网页后新建客户 → 弹卡 → 员工选 "总是允许（这类操作，90 天）" → 下一个任务新建客户直接执行并提示
// → 删除仍弹卡 → 定时任务触发的任务不命中 → 撤销后又弹卡（ADR-264～266）。
func TestAgentAutoRuleEndToEnd(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingAutoRuleEnabled, SettingAutoRuleMaxRisk)
	ctx := context.Background()
	tools := autoRuleTools()
	inv := registryLikeInvoker(t, e, tools)
	cat := &agentFakeCatalog{infos: tools}
	user := e.seedUser(t, uniq("autorule_u"))
	conv := e.seedAgentConversation(t, user)
	pa := principal(user)

	// run 在新任务中让模型依次调用 tools 中的能力，返回任务结束时的状态。
	run := func(source []string, calls ...string) (*Task, *agentFakeModel) {
		t.Helper()
		steps := []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){}
		for i, c := range calls {
			steps = append(steps, invokeStep("c"+string(rune('0'+i)), c))
		}
		steps = append(steps, textStep("好了"))
		model := &agentFakeModel{steps: steps}
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
		task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
			in.Source = source
			in.AllowedCaps = []string{contract.AgentAllCaps}
			in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
		})
		lease := e.svc.d.Now().Add(2 * time.Minute)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatalf("claim: %v", err)
		}
		res, err := e.svc.RunTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		return res.Task, model
	}
	external := []string{SourceConsoleInput, SourceBrowserPage}

	// 1) 没有规则：读过网页后新建客户弹确认卡
	t1, _ := run(external, "crm_customer_create")
	if t1.State != TaskWaitingApproval || t1.WaitingFor == nil {
		t.Fatalf("没有规则时应等待确认：%s", t1.State)
	}
	confID := t1.WaitingFor.ID

	// 2) 确认卡可设范围：这类操作（新建/修改客户）与仅这一个操作；删除不在覆盖内
	opts := e.mustInvoke(t, pa, "platform.assistant.auto_rule.options", map[string]any{"confirmationId": confID})
	if opts["eligible"] != true {
		t.Fatalf("低风险新建应可设总是允许：%v", opts)
	}
	scopes := opts["scopes"].([]any)
	obj := scopes[0].(map[string]any)
	if len(scopes) != 2 || obj["scope"] != "object" || obj["label"] != "crm · 新建/修改客户" {
		t.Fatalf("可选范围 = %v", scopes)
	}
	for _, c := range obj["covers"].([]any) {
		if c == "删除客户" {
			t.Fatalf("这类操作不应覆盖删除：%v", obj["covers"])
		}
	}
	if opts["defaultDays"] != float64(90) {
		t.Fatalf("默认有效期应为 90 天：%v", opts["defaultDays"])
	}
	// 他人不能看、不能建
	other := e.seedUser(t, uniq("autorule_o"))
	_, err := e.invoke(t, principal(other), "platform.assistant.auto_rule.options", map[string]any{"confirmationId": confID})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, principal(other), "platform.assistant.auto_rule.create", map[string]any{"confirmationId": confID, "scope": "object", "days": 90})
	wantCode(t, err, contract.CodeNotFound)

	rule := e.mustInvoke(t, pa, "platform.assistant.auto_rule.create", map[string]any{"confirmationId": confID, "scope": "object", "days": 90})
	ruleID, _ := rule["id"].(string)
	if ruleID == "" || rule["extended"] != false {
		t.Fatalf("create = %v", rule)
	}
	again := e.mustInvoke(t, pa, "platform.assistant.auto_rule.create", map[string]any{"confirmationId": confID, "scope": "object", "days": 180})
	if again["id"] != ruleID || again["extended"] != true {
		t.Fatalf("同一范围重复创建应延长原规则：%v", again)
	}

	// 3) 下一个读过网页的任务：新建客户、修改客户直接执行（以员工指令路径调用），写命中事件
	before := inv.callCount()
	t2, model2 := run(external, "crm_customer_create", "crm_customer_update")
	if t2.State != TaskDone {
		t.Fatalf("命中规则应直接执行完成：%s", t2.State)
	}
	for i := before; i < inv.callCount(); i++ {
		if inv.call(t, i).Principal.AgentOrigin != contract.AgentOriginUserDirective {
			t.Fatalf("命中规则的调用应走员工指令路径：%+v", inv.call(t, i))
		}
	}
	evs, _ := e.svc.ListTaskEvents(ctx, t2.ID, 0, 300)
	applied := agentEventsOfType(evs, TaskEventAutoRuleApplied)
	if len(applied) != 2 {
		t.Fatalf("应写两条 auto_rule_applied：%d", len(applied))
	}
	var p map[string]any
	_ = json.Unmarshal(applied[0].Payload, &p)
	if p["ruleId"] != ruleID || p["label"] != "crm · 新建/修改客户" || p["title"] != "新建客户" || p["callId"] == "" {
		t.Fatalf("auto_rule_applied 载荷 = %v", p)
	}
	// 系统提示带规则段（业务标签，无 ID）
	if req := model2.request(t, 0); !strings.Contains(req.System, "【员工设置的总是允许】") || !strings.Contains(req.System, "crm · 新建/修改客户") {
		t.Fatalf("系统提示应带规则段")
	}

	// 列表与命中记录
	list := e.mustInvoke(t, pa, "platform.assistant.auto_rule.list", map[string]any{})
	items := list["items"].([]any)
	it := items[0].(map[string]any)
	if len(items) != 1 || it["useCount"] != float64(2) || it["lastUsedAt"] == nil || it["expired"] != false {
		t.Fatalf("list = %v", list)
	}
	if pol := list["policy"].(map[string]any); pol["enabled"] != true || pol["maxRisk"] != "medium" {
		t.Fatalf("policy = %v", pol)
	}
	hits := e.mustInvoke(t, pa, "platform.assistant.auto_rule.hits", map[string]any{"ruleId": ruleID})
	if hs := hits["items"].([]any); len(hs) != 2 || hs[0].(map[string]any)["conversationId"] != conv.String() {
		t.Fatalf("hits = %v", hits)
	}
	_, err = e.invoke(t, principal(other), "platform.assistant.auto_rule.hits", map[string]any{"ruleId": ruleID})
	wantCode(t, err, contract.CodeNotFound)
	// 命中审计
	var audits int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit WHERE capability_id = $1 AND user_id = $2`, autoRuleAuditApply, user).Scan(&audits)
	})
	if audits != 2 {
		t.Fatalf("每次命中应写审计：%d", audits)
	}

	// 4) 删除永远弹卡；定时任务触发的任务不命中
	if t3, _ := run(external, "crm_customer_delete"); t3.State != TaskWaitingApproval {
		t.Fatalf("删除不受规则影响：%s", t3.State)
	}
	if t4, _ := run([]string{SourceScheduled}, "crm_customer_create"); t4.State != TaskWaitingApproval {
		t.Fatalf("定时任务触发的任务不命中规则：%s", t4.State)
	}

	// 5) 管理员关闭后暂停生效；只看数量
	pg := e.mustInvoke(t, e.admin, "platform.assistant.auto_rule.policy.get", map[string]any{})
	if pg["activeRules"].(float64) < 1 || pg["users"].(float64) < 1 {
		t.Fatalf("policy.get = %v", pg)
	}
	// 授权：员工能力为登录用户（handler 校验本人），策略只有平台管理员
	for _, id := range []string{"options", "create", "list", "revoke", "hits"} {
		if r := RequirementFor("platform.assistant.auto_rule." + id); r != RequireLoggedIn {
			t.Fatalf("%s 授权 = %s", id, r)
		}
	}
	if RequirementFor("platform.assistant.auto_rule.policy.set") != RequirePlatformAdmin || RequirementFor("platform.assistant.auto_rule.policy.get") != RequirePlatformAdmin {
		t.Fatal("策略只有平台管理员可读写")
	}
	e.mustInvoke(t, e.admin, "platform.assistant.auto_rule.policy.set", map[string]any{"enabled": false})
	if t5, _ := run(external, "crm_customer_create"); t5.State != TaskWaitingApproval {
		t.Fatalf("关闭后规则不生效：%s", t5.State)
	}
	e.mustInvoke(t, e.admin, "platform.assistant.auto_rule.policy.set", map[string]any{"enabled": true, "maxRisk": "low"})
	if t6, _ := run(external, "crm_customer_update"); t6.State != TaskWaitingApproval {
		t.Fatalf("限低风险后中风险修改不命中：%s", t6.State)
	}
	if t7, _ := run(external, "crm_customer_create"); t7.State != TaskDone {
		t.Fatalf("限低风险后低风险新建仍命中：%s", t7.State)
	}
	e.mustInvoke(t, e.admin, "platform.assistant.auto_rule.policy.set", map[string]any{"maxRisk": "medium"})

	// 6) 撤销后又弹卡；他人不能撤销；重复撤销成功
	_, err = e.invoke(t, principal(other), "platform.assistant.auto_rule.revoke", map[string]any{"ruleId": ruleID})
	wantCode(t, err, contract.CodeNotFound)
	out := e.mustInvoke(t, pa, "platform.assistant.auto_rule.revoke", map[string]any{"ruleId": ruleID})
	if out["revoked"] != true {
		t.Fatalf("revoke = %v", out)
	}
	e.mustInvoke(t, pa, "platform.assistant.auto_rule.revoke", map[string]any{"ruleId": ruleID})
	if t8, _ := run(external, "crm_customer_create"); t8.State != TaskWaitingApproval {
		t.Fatalf("撤销后应重新弹卡：%s", t8.State)
	}
	if list := e.mustInvoke(t, pa, "platform.assistant.auto_rule.list", map[string]any{}); len(list["items"].([]any)) != 0 {
		t.Fatalf("撤销后列表不再显示：%v", list)
	}
}

// 高风险 / Confirm=human 的确认卡不能设总是允许；策略设置只能经专用能力。
func TestAgentAutoRuleNotEligible(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingAutoRuleEnabled, SettingAutoRuleMaxRisk)
	tools := append(autoRuleTools(),
		AgentToolInfo{ID: "crm.contract.update", Title: "修改合同", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbUpdate, Risk: contract.RiskHigh, Confirm: contract.ConfirmNone, Input: json.RawMessage(`{"type":"object"}`)})
	inv := registryLikeInvoker(t, e, tools)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){invokeStep("c1", "crm_contract_update"), textStep("好")}}
	task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.Source = []string{SourceConsoleInput, SourceBrowserPage}
		in.AllowedCaps = []string{contract.AgentAllCaps}
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskWaitingApproval {
		t.Fatalf("高风险应弹卡：%v %+v", err, res)
	}
	pa := principal(task.UserID)
	opts := e.mustInvoke(t, pa, "platform.assistant.auto_rule.options", map[string]any{"confirmationId": res.Task.WaitingFor.ID})
	if opts["eligible"] != false || opts["reason"] != "risk" {
		t.Fatalf("高风险不可设：%v", opts)
	}
	_, err = e.invoke(t, pa, "platform.assistant.auto_rule.create", map[string]any{"confirmationId": res.Task.WaitingFor.ID, "scope": "capability", "days": 90})
	wantCode(t, err, contract.CodeForbidden)
	// settings.update 不能直接改策略
	_, err = e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingAutoRuleEnabled, "value": false})
	if err == nil {
		t.Fatal("策略键应为 settings.update 只读")
	}
}

// seedAutoRuleExamples 准备 "总是允许" 能力的契约示例：管理员的一张助理确认卡（新建客户）、一条规则，
// 并注入能力目录（新建 / 修改客户）供 options / create 计算范围。
func (e *testEnv) seedAutoRuleExamples(t *testing.T) {
	t.Helper()
	admin := uuid.MustParse(exAdminUser)
	e.exec(t, `INSERT INTO platform.pending_confirmation (id, user_id, client_id, scopes, channel, capability_id, args, args_hash, risk, status,
       requires_reauth, created_at, expires_at)
VALUES ($1, $2, 'agent:example', '{}', 'agent', 'crm.customer.create', '{}', 'h', 'low', 'pending', false, now(), now() + interval '30 days')
ON CONFLICT (id) DO UPDATE SET status = 'pending', user_id = EXCLUDED.user_id, expires_at = EXCLUDED.expires_at`,
		uuid.MustParse(autoRuleExampleConf), admin)
	e.exec(t, `INSERT INTO platform.agent_auto_rule (id, user_id, scope, app, capability_id, label, covers, created_at, expires_at)
VALUES ($1, $2, 'capability', 'crm', 'crm.customer.update', 'crm · 修改客户', '["修改客户"]', now(), now() + interval '90 days')
ON CONFLICT (id) DO UPDATE SET revoked_at = NULL`, uuid.MustParse(autoRuleExampleID), admin)
	o := e.svc.agentRuntimeOptions()
	o.Tools = &agentFakeCatalog{infos: autoRuleTools()}
	e.svc.SetAgentRuntime(o)
}
