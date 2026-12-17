package platform

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第六轮 r6msg：回答反馈（ADR-331）、编辑重发（ADR-332）、自动标题（ADR-333）集成测试。

func msgDone(t *testing.T, e *testEnv, taskID string) {
	t.Helper()
	e.exec(t, `UPDATE platform.agent_task SET state = 'done' WHERE id = $1`, mustUUID(t, taskID))
}

func TestAssistantFeedbackSetListStats(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	bob := e.seedUser(t, uniq("fb_bob"))
	pa, pb := principal(alice), principal(bob)
	out := e.mustPersonalChat(t, pa, map[string]any{"message": "统计本月合同"})
	conv, task := out["conversationId"].(string), out["taskId"].(string)

	for _, id := range []string{"platform.assistant.feedback.set", "platform.assistant.feedback.list"} {
		sp, ok := e.svc.Spec(id)
		if !ok {
			t.Fatalf("缺少能力 %s", id)
		}
		if sp.Tier != contract.TierHidden || !sp.Expose.UI || sp.Expose.MCP {
			t.Errorf("%s 应仅界面", id)
		}
		if RequirementFor(id) != RequireLoggedIn {
			t.Errorf("%s 应 RequireLoggedIn", id)
		}
	}
	if RequirementFor("platform.assistant.feedback.stats") != RequirePlatformAdmin {
		t.Error("feedback.stats 应仅平台管理员")
	}

	// 赞
	res := e.mustInvoke(t, pa, "platform.assistant.feedback.set", map[string]any{"taskId": task, "rating": "up"})
	if res["rating"] != "up" {
		t.Fatalf("set up = %v", res)
	}
	// 改为踩 + 原因 + 说明（覆盖式）
	e.mustInvoke(t, pa, "platform.assistant.feedback.set", map[string]any{"taskId": task, "rating": "down", "reason": "inaccurate", "comment": "数字不对"})
	if n := e.count(t, `SELECT count(*) FROM platform.assistant_feedback WHERE task_id = $1`, mustUUID(t, task)); n != 1 {
		t.Fatalf("一个任务只应有一条反馈，got %d", n)
	}
	list := e.mustInvoke(t, pa, "platform.assistant.feedback.list", map[string]any{"conversationId": conv})
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list = %v", list)
	}
	it := items[0].(map[string]any)
	if it["taskId"] != task || it["rating"] != "down" || it["reason"] != "inaccurate" {
		t.Fatalf("list item = %v", it)
	}

	// 他人不能对我的任务反馈、不能读我的会话反馈（not_found，不泄露存在性）
	if _, err := e.invoke(t, pb, "platform.assistant.feedback.set", map[string]any{"taskId": task, "rating": "up"}); asErr(t, err).Code != contract.CodeNotFound {
		t.Fatalf("他人反馈应 not_found: %v", err)
	}
	if _, err := e.invoke(t, pb, "platform.assistant.feedback.list", map[string]any{"conversationId": conv}); asErr(t, err).Code != contract.CodeNotFound {
		t.Fatalf("他人读取应 not_found: %v", err)
	}
	// 原因只能在踩时给出；赞时忽略原因
	if _, err := e.invoke(t, pa, "platform.assistant.feedback.set", map[string]any{"taskId": task, "rating": "down", "reason": "bad"}); err == nil {
		t.Fatal("非法原因应校验失败")
	}

	// 统计（管理员）
	stats := e.mustInvoke(t, pa, "platform.assistant.feedback.stats", map[string]any{"days": 30})
	if stats["down"].(float64) != 1 || stats["up"].(float64) != 0 {
		t.Fatalf("stats = %v", stats)
	}
	reasons := stats["reasons"].([]any)
	if len(reasons) != 1 || reasons[0].(map[string]any)["reason"] != "inaccurate" {
		t.Fatalf("reasons = %v", reasons)
	}
	recent := stats["recent"].([]any)
	if len(recent) != 1 || recent[0].(map[string]any)["comment"] != "数字不对" || recent[0].(map[string]any)["question"] != "统计本月合同" {
		t.Fatalf("recent = %v", recent)
	}

	// 取消
	e.mustInvoke(t, pa, "platform.assistant.feedback.set", map[string]any{"taskId": task, "rating": "none"})
	list = e.mustInvoke(t, pa, "platform.assistant.feedback.list", map[string]any{"conversationId": conv})
	if len(list["items"].([]any)) != 0 {
		t.Fatalf("取消后应为空: %v", list)
	}
}

