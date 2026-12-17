package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ADR-246：platform.confirmation.list（本人待确认）与 platform.me.pending（待我处理汇总）。
func TestMePendingAndConfirmationList(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) {
		d.Catalog = fakeCatalog{"crm.customer.create": {Title: "新建客户", App: "crm"}, "crm.customer.delete": {Title: "删除客户", App: "crm"}}
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("pending_u"))
	other := e.seedUser(t, uniq("pending_o"))
	e.ensureNamedApp(t, "crm") // 共享部署：只插 platform.app 行会让其他测试找不到 crm 应用角色
	e.exec(t, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, 'crm', '客户关系管理', 'active', $2, now())
ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name`, uuid.Must(uuid.NewV7()), user)
	p := principal(user)

	// 空：全部为 0
	empty := e.mustInvoke(t, p, "platform.me.pending", nil)
	if empty["total"].(float64) != 0 {
		t.Fatalf("空的待我处理 = %v", empty)
	}

	running := func(conv uuid.UUID, goal string) *Task {
		task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = goal })
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
			t.Fatal(err)
		}
		return task
	}
	// 助理在问你
	convAsk := e.seedAgentConversation(t, user)
	ask := running(convAsk, "整理拜访记录")
	if _, err := e.svc.AppendTaskEvent(ctx, ask.ID, TaskEventToolResult, map[string]any{"questions": []map[string]any{{"id": "q1", "text": "按客户还是按日期？"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: ask.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q1"}}); err != nil {
		t.Fatal(err)
	}
	// 助理等你确认（Agent 发起的确认只计入 assistant 组）
	convConf := e.seedAgentConversation(t, user)
	confTask := running(convConf, "新建客户张三")
	ac := newConfirmation(user, "agent:"+confTask.ID.String(), "crm.customer.create", `{"name":"张三"}`)
	ac.Channel = contract.ChannelAgent
	if err := e.svc.CreateConfirmation(ctx, ac); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: confTask.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: ac.ID.String()}}); err != nil {
		t.Fatal(err)
	}
	// 等流程审批（他人审批）：不计入
	convAp := e.seedAgentConversation(t, user)
	apTask := running(convAp, "提交采购申请")
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: apTask.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: "ap-1"}}); err != nil {
		t.Fatal(err)
	}
	// 被暂停（最近）：计入；已被同会话的新任务取代的等待：不计入
	convBlocked := e.seedAgentConversation(t, user)
	bl := running(convBlocked, "汇总回款")
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: bl.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	convOld := e.seedAgentConversation(t, user)
	old := running(convOld, "旧的问题")
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: old.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	_ = e.createAgentTask(t, user, convOld, func(in *CreateTaskInput) { in.Goal = "新的问题" })

	// MCP 客户端发起的待确认（本人）、他人的、已过期的
	mc := newConfirmation(user, "client-mcp", "crm.customer.delete", `{"id":"r1"}`)
	if err := e.svc.CreateConfirmation(ctx, mc); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateConfirmation(ctx, newConfirmation(other, "client-mcp", "crm.customer.delete", `{"id":"r2"}`)); err != nil {
		t.Fatal(err)
	}
	expired := newConfirmation(user, "client-mcp", "crm.customer.delete", `{"id":"r3"}`)
	expired.CreatedAt, expired.ExpiresAt = time.Now().Add(-time.Hour), time.Now().Add(-time.Minute)
	if err := e.svc.CreateConfirmation(ctx, expired); err != nil {
		t.Fatal(err)
	}
	// 外部待办
	e.exec(t, `INSERT INTO platform.todo (id, user_id, source, system, env, ref_id, title, url, status, created_at, updated_at)
VALUES ($1, $2, 'external', 'erp', 'prod', $3, '采购订单待确认', 'https://erp.example.com/po/1', 'open', now(), now())`, uuid.Must(uuid.NewV7()), user, uniq("po"))

	// confirmation.list：本人全部未过期待确认（含助理发起的），业务化标题
	cl := e.mustInvoke(t, p, "platform.confirmation.list", nil)
	items := cl["items"].([]any)
	if len(items) != 2 || cl["count"].(float64) != 2 {
		t.Fatalf("confirmation.list = %v", cl)
	}
	byID := map[string]map[string]any{}
	for _, it := range items {
		m := it.(map[string]any)
		byID[m["id"].(string)] = m
	}
	if m := byID[mc.ID.String()]; m == nil || m["title"] != "在客户关系管理里删除客户" || m["source"] != "client" || m["appName"] != "客户关系管理" {
		t.Fatalf("客户端确认 = %v", m)
	}
	if m := byID[ac.ID.String()]; m == nil || m["source"] != "agent" || m["taskId"] != confTask.ID.String() || m["conversationId"] != convConf.String() || m["clientName"] != "助理" {
		t.Fatalf("助理确认 = %v", m)
	}

	// me.pending：assistant 3（追问、确认、暂停），confirmations 1（只含客户端），todos 1
	out := e.mustInvoke(t, p, "platform.me.pending", nil)
	as := out["assistant"].(map[string]any)
	if as["count"].(float64) != 3 {
		t.Fatalf("assistant = %v", as)
	}
	kinds := map[string]map[string]any{}
	for _, it := range as["items"].([]any) {
		m := it.(map[string]any)
		kinds[m["kind"].(string)] = m
	}
	if m := kinds["question"]; m == nil || m["title"] != "助理在问你：按客户还是按日期？" || m["conversationId"] != convAsk.String() || m["taskId"] != ask.ID.String() || m["expiresAt"] == nil {
		t.Fatalf("追问项 = %v", m)
	}
	if m := kinds["confirm"]; m == nil || m["title"] != "助理需要你确认：在客户关系管理里新建客户" {
		t.Fatalf("确认项 = %v", m)
	}
	if m := kinds["blocked"]; m == nil || m["taskId"] != bl.ID.String() {
		t.Fatalf("暂停项 = %v", m)
	}
	cf := out["confirmations"].(map[string]any)
	if cf["count"].(float64) != 1 || cf["items"].([]any)[0].(map[string]any)["id"] != mc.ID.String() {
		t.Fatalf("confirmations = %v", cf)
	}
	td := out["todos"].(map[string]any)
	if td["count"].(float64) != 1 || len(td["items"].([]any)) != 1 || td["approvals"].(float64) != 0 {
		t.Fatalf("todos = %v", td)
	}
	if out["total"].(float64) != 5 {
		t.Fatalf("total = %v", out["total"])
	}

	// 示例可执行且输出符合 outputSchema（TestContractAllSpecs 的同一检查）
	for _, id := range []string{"platform.me.pending", "platform.confirmation.list"} {
		spec, _ := e.svc.Spec(id)
		checkExamples(t, spec, p)
	}

	// 仅界面
	if _, err := e.invoke(t, &contract.Principal{UserID: user, ClientID: "c", Channel: contract.ChannelMCP}, "platform.me.pending", nil); err == nil {
		t.Fatal("非界面通道应不可用")
	}
}
