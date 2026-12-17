package platform

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 个人助理会话 platform.assistant.conversation.list / get / rename（workbench 契约）集成测试。

func conversationSpecByID(t *testing.T, e *testEnv, id string) contract.CapabilitySpec {
	t.Helper()
	for _, sp := range e.svc.assistantConversationSpecs() {
		if sp.ID == id {
			return sp
		}
	}
	t.Fatalf("能力 %s 不存在", id)
	return contract.CapabilitySpec{}
}

func TestAssistantConversationSpecs(t *testing.T) {
	e := newTestEnv(t)
	for _, id := range []string{"platform.assistant.conversation.list", "platform.assistant.conversation.get", "platform.assistant.conversation.rename"} {
		sp, ok := e.svc.Spec(id)
		if !ok {
			t.Fatalf("Specs() 缺少 %s", id)
		}
		if sp.Tier != contract.TierHidden || !sp.Expose.UI || sp.Expose.MCP {
			t.Errorf("%s 应仅界面：tier=%s expose=%+v", id, sp.Tier, sp.Expose)
		}
		if RequirementFor(id) != RequireLoggedIn {
			t.Errorf("%s 授权要求 = %v，want RequireLoggedIn", id, RequirementFor(id))
		}
		// 非界面通道视为不存在
		mcp := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelMCP}
		if err := sp.Authorize(context.Background(), mcp, nil); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeNotFound {
			t.Errorf("%s 非界面通道应 not_found，got %v", id, err)
		}
	}
	rename, _ := e.svc.Spec("platform.assistant.conversation.rename")
	if rename.Kind != contract.KindMutation || rename.Risk != contract.RiskLow || !rename.Idempotent {
		t.Fatalf("rename 规格 = %+v", rename)
	}
}

