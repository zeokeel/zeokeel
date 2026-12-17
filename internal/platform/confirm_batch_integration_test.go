package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeBatchExecutor 是测试用执行器（ADR-387）：按 payload 的 fail 字段决定失败；记录每次执行的 payload。
type fakeBatchExecutor struct {
	mu    sync.Mutex
	calls []string
	runs  []BatchRun
	// failOnce：这些 payload.key 只在第一次执行时失败（测试 "重试失败的"）。
	failOnce map[string]bool
}

func (f *fakeBatchExecutor) ExecuteBatchItem(_ context.Context, run BatchRun, item BatchItem) error {
	var p struct {
		Key  string `json:"key"`
		Fail string `json:"fail"`
	}
	_ = json.Unmarshal(item.Payload, &p)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, p.Key)
	f.runs = append(f.runs, run)
	if f.failOnce[p.Key] {
		delete(f.failOnce, p.Key)
		return errors.New(p.Fail)
	}
	if p.Fail != "" && f.failOnce == nil {
		return errors.New(p.Fail)
	}
	return nil
}

func (f *fakeBatchExecutor) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// batchTaskEnv 准备一个在 connector_send 调用上等待的 Agent 任务（与 Agent 循环遇到 confirmation_required 时一致）。
func batchTaskEnv(t *testing.T, e *testEnv, user uuid.UUID) (*Task, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"通知大家改时间"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "connector_send", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "connector_send", `{"connector":"lark"}`)
	return task, conv
}

func waitOnBatch(t *testing.T, e *testEnv, task *Task, id uuid.UUID) {
	t.Helper()
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingConfirmation, ID: id.String()}}); err != nil {
		t.Fatal(err)
	}
}

func sendItems() []BatchItem {
	return []BatchItem{
		{Target: "张三", Content: "各位好，周五 15:00 的评审会改到周六。", Payload: json.RawMessage(`{"key":"a"}`)},
		{Target: "李四", Content: "各位好，周五 15:00 的评审会改到周六。", Payload: json.RawMessage(`{"key":"b","fail":"对方不在通讯录里"}`)},
		{Target: "王五", Content: "王五你好，周五 15:00 的评审会改到周六。", Diff: "称呼不同", Payload: json.RawMessage(`{"key":"c"}`)},
	}
}