func TestPersonalChatReplaceFrom(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	ctx := context.Background()
	pa := principal(alice)
	first := e.mustPersonalChat(t, pa, map[string]any{"message": "第一问"})
	conv, t1 := first["conversationId"].(string), first["taskId"].(string)
	msgDone(t, e, t1)
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, t1), "第一答")
	second := e.mustPersonalChat(t, pa, map[string]any{"message": "第二问", "conversationId": conv})
	t2 := second["taskId"].(string)

	// 第二轮仍在排队：不能从第一轮重来
	if _, err := e.personalChat(t, pa, map[string]any{"message": "改过的第一问", "conversationId": conv, "replaceFrom": t1}); asErr(t, err).Code != contract.CodeConflict {
		t.Fatalf("有进行中的任务时应 conflict: %v", err)
	}
	msgDone(t, e, t2)
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, t2), "第二答")

	// 别的会话的任务不能作为 replaceFrom
	other := e.mustPersonalChat(t, pa, map[string]any{"message": "另一个话题"})
	msgDone(t, e, other["taskId"].(string))
	if _, err := e.personalChat(t, pa, map[string]any{"message": "x", "conversationId": conv, "replaceFrom": other["taskId"]}); asErr(t, err).Code != contract.CodeInvalidInput && asErr(t, err).Code != contract.CodeValidationFailed {
		t.Fatalf("跨会话 replaceFrom 应校验失败: %v", err)
	}

	// 编辑第一问重发：第一、二轮都被替换
	edited := e.mustPersonalChat(t, pa, map[string]any{"message": "改过的第一问", "conversationId": conv, "replaceFrom": t1})
	t3 := edited["taskId"].(string)
	if edited["conversationId"] != conv {
		t.Fatalf("应在同一会话: %v", edited)
	}
	detail := e.mustInvoke(t, pa, "platform.assistant.conversation.get", map[string]any{"conversationId": conv})
	msgs := detail["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["text"] != "改过的第一问" {
		t.Fatalf("被替换的消息不应返回: %v", msgs)
	}
	tasks := detail["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["id"] != t3 {
		t.Fatalf("被替换的任务不应返回: %v", tasks)
	}
	// 任务本身保留
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE conversation_id = $1`, mustUUID(t, conv)); n != 3 {
		t.Fatalf("任务应保留，got %d", n)
	}
	// 被替换的轮次不进入模型历史
	task3 := personalChatTask(t, e, t3)
	hist, err := e.svc.agentConversationHistory(ctx, task3, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range hist {
		if txt := agentHistoryText(m); strings.Contains(txt, "第一答") || strings.Contains(txt, "第二问") || txt == "第一问" {
			t.Fatalf("历史不应含被替换的轮次: %q", txt)
		}
	}
	// 已被替换的任务不能再作为 replaceFrom
	msgDone(t, e, t3)
	if _, err := e.personalChat(t, pa, map[string]any{"message": "y", "conversationId": conv, "replaceFrom": t2}); err == nil {
		t.Fatal("已被替换的任务不能再作为 replaceFrom")
	}
	// 重新生成（以原话替换最后一轮）
	regen := e.mustPersonalChat(t, pa, map[string]any{"message": "改过的第一问", "conversationId": conv, "replaceFrom": t3})
	detail = e.mustInvoke(t, pa, "platform.assistant.conversation.get", map[string]any{"conversationId": conv})
	tasks = detail["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["id"] != regen["taskId"] {
		t.Fatalf("重新生成后只剩新任务: %v", tasks)
	}
}

func TestConversationTitleSource(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	pa := principal(alice)
	out := e.mustPersonalChat(t, pa, map[string]any{"message": "请在你的电脑里运行 free -m 并告诉我内存情况"})
	conv := out["conversationId"].(string)
	list := e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{})
	item := list["items"].([]any)[0].(map[string]any)
	if item["titleSource"] != "message" {
		t.Fatalf("新会话 titleSource 应为 message: %v", item)
	}
	e.mustInvoke(t, pa, "platform.assistant.conversation.rename", map[string]any{"conversationId": conv, "title": "内存检查"})
	list = e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{})
	if s := list["items"].([]any)[0].(map[string]any)["titleSource"]; s != "user" {
		t.Fatalf("改名后 titleSource 应为 user: %v", s)
	}
}

func TestAgentAutoTitle(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	ctx := context.Background()
	pa := principal(alice)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		// 推理模型把输出预算全用在思考上：没有正文 → 重试一次（B2，ADR-365）
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			return &AgentModelResponse{StopReason: "max_tokens", Usage: AgentUsage{InputTokens: 251, OutputTokens: 64}}, nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("「服务器内存检查。」\n"), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return nil, errors.New("模型不可用")
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})

	titleOf := func(conv string) (string, string) {
		var title, src string
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT title, title_source FROM platform.assistant_conversation WHERE id = $1`, mustUUID(t, conv)).Scan(&title, &src)
		})
		return title, src
	}

	// 成功：清洗后的标题，source = auto；模型请求用 light 用途，带首条消息与回答
	out := e.mustPersonalChat(t, pa, map[string]any{"message": "请在你的电脑里运行 free -m 并告诉我内存情况"})
	conv, task := out["conversationId"].(string), out["taskId"].(string)
	msgDone(t, e, task)
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, task), "总内存 16 GB，已用 6 GB。")
	e.svc.agentAutoTitle(ctx, mustUUID(t, task))
	if title, src := titleOf(conv); title != "服务器内存检查" || src != "auto" {
		t.Fatalf("自动标题 = %q/%q", title, src)
	}
	if model.callCount() != 2 {
		t.Fatalf("没有正文时应重试一次，calls = %d", model.callCount())
	}
	req := model.request(t, 0)
	if req.Purpose != "light" {
		t.Fatalf("应使用 light 用途: %q", req.Purpose)
	}
	if req.MaxTokens < 512 {
		t.Fatalf("标题调用应给推理模型留足预算: %d", req.MaxTokens)
	}
	if body := agentHistoryText(req.Messages[0]); !strings.Contains(body, "free -m") || !strings.Contains(body, "16 GB") {
		t.Fatalf("标题请求应含首条消息与回答: %q", body)
	}
	// 再次触发（第二轮完成）不再调用模型
	e.svc.agentAutoTitle(ctx, mustUUID(t, task))
	if model.callCount() != 2 {
		t.Fatalf("已生成后不应再调用模型，calls = %d", model.callCount())
	}

	// 失败：保留截断原话，source = auto
	out2 := e.mustPersonalChat(t, pa, map[string]any{"message": "帮我查一下"})
	conv2, task2 := out2["conversationId"].(string), out2["taskId"].(string)
	msgDone(t, e, task2)
	e.svc.agentAutoTitle(ctx, mustUUID(t, task2))
	if title, src := titleOf(conv2); title != "帮我查一下" || src != "auto" {
		t.Fatalf("失败时 = %q/%q", title, src)
	}

	// 员工改过名：不调用模型、不覆盖
	out3 := e.mustPersonalChat(t, pa, map[string]any{"message": "第三个"})
	conv3, task3 := out3["conversationId"].(string), out3["taskId"].(string)
	e.mustInvoke(t, pa, "platform.assistant.conversation.rename", map[string]any{"conversationId": conv3, "title": "我起的名字"})
	msgDone(t, e, task3)
	before := model.callCount()
	e.svc.agentAutoTitle(ctx, mustUUID(t, task3))
	if title, src := titleOf(conv3); title != "我起的名字" || src != "user" || model.callCount() != before {
		t.Fatalf("改名后不应覆盖 = %q/%q calls %d→%d", title, src, before, model.callCount())
	}

	// 任务未完成不生成
	out4 := e.mustPersonalChat(t, pa, map[string]any{"message": "第四个"})
	before = model.callCount()
	e.svc.agentAutoTitle(ctx, mustUUID(t, out4["taskId"].(string)))
	if _, src := titleOf(out4["conversationId"].(string)); src != "message" || model.callCount() != before {
		t.Fatalf("未完成的任务不应生成标题: %q", src)
	}
	_ = uuid.Nil
}