func TestAssistantConversationListGetRename(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	bob := e.seedUser(t, uniq("personal_bob"))
	ctx := context.Background()
	pa, pb := principal(alice), principal(bob)

	// alice：两个会话；第一个会话两轮（第二轮的任务为 lastTask），第一轮有助理回复
	first := e.mustPersonalChat(t, pa, map[string]any{"message": "帮我整理上季度合同"})
	conv1 := first["conversationId"].(string)
	task1 := uuid.MustParse(first["taskId"].(string))
	e.svc.appendAgentAssistantMessage(ctx, task1, "已整理 12 份合同")
	second := e.mustPersonalChat(t, pa, map[string]any{"message": "再发给法务", "conversationId": conv1})
	task2 := second["taskId"].(string)
	time.Sleep(5 * time.Millisecond)
	other := e.mustPersonalChat(t, pa, map[string]any{"message": "另一个话题"})
	conv2 := other["conversationId"].(string)
	// bob 的会话与 alice 的非 personal（应用助手）会话都不得出现
	bobConv := e.mustPersonalChat(t, pb, map[string]any{"message": "bob 的消息"})["conversationId"].(string)
	appConv := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, 'crm', $2, '应用助手会话', 0, now(), now(), 'app')`, appConv, alice)
	// 让 conv2 更新时间最新
	e.exec(t, `UPDATE platform.assistant_conversation SET updated_at = now() + interval '1 minute' WHERE id = $1`, conv2)

	// list
	res := e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{})
	items := res["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("alice 会话数 = %d，want 2：%v", len(items), items)
	}
	i0, i1 := items[0].(map[string]any), items[1].(map[string]any)
	if i0["id"] != conv2 || i1["id"] != conv1 {
		t.Fatalf("排序应为 updatedAt 降序：%v", items)
	}
	if i1["title"] != "帮我整理上季度合同" {
		t.Fatalf("title = %v", i1["title"])
	}
	last := i1["lastTask"].(map[string]any)
	if last["id"] != task2 || last["state"] != "queued" || last["goal"] != "再发给法务" {
		t.Fatalf("lastTask = %v，want 第二轮任务", last)
	}
	// fix8 X3：lastTask 带任务的更新时间（停止后等待自动标题时，前端按它决定是否短轮询会话列表）
	if ts, _ := last["updatedAt"].(string); ts == "" {
		t.Fatalf("lastTask 缺少 updatedAt：%v", last)
	}
	// limit
	res = e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{"limit": 1})
	if n := len(res["items"].([]any)); n != 1 {
		t.Fatalf("limit=1 返回 %d", n)
	}
	// r8rail（ADR-424）：q 按标题搜索（不区分大小写，% _ 按字面匹配），只搜本人的个人会话
	res = e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{"q": "上季度"})
	if items := res["items"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != conv1 {
		t.Fatalf("q=上季度 应只命中 conv1：%v", items)
	}
	for _, q := range []string{"bob", "应用助手", "%", "_"} {
		res = e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{"q": q})
		if n := len(res["items"].([]any)); n != 0 {
			t.Fatalf("q=%q 不应命中：%v", q, res["items"])
		}
	}
	res = e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{"q": "  "})
	if n := len(res["items"].([]any)); n != 2 {
		t.Fatalf("空白 q 等于不搜索，返回 %d", n)
	}

	// get
	got := e.mustInvoke(t, pa, "platform.assistant.conversation.get", map[string]any{"conversationId": conv1})
	msgs := got["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("消息数 = %d：%v", len(msgs), msgs)
	}
	m0, m1, m2 := msgs[0].(map[string]any), msgs[1].(map[string]any), msgs[2].(map[string]any)
	if m0["role"] != "user" || m0["text"] != "帮我整理上季度合同" || m0["taskId"] != task1.String() || m0["seq"].(float64) != 1 {
		t.Fatalf("m0 = %v", m0)
	}
	if m1["role"] != "assistant" || m1["text"] != "已整理 12 份合同" || m1["taskId"] != task1.String() {
		t.Fatalf("m1 = %v", m1)
	}
	if m2["role"] != "user" || m2["taskId"] != task2 {
		t.Fatalf("m2 = %v", m2)
	}
	tasks := got["tasks"].([]any)
	if len(tasks) != 2 || tasks[0].(map[string]any)["id"] != task1.String() || tasks[1].(map[string]any)["id"] != task2 {
		t.Fatalf("tasks = %v，want 创建时间升序", tasks)
	}
	t0 := tasks[0].(map[string]any)
	if t0["state"] != "queued" || t0["origin"] != "user_directive" || t0["goal"] != "帮我整理上季度合同" {
		t.Fatalf("task0 = %v", t0)
	}
	if _, has := t0["error"]; has {
		t.Fatalf("无错误时不应输出 error：%v", t0)
	}

	// 他人 / 不存在 / 非 personal：一律 not_found「会话不存在」
	for _, id := range []string{bobConv, uuid.NewString(), appConv.String()} {
		_, err := e.invoke(t, pa, "platform.assistant.conversation.get", map[string]any{"conversationId": id})
		ce := asErr(t, err)
		if ce.Code != contract.CodeNotFound || ce.Message != "会话不存在" {
			t.Fatalf("get %s = %v", id, ce)
		}
		_, err = e.invoke(t, pa, "platform.assistant.conversation.rename", map[string]any{"conversationId": id, "title": "x"})
		wantCode(t, err, contract.CodeNotFound)
	}

	// rename：去首尾空白，不改变 updatedAt 排序；幂等键重放
	var before time.Time
	personalChatScan(t, e, `SELECT updated_at FROM platform.assistant_conversation WHERE id = $1`, []any{conv1}, &before)
	spec := conversationSpecByID(t, e, "platform.assistant.conversation.rename")
	c := call(pa, spec.ID, map[string]any{"conversationId": conv1, "title": "  合同整理  "}, "rename-1")
	r, err := spec.Handler(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if v := mustJSON(t, r.Value); v["title"] != "合同整理" || v["id"] != conv1 {
		t.Fatalf("rename = %v", v)
	}
	r2, err := spec.Handler(ctx, call(pa, spec.ID, map[string]any{"conversationId": conv1, "title": "  合同整理  "}, "rename-1"))
	if err != nil || !r2.Replayed {
		t.Fatalf("幂等重放 = %+v %v", r2, err)
	}
	var title string
	var after time.Time
	personalChatScan(t, e, `SELECT title, updated_at FROM platform.assistant_conversation WHERE id = $1`, []any{conv1}, &title, &after)
	if title != "合同整理" || !after.Equal(before) {
		t.Fatalf("改名后 title=%q updated_at %v → %v", title, before, after)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.conversation.rename' AND user_id = $1`, alice); n != 1 {
		t.Fatalf("改名审计 = %d，want 1", n)
	}
	// 标题校验
	_, err = e.invoke(t, pa, "platform.assistant.conversation.rename", map[string]any{"conversationId": conv1, "title": "   "})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, pa, "platform.assistant.conversation.rename", map[string]any{"conversationId": conv1, "title": strings.Repeat("长", 81)})
	if err == nil {
		t.Fatal("超长标题应拒绝")
	}

	// 空列表
	carol := e.seedUser(t, uniq("personal_carol"))
	res = e.mustInvoke(t, principal(carol), "platform.assistant.conversation.list", nil)
	if items, ok := res["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("无会话时 items 应为空数组：%v", res)
	}
}