// 等到批量确认离开 approved（后台逐项执行结束）。
func waitBatchDone(t *testing.T, e *testEnv, id uuid.UUID) *BatchStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st, err := e.svc.BatchConfirmationResults(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if st.Status != ConfirmationApproved && st.Status != ConfirmationPending {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("批量确认未在时限内执行完")
	return nil
}

func waitTaskState(t *testing.T, e *testEnv, id uuid.UUID, want TaskState) *Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		cur, err := e.svc.GetTask(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if cur.State == want || time.Now().After(deadline) {
			return cur
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func batchEnv(t *testing.T, ex *fakeBatchExecutor) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	e.svc.RegisterBatchExecutor("test_send", ex)
	return e
}

// 完整流程：创建（冻结）→ 待我处理标题 → 查看 → 全部发送（勾选会话内免确认）→ 逐项执行与结果 → 回灌任务 → 审计 → 重试失败的。
func TestBatchConfirmationFullFlow(t *testing.T) {
	ex := &fakeBatchExecutor{failOnce: map[string]bool{"b": true}}
	e := batchEnv(t, ex)
	ctx := context.Background()
	user := e.seedUser(t, uniq("batch_u"))
	task, conv := batchTaskEnv(t, e, user)

	created, err := e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{
		UserID: user, TaskID: task.ID, Executor: "test_send", Title: "通过飞书发送 3 条消息", Action: "发送",
		Identity: "以你本人的名义发送", Note: "发出后不能撤回", RuleKey: "lark|abc", RuleLabel: "飞书 · 张三等 3 人", Items: sendItems(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Ruled || created.ConfirmationID == uuid.Nil {
		t.Fatalf("没有规则时应等待确认: %+v", created)
	}
	// 交给 Agent 循环的错误：confirmation_required + confirmationId
	ce := contract.AsError(BatchConfirmationRequired(created.ConfirmationID))
	if ce.Code != contract.CodeConfirmationRequired || ce.Details["confirmationId"] != created.ConfirmationID.String() {
		t.Fatalf("BatchConfirmationRequired = %+v", ce)
	}
	waitOnBatch(t, e, task, created.ConfirmationID)
	id := created.ConfirmationID

	// 待我处理：标题用批量确认的标题，不出现能力 ID
	res, err := e.invoke(t, principal(user), "platform.me.pending", nil)
	if err != nil {
		t.Fatal(err)
	}
	pend := mustJSON(t, res.Value)
	b, _ := json.Marshal(pend["assistant"])
	if !strings.Contains(string(b), "助理需要你确认：通过飞书发送 3 条消息") || strings.Contains(string(b), "platform.batch") {
		t.Fatalf("待我处理 = %s", b)
	}
	res, err = e.invoke(t, principal(user), "platform.confirmation.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(res.Value)
	if !strings.Contains(string(b), `"title":"通过飞书发送 3 条消息"`) {
		t.Fatalf("我的待确认 = %s", b)
	}

	// 查看：批量详情（名单、正文、差异），不暴露 payload
	res, err = e.invoke(t, principal(user), "platform.confirmation.view", map[string]any{"id": id})
	if err != nil {
		t.Fatal(err)
	}
	v := mustJSON(t, res.Value)
	if v["kind"] != "batch" || v["title"] != "通过飞书发送 3 条消息" {
		t.Fatalf("view = %v", v)
	}
	bt := v["batch"].(map[string]any)
	if bt["action"] != "发送" || bt["identity"] != "以你本人的名义发送" || bt["note"] != "发出后不能撤回" || bt["ruleAvailable"] != true ||
		bt["mainContent"] != "各位好，周五 15:00 的评审会改到周六。" || bt["total"] != float64(3) {
		t.Fatalf("batch = %v", bt)
	}
	items := bt["items"].([]any)
	if len(items) != 3 || items[2].(map[string]any)["differs"] != true || items[0].(map[string]any)["differs"] != false ||
		items[2].(map[string]any)["diff"] != "称呼不同" {
		t.Fatalf("items = %v", items)
	}
	vb, _ := json.Marshal(v)
	if strings.Contains(string(vb), "payload") || strings.Contains(string(vb), `"key":"a"`) {
		t.Fatalf("view 不应暴露执行参数: %s", vb)
	}
	// 他人不能查看 / 决定
	other := e.seedUser(t, uniq("batch_o"))
	if _, err := e.invoke(t, principal(other), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"}); err == nil {
		t.Fatal("他人不能决定")
	}

	// 全部发送 + 会话内免确认
	res, err = e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve", "rememberRule": true})
	if err != nil {
		t.Fatal(err)
	}
	if st := mustJSON(t, res.Value)["status"]; st != "approved" && st != "executed" {
		t.Fatalf("decide 状态 = %v", st)
	}
	st := waitBatchDone(t, e, id)
	if st.Status != ConfirmationExecuted || st.Succeeded != 2 || st.Failed != 1 || st.Total != 3 || st.DecidedVia != "ui" {
		t.Fatalf("结果 = %+v", st)
	}
	if st.Items[1].Status != "failed" || st.Items[1].Error != "对方不在通讯录里" || st.Items[0].Status != "done" {
		t.Fatalf("逐项结果 = %+v", st.Items)
	}
	if got := ex.called(); strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("执行顺序 = %v", got)
	}
	if ex.runs[0].UserID != user || ex.runs[0].ConfirmationID != id || ex.runs[0].Via != "ui" {
		t.Fatalf("BatchRun = %+v", ex.runs[0])
	}
	// 回灌任务：任务继续，工具结果含逐项结果（回灌紧随结束之后，稍等）
	cur := waitTaskState(t, e, task.ID, TaskRunning)
	if cur.State != TaskRunning {
		t.Fatalf("执行完应回灌并继续，实际 %s", cur.State)
	}
	var calls string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tool_calls::text FROM platform.agent_turn_record WHERE task_id = $1 AND seq = 1`, task.ID).Scan(&calls)
	})
	if !strings.Contains(calls, `succeeded`) || !strings.Contains(calls, "对方不在通讯录里") {
		t.Fatalf("回灌结果 = %s", calls)
	}
	// 审计：每项一条，带确认来源；不含正文
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1 AND args->>'via' = 'ui'`, user); n != 3 {
		t.Fatalf("逐项审计 = %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND args::text LIKE '%评审会%'`); n != 0 {
		t.Fatal("审计不应含正文")
	}
	// 会话规则已记下
	var rules string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(batch_rules::text, '') FROM platform.assistant_conversation WHERE id = $1`, conv).Scan(&rules)
	})
	if !strings.Contains(rules, "lark|abc") {
		t.Fatalf("会话规则 = %q", rules)
	}
	// 已结束后再决定：conflict
	if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"}); err == nil {
		t.Fatal("重复决定应失败")
	}
	// 重试失败的：只重试失败项
	if _, err := e.invoke(t, principal(other), "platform.confirmation.retry_failed", map[string]any{"id": id}); err == nil {
		t.Fatal("他人不能重试")
	}
	if _, err := e.invoke(t, principal(user), "platform.confirmation.retry_failed", map[string]any{"id": id}); err != nil {
		t.Fatal(err)
	}
	st = waitBatchDone(t, e, id)
	if st.Succeeded != 3 || st.Failed != 0 || st.Status != ConfirmationExecuted {
		t.Fatalf("重试后 = %+v", st)
	}
	if got := ex.called(); strings.Join(got, ",") != "a,b,c,b" {
		t.Fatalf("重试只应执行失败项: %v", got)
	}
	// 没有失败项时不能重试
	if _, err := e.invoke(t, principal(user), "platform.confirmation.retry_failed", map[string]any{"id": id}); err == nil {
		t.Fatal("没有失败项时重试应失败")
	}
}

// 会话里已有同键规则：直接执行（decided_via = rule），同步返回逐项结果；不同目标集合仍要确认。
func TestBatchConfirmationSessionRule(t *testing.T) {
	ex := &fakeBatchExecutor{}
	e := batchEnv(t, ex)
	ctx := context.Background()
	user := e.seedUser(t, uniq("batch_rule"))
	task, conv := batchTaskEnv(t, e, user)
	e.exec(t, `UPDATE platform.assistant_conversation SET batch_rules = '[{"key":"lark|abc","label":"飞书 · 张三等","at":"2026-12-16T00:00:00Z"}]' WHERE id = $1`, conv)
	items := []BatchItem{{Target: "张三", Content: "好", Payload: json.RawMessage(`{"key":"a"}`)}, {Target: "李四", Content: "好", Payload: json.RawMessage(`{"key":"b","fail":"超时"}`)}}
	out, err := e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{UserID: user, TaskID: task.ID, Executor: "test_send", Title: "发 2 条", RuleKey: "lark|abc", Items: items})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Ruled || out.Status == nil || out.Status.Succeeded != 1 || out.Status.Failed != 1 || out.Status.DecidedVia != "rule" {
		t.Fatalf("命中规则应直接执行: %+v", out)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1 AND args->>'via' = 'rule'`, user); n != 2 {
		t.Fatalf("规则执行审计 = %d", n)
	}
	// 不同目标集合：仍要确认
	out, err = e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{UserID: user, TaskID: task.ID, Executor: "test_send", Title: "发 2 条", RuleKey: "lark|other", Items: items})
	if err != nil || out.Ruled {
		t.Fatalf("不同目标集合应要确认: %+v %v", out, err)
	}
	// 其他对话不受影响
	task2, _ := batchTaskEnv(t, e, user)
	out, err = e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{UserID: user, TaskID: task2.ID, Executor: "test_send", Title: "发 2 条", RuleKey: "lark|abc", Items: items})
	if err != nil || out.Ruled {
		t.Fatalf("规则只在本对话有效: %+v %v", out, err)
	}
}

// 不发送 / 修改：不执行任何项，回灌给助理；修改带上员工的要求。
func TestBatchConfirmationRejectAndModify(t *testing.T) {
	ex := &fakeBatchExecutor{}
	e := batchEnv(t, ex)
	ctx := context.Background()
	user := e.seedUser(t, uniq("batch_rej"))
	for _, tc := range []struct {
		args    map[string]any
		want    string
		decided string
	}{
		{map[string]any{"decision": "reject"}, "拒绝", "rejected"},
		{map[string]any{"decision": "modify", "instruction": "去掉王五再发"}, "去掉王五再发", "rejected"},
	} {
		task, _ := batchTaskEnv(t, e, user)
		out, err := e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{UserID: user, TaskID: task.ID, Executor: "test_send", Title: "发 3 条", Items: sendItems()})
		if err != nil {
			t.Fatal(err)
		}
		waitOnBatch(t, e, task, out.ConfirmationID)
		tc.args["id"] = out.ConfirmationID
		res, err := e.invoke(t, principal(user), "platform.confirmation.decide", tc.args)
		if err != nil {
			t.Fatal(err)
		}
		if mustJSON(t, res.Value)["status"] != tc.decided {
			t.Fatalf("状态 = %v", res.Value)
		}
		cur, _ := e.svc.GetTask(ctx, task.ID)
		if cur.State != TaskRunning {
			t.Fatalf("拒绝 / 修改后任务应继续，实际 %s", cur.State)
		}
		var calls string
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT tool_calls::text FROM platform.agent_turn_record WHERE task_id = $1 AND seq = 1`, task.ID).Scan(&calls)
		})
		if !strings.Contains(calls, tc.want) {
			t.Fatalf("回灌 = %s", calls)
		}
	}
	if len(ex.called()) != 0 {
		t.Fatal("拒绝 / 修改不应执行")
	}
	// modify 必须带要求
	task, _ := batchTaskEnv(t, e, user)
	out, _ := e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{UserID: user, TaskID: task.ID, Executor: "test_send", Title: "发", Items: sendItems()})
	waitOnBatch(t, e, task, out.ConfirmationID)
	if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": out.ConfirmationID, "decision": "modify"}); err == nil {
		t.Fatal("修改必须说明怎么改")
	}
	// 单项确认不支持 modify 以外的批量专属字段也不受影响：rememberRule 对没有 ruleKey 的批量无效
	if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": out.ConfirmationID, "decision": "approve", "rememberRule": true}); err != nil {
		t.Fatal(err)
	}
	waitBatchDone(t, e, out.ConfirmationID)
	if n := e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE id = $1 AND batch_rules IS NOT NULL`, task.ConversationID); n != 0 {
		t.Fatal("没有规则键时不应写规则")
	}
}