// B2（ADR-365）：编辑首条消息并重新运行后，标题回到 message 来源并在完成后重新生成；员工改过名的不动。
func TestAgentAutoTitleAfterEditFirst(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	ctx := context.Background()
	pa := principal(alice)
	titles := []string{"一到一百质数统计", "一到两百质数统计"}
	model := &agentFakeModel{}
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse(titles[0]), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse(titles[1]), nil
		},
	}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})
	titleOf := func(conv string) (string, string) {
		var title, src string
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT title, title_source FROM platform.assistant_conversation WHERE id = $1`, mustUUID(t, conv)).Scan(&title, &src)
		})
		return title, src
	}
	out := e.mustPersonalChat(t, pa, map[string]any{"message": "统计 1 到 100 的质数"})
	conv, t1 := out["conversationId"].(string), out["taskId"].(string)
	msgDone(t, e, t1)
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, t1), "共 25 个。")
	e.svc.agentAutoTitle(ctx, mustUUID(t, t1))
	if title, src := titleOf(conv); title != titles[0] || src != "auto" {
		t.Fatalf("首次自动标题 = %q/%q", title, src)
	}
	// 第二轮正常追问：不影响标题
	out2 := e.mustPersonalChat(t, pa, map[string]any{"message": "再列出来", "conversationId": conv})
	msgDone(t, e, out2["taskId"].(string))
	// 编辑首条消息重新运行：标题回到新问题原话，来源回到 message
	out3 := e.mustPersonalChat(t, pa, map[string]any{"message": "统计 1 到 200 的质数", "conversationId": conv, "replaceFrom": t1})
	if title, src := titleOf(conv); title != "统计 1 到 200 的质数" || src != "message" {
		t.Fatalf("编辑首条后 = %q/%q", title, src)
	}
	t3 := out3["taskId"].(string)
	msgDone(t, e, t3)
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, t3), "共 46 个。")
	e.svc.agentAutoTitle(ctx, mustUUID(t, t3))
	if title, src := titleOf(conv); title != titles[1] || src != "auto" {
		t.Fatalf("重新生成标题 = %q/%q", title, src)
	}
	// 编辑非首条（重新生成最后一轮）不重置标题
	out4 := e.mustPersonalChat(t, pa, map[string]any{"message": "再列出来", "conversationId": conv})
	t4 := out4["taskId"].(string)
	msgDone(t, e, t4)
	e.mustPersonalChat(t, pa, map[string]any{"message": "再列出来吧", "conversationId": conv, "replaceFrom": t4})
	if title, src := titleOf(conv); title != titles[1] || src != "auto" {
		t.Fatalf("编辑非首条不应重置标题 = %q/%q", title, src)
	}

	// 员工改过名：编辑首条也不动
	o := e.mustPersonalChat(t, pa, map[string]any{"message": "第一问"})
	c2, k1 := o["conversationId"].(string), o["taskId"].(string)
	e.mustInvoke(t, pa, "platform.assistant.conversation.rename", map[string]any{"conversationId": c2, "title": "我起的名字"})
	msgDone(t, e, k1)
	e.mustPersonalChat(t, pa, map[string]any{"message": "改过的第一问", "conversationId": c2, "replaceFrom": k1})
	if title, src := titleOf(c2); title != "我起的名字" || src != "user" {
		t.Fatalf("员工改过名不应重置 = %q/%q", title, src)
	}
}

// B2（ADR-365）：轻量用途（会话标题等）的模型用量记 purpose = light，管理员可按用途筛选。
func TestLightUsagePurpose(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("lt_bill"))
	model := uniq("lt_price")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})
	r, err := e.billingReserveCall(t, BillingReserveInput{UserID: u, Purpose: "light", ModelID: model, EstimateMicros: 1})
	if err != nil {
		t.Fatalf("light 用途预扣: %v", err)
	}
	if err := e.billingSettleCall(t, r, BillingUsage{InputTokens: 10, OutputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE user_id = $1 AND purpose = 'light'`, u); c != 1 {
		t.Fatalf("usage_record light = %d", c)
	}
	out := e.mustInvoke(t, e.admin, "platform.billing.usage.query", map[string]any{"purpose": "light", "userId": u.String(),
		"from": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "to": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if items, _ := out["items"].([]any); len(items) != 1 {
		t.Fatalf("按用途筛选 = %v", out)
	}
}