// 校验：执行器未注册、空批次、超量、他人任务、已结束任务。
func TestBatchConfirmationValidation(t *testing.T) {
	e := batchEnv(t, &fakeBatchExecutor{})
	ctx := context.Background()
	user := e.seedUser(t, uniq("batch_val"))
	task, _ := batchTaskEnv(t, e, user)
	other := e.seedUser(t, uniq("batch_val_o"))
	many := make([]BatchItem, 201)
	for i := range many {
		many[i] = BatchItem{Target: "x", Content: "y", Payload: json.RawMessage(`{}`)}
	}
	for name, in := range map[string]BatchConfirmationInput{
		"未注册执行器": {UserID: user, TaskID: task.ID, Executor: "nope", Title: "t", Items: sendItems()},
		"空批次":    {UserID: user, TaskID: task.ID, Executor: "test_send", Title: "t"},
		"超量":     {UserID: user, TaskID: task.ID, Executor: "test_send", Title: "t", Items: many},
		"他人任务":   {UserID: other, TaskID: task.ID, Executor: "test_send", Title: "t", Items: sendItems()},
		"无标题":    {UserID: user, TaskID: task.ID, Executor: "test_send", Items: sendItems()},
	} {
		if _, err := e.svc.CreateBatchConfirmation(ctx, in); err == nil {
			t.Errorf("%s 应失败", name)
		}
	}
}

// 冻结：确认后内容被改动（args 与 args_hash 不符）的不执行。
func TestBatchConfirmationFrozen(t *testing.T) {
	ex := &fakeBatchExecutor{}
	e := batchEnv(t, ex)
	ctx := context.Background()
	user := e.seedUser(t, uniq("batch_frz"))
	task, _ := batchTaskEnv(t, e, user)
	out, err := e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{UserID: user, TaskID: task.ID, Executor: "test_send", Title: "发 3 条", Items: sendItems()})
	if err != nil {
		t.Fatal(err)
	}
	waitOnBatch(t, e, task, out.ConfirmationID)
	e.exec(t, `UPDATE platform.pending_confirmation SET args = jsonb_set(args, '{items,0,content}', '"偷换的内容"') WHERE id = $1`, out.ConfirmationID)
	if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": out.ConfirmationID, "decision": "approve"}); err != nil {
		t.Fatal(err)
	}
	st := waitBatchDone(t, e, out.ConfirmationID)
	if st.Status != ConfirmationFailed || st.Succeeded != 0 || len(ex.called()) != 0 {
		t.Fatalf("内容被改动后不应执行: %+v calls=%v", st, ex.called())
	}
}

// 进程中断：approved 超过 5 分钟没有进展的批量确认，未执行的项记 "执行中断"。
func TestBatchConfirmationCleanupInterrupted(t *testing.T) {
	e := batchEnv(t, &fakeBatchExecutor{})
	ctx := context.Background()
	user := e.seedUser(t, uniq("batch_cln"))
	task, _ := batchTaskEnv(t, e, user)
	out, err := e.svc.CreateBatchConfirmation(ctx, BatchConfirmationInput{UserID: user, TaskID: task.ID, Executor: "test_send", Title: "发 3 条", Items: sendItems()})
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.pending_confirmation SET status = 'approved', decided_via = 'ui', decided_at = now() - interval '10 minutes',
 progress_at = now() - interval '6 minutes', item_results = '[{"index":0,"status":"done"}]' WHERE id = $1`, out.ConfirmationID)
	if _, err := e.svc.CleanupConfirmations(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := e.svc.BatchConfirmationResults(ctx, out.ConfirmationID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != ConfirmationExecuted || st.Succeeded != 1 || st.Failed != 2 || !strings.Contains(st.Items[1].Error, "执行中断") {
		t.Fatalf("中断恢复 = %+v", st)
	}
}
