package platform

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
)

// fakeConfirmed 记录确认后执行的能力调用。
type fakeConfirmed struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeConfirmed) InvokeConfirmed(_ context.Context, _ *contract.Principal, capID string, _ json.RawMessage, _ uuid.UUID) (*contract.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, capID)
	return &contract.Result{Value: map[string]any{"id": "r1"}}, nil
}

func (f *fakeConfirmed) n() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type wxConfirmEnv struct {
	*testEnv
	api   *fakeWechat
	now   *time.Time
	user  uuid.UUID
	bind  uuid.UUID
	owner string
	inv   *fakeConfirmed
	exec  *fakeBatchExecutor
	seq   int
}

func newWxConfirmEnv(t *testing.T) *wxConfirmEnv {
	t.Helper()
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	inv := &fakeConfirmed{}
	e := wechatTestEnv(t, api, &now)
	e.svc.d.Confirmed = inv
	ex := &fakeBatchExecutor{}
	e.svc.RegisterBatchExecutor("test_send", ex)
	user := e.seedUser(t, uniq("wx_cf"))
	id := bindWechat(t, e, api, user)
	// 员工在微信里和助理说过话（有近期的 context_token），才能主动推送
	e.exec(t, `UPDATE platform.agent_wechat_binding SET context_token = 'ctx-0', context_at = $2 WHERE id = $1`, id, now)
	return &wxConfirmEnv{testEnv: e, api: api, now: &now, user: user, bind: id, owner: ownerOf(user), inv: inv, exec: ex}
}

// say 让员工在微信里发一条消息并处理、投递，返回新发出的消息。
func (w *wxConfirmEnv) say(t *testing.T, text string) []string {
	t.Helper()
	w.seq++
	k := "s" + string(rune('a'+w.seq%26)) + uniq("")
	w.api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg(k, w.owner, "ctx-"+k, text)}, Buf: "c-" + k}}
	if err := w.svc.WechatPollOnce(context.Background(), w.bind); err != nil {
		t.Fatal(err)
	}
	return w.deliver(t)
}

func (w *wxConfirmEnv) deliver(t *testing.T) []string {
	t.Helper()
	before := len(w.api.texts())
	if _, err := w.svc.WechatDeliver(context.Background(), 20); err != nil {
		t.Fatal(err)
	}
	return w.api.texts()[before:]
}

// waitPushed 反复投递，直到发出的消息里出现 want（后台执行结束后才入队的结果消息用它等），返回期间发出的全部消息。
func (w *wxConfirmEnv) waitPushed(t *testing.T, want string) []string {
	t.Helper()
	var got []string
	deadline := time.Now().Add(15 * time.Second)
	for {
		got = append(got, w.deliver(t)...)
		if strings.Contains(strings.Join(got, "\n"), want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待微信消息 %q 超时，已发出：%q", want, got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitingTask 在控制台对话里建一个任务并让它停在一次工具调用上（与 Agent 循环一致）；
// 员工开着 "在微信里提醒我"（默认），等待时推到微信。不经微信发起，避免发起消息本身被当作对待确认项的回复。
func (w *wxConfirmEnv) waitingTask(t *testing.T, goal string) *Task {
	t.Helper()
	ctx := context.Background()
	conv := w.seedAgentConversation(t, w.user)
	id := w.createAgentTask(t, w.user, conv, func(in *CreateTaskInput) { in.Goal = goal }).ID
	lease := w.now.Add(5 * time.Minute)
	if _, err := w.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: id, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.BeginTurn(ctx, BeginTurnInput{TaskID: id, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"x"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.RecordTurnToolCalls(ctx, id, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.customer.create", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, w.testEnv, id, "call-1", "crm.customer.create", `{"name":"华东机电"}`)
	task, _ := w.svc.GetTask(ctx, id)
	return task
}

// askingTask 在控制台对话里建一个完成了一回合（有检查点）的任务，之后可进入追问 / 命令审批等待。
func (w *wxConfirmEnv) askingTask(t *testing.T, goal string) *Task {
	t.Helper()
	ctx := context.Background()
	conv := w.seedAgentConversation(t, w.user)
	task := w.createAgentTask(t, w.user, conv, func(in *CreateTaskInput) { in.Goal = goal })
	lease := w.now.Add(5 * time.Minute)
	if _, err := w.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: task.ID, Seq: 1, Response: json.RawMessage(`{}`),
		CheckpointMessages: json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"x"}]}]`)}); err != nil {
		t.Fatal(err)
	}
	return task
}

// confirmTask 让任务等待一项能力确认（新建客户），返回确认 ID 与推送到微信的消息。
func (w *wxConfirmEnv) confirmTask(t *testing.T, goal string) (*Task, uuid.UUID, []string) {
	t.Helper()
	task := w.waitingTask(t, goal)
	c := newConfirmation(w.user, "agent:"+task.ID.String(), "crm.customer.create", `{"name":"华东机电"}`)
	c.Channel, c.Risk, c.AgentOrigin = contract.ChannelAgent, contract.RiskMedium, contract.AgentOriginAutonomous
	c.CreatedAt, c.ExpiresAt = *w.now, w.now.Add(8*time.Hour)
	c.Preview = "将新建客户「华东机电」"
	if err := w.svc.CreateConfirmation(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingConfirmation, ID: c.ID.String()}}); err != nil {
		t.Fatal(err)
	}
	return task, c.ID, w.deliver(t)
}

func (w *wxConfirmEnv) state(t *testing.T, id uuid.UUID) (string, string) {
	t.Helper()
	var st, via string
	w.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, coalesce(decided_via, '') FROM platform.pending_confirmation WHERE id = $1`, id).Scan(&st, &via)
	})
	return st, via
}

// 能力确认：推送摘要与回复说明 → 回复 "同意。" → 以本人身份执行、任务继续、平台显示 "已在微信处理"。
func TestWechatConfirmCapability(t *testing.T) {
	w := newWxConfirmEnv(t)
	task, cid, pushed := w.confirmTask(t, "新建客户华东机电")
	if len(pushed) != 1 {
		t.Fatalf("推送 = %q", pushed)
	}
	msg := pushed[0]
	for _, want := range []string{"助理需要你确认", "新建客户", "将新建客户「华东机电」", `回复"同意"`, `回复"取消"`, "想改就直接说", "https://paas.example.com/assistant/c/"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("推送缺少 %q：%s", want, msg)
		}
	}
	if strings.Contains(msg, "【第") {
		t.Fatalf("只有一项时不带编号：%s", msg)
	}
	got := w.say(t, "同意。")
	if st, via := w.state(t, cid); st != "executed" || via != "wechat" || w.inv.n() != 1 {
		t.Fatalf("确认状态 %s / %s，执行 %d 次", st, via, w.inv.n())
	}
	if len(got) != 1 || !strings.Contains(got[0], "已同意") {
		t.Fatalf("回执 = %q", got)
	}
	if cur, _ := w.svc.GetTask(context.Background(), task.ID); cur.State != TaskRunning {
		t.Fatalf("任务应继续，实际 %s", cur.State)
	}
	if n := w.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, w.user); n != 1 {
		t.Fatal("" + "同意不应新建任务")
	}
	// 审计：决定来源为微信
	if n := w.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.decide' AND user_id = $1 AND channel = 'wechat'`, w.user); n != 1 {
		t.Fatalf("微信决定审计 = %d", n)
	}
	// 平台：显示已在微信处理
	res, err := w.invoke(t, principal(w.user), "platform.confirmation.view", map[string]any{"id": cid})
	if err != nil {
		t.Fatal(err)
	}
	if v := mustJSON(t, res.Value); v["decidedVia"] != "wechat" {
		t.Fatalf("view = %v", v)
	}
	// 再回 "同意"：已处理过
	got = w.say(t, "同意")
	if len(got) != 1 || !strings.Contains(got[0], "已经处理过了") {
		t.Fatalf("重复同意 = %q", got)
	}
	if w.inv.n() != 1 {
		t.Fatal("不应重复执行")
	}
}

// 拒绝；平台先处理后微信再回复；过期后回复。
func TestWechatConfirmRejectPlatformAndExpired(t *testing.T) {
	w := newWxConfirmEnv(t)
	task, cid, _ := w.confirmTask(t, "新建客户 A")
	got := w.say(t, "取消")
	if st, via := w.state(t, cid); st != "rejected" || via != "wechat" || w.inv.n() != 0 {
		t.Fatalf("拒绝后 %s / %s", st, via)
	}
	if len(got) != 1 || !strings.Contains(got[0], "已取消") {
		t.Fatalf("回执 = %q", got)
	}
	if cur, _ := w.svc.GetTask(context.Background(), task.ID); cur.State != TaskRunning {
		t.Fatalf("拒绝后任务应继续由助理说明，实际 %s", cur.State)
	}
	// 平台先处理
	_, cid2, _ := w.confirmTask(t, "新建客户 B")
	if _, err := w.invoke(t, principal(w.user), "platform.confirmation.decide", map[string]any{"id": cid2, "decision": "reject"}); err != nil {
		t.Fatal(err)
	}
	if _, via := w.state(t, cid2); via != "ui" {
		t.Fatalf("平台决定来源 = %s", via)
	}
	got = w.say(t, "同意")
	if len(got) != 1 || !strings.Contains(got[0], "已在平台处理") {
		t.Fatalf("平台已处理 = %q", got)
	}
	// 过期
	_, cid3, _ := w.confirmTask(t, "新建客户 C")
	*w.now = w.now.Add(9 * time.Hour)
	got = w.say(t, "同意")
	if len(got) != 1 || !strings.Contains(got[0], "这项已过期") {
		t.Fatalf("过期 = %q", got)
	}
	if st, _ := w.state(t, cid3); st != "pending" && st != "expired" {
		t.Fatalf("过期项不应被决定：%s", st)
	}
	if w.inv.n() != 0 {
		t.Fatal("过期不应执行")
	}
}

// 其他回复：最近一条确认作废，文字作为新指示交给助理（同一任务继续），不新建任务。
func TestWechatConfirmOtherReplyBecomesInstruction(t *testing.T) {
	w := newWxConfirmEnv(t)
	task, cid, _ := w.confirmTask(t, "通知大家改时间")
	w.say(t, "去掉王五再发")
	if st, via := w.state(t, cid); st != "rejected" || via != "wechat" {
		t.Fatalf("作废后 %s / %s", st, via)
	}
	if cur, _ := w.svc.GetTask(context.Background(), task.ID); cur.State != TaskRunning {
		t.Fatalf("任务应带新指示继续，实际 %s", cur.State)
	}
	var calls string
	w.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tool_calls::text FROM platform.agent_turn_record WHERE task_id = $1 AND seq = 1`, task.ID).Scan(&calls)
	})
	if !strings.Contains(calls, "去掉王五再发") {
		t.Fatalf("新指示未交给助理：%s", calls)
	}
	if n := w.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, w.user); n != 1 {
		t.Fatalf("不应新建任务，实际 %d", n)
	}
	// 没有待确认时，"同意" 等按普通消息交给助理（超过 24 小时的旧记录不再提示）
	*w.now = w.now.Add(25 * time.Hour)
	w.say(t, "好")
	if n := w.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, w.user); n != 2 {
		t.Fatalf("没有待确认时应新建任务，实际 %d", n)
	}
}

// 多个待确认：编号、"同意 N" 指定、"同意" 只作用于最近一条、"全部同意"、编号不存在。
func TestWechatConfirmNumbered(t *testing.T) {
	w := newWxConfirmEnv(t)
	_, c1, p1 := w.confirmTask(t, "任务一")
	_, c2, p2 := w.confirmTask(t, "任务二")
	if strings.Contains(p1[0], "【第") {
		t.Fatalf("第一项推送时只有一项：%s", p1[0])
	}
	if !strings.HasPrefix(p2[0], "【第 2 项待确认】") || !strings.Contains(p2[0], `回复"同意 2"`) || !strings.Contains(p2[0], `"全部同意"`) {
		t.Fatalf("第二项推送 = %s", p2[0])
	}
	got := w.say(t, "同意 5")
	if len(got) != 1 || !strings.Contains(got[0], "没有第 5 项") || !strings.Contains(got[0], "任务一") && !strings.Contains(got[0], "1.") {
		t.Fatalf("编号不存在 = %q", got)
	}
	w.say(t, "同意 1")
	if st, _ := w.state(t, c1); st != "executed" {
		t.Fatalf("第 1 项应执行，实际 %s", st)
	}
	if st, _ := w.state(t, c2); st != "pending" {
		t.Fatalf("第 2 项不应受影响，实际 %s", st)
	}
	_, c3, p3 := w.confirmTask(t, "任务三")
	if !strings.HasPrefix(p3[0], "【第 3 项待确认】") {
		t.Fatalf("编号在处理完之前不变、新项接着编：%s", p3[0])
	}
	// "同意" 只作用于最近一条
	w.say(t, "同意")
	if st, _ := w.state(t, c3); st != "executed" {
		t.Fatalf("最近一条应执行，实际 %s", st)
	}
	if st, _ := w.state(t, c2); st != "pending" {
		t.Fatalf("较早一条不受影响，实际 %s", st)
	}
	_, c4, _ := w.confirmTask(t, "任务四")
	got = w.say(t, "全部同意")
	for _, id := range []uuid.UUID{c2, c4} {
		if st, _ := w.state(t, id); st != "executed" {
			t.Fatalf("全部同意后 %s 状态 %s", id, st)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "2 项都已同意") {
		t.Fatalf("全部同意回执 = %q", got)
	}
}

// 命令审批：推送命令要点，回复同意按 "允许执行" 回答，取消按 "不执行"。
func TestWechatConfirmCommandApproval(t *testing.T) {
	w := newWxConfirmEnv(t)
	ctx := context.Background()
	for _, tc := range []struct {
		reply, want string
		approved    bool
	}{{"ok", "已允许", true}, {"不同意", "不执行了", false}} {
		task := w.askingTask(t, "抓取网页 "+tc.reply)
		qid, qs := agentBashApprovalQuestion(&Task{Source: []string{SourceSandboxOutput}}, "curl https://example.com/report.csv")
		if _, err := w.svc.AppendTaskEvent(ctx, task.ID, TaskEventToolResult, map[string]any{"questions": qs}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingUser, Trigger: TriggerAskUser,
			Waiting: &WaitingFor{Type: WaitingUser, ID: qid}}); err != nil {
			t.Fatal(err)
		}
		pushed := w.deliver(t)
		if len(pushed) != 1 || !strings.Contains(pushed[0], "curl https://example.com/report.csv") || !strings.Contains(pushed[0], `回复"同意"`) {
			t.Fatalf("命令审批推送 = %q", pushed)
		}
		got := w.say(t, tc.reply)
		if len(got) != 1 || !strings.Contains(got[0], tc.want) {
			t.Fatalf("回执 = %q", got)
		}
		cur, _ := w.svc.GetTask(ctx, task.ID)
		if cur.State != TaskRunning {
			t.Fatalf("回答后任务应继续，实际 %s", cur.State)
		}
		if has := strings.Contains(string(cur.Used), strings.TrimPrefix(qid, agentBashApprovePrefix)); has != tc.approved {
			t.Fatalf("命令许可 = %s", cur.Used)
		}
	}
}

// 批量确认：推送名单与内容要点；回复 "发送" 后逐项执行并把结果发回微信；审计带微信来源。
func TestWechatConfirmBatch(t *testing.T) {
	w := newWxConfirmEnv(t)
	task := w.waitingTask(t, "通知评审会改时间")
	out, err := w.svc.CreateBatchConfirmation(context.Background(), BatchConfirmationInput{UserID: w.user, TaskID: task.ID, Executor: "test_send",
		Title: "通过飞书发送 3 条消息", Action: "发送", Items: sendItems()})
	if err != nil {
		t.Fatal(err)
	}
	waitOnBatch(t, w.testEnv, task, out.ConfirmationID)
	pushed := w.deliver(t)
	if len(pushed) != 1 {
		t.Fatalf("推送 = %q", pushed)
	}
	for _, want := range []string{"通过飞书发送 3 条消息", "发给：张三、李四、王五", "内容：各位好，周五 15:00 的评审会改到周六。", "其中 1 项的内容不同",
		`回复"同意"发送，回复"取消"不发送`, "在平台查看完整内容"} {
		if !strings.Contains(pushed[0], want) {
			t.Fatalf("批量推送缺少 %q：%s", want, pushed[0])
		}
	}
	w.say(t, "发送")
	st := waitBatchDone(t, w.testEnv, out.ConfirmationID)
	if st.Succeeded != 2 || st.Failed != 1 || st.DecidedVia != "wechat" {
		t.Fatalf("批量结果 = %+v", st)
	}
	got := w.waitPushed(t, "已发送 2 条")
	if len(got) != 1 || !strings.Contains(got[0], "已发送 2 条，1 条没发出去") || !strings.Contains(got[0], "李四：对方不在通讯录里") || !strings.Contains(got[0], "重试") {
		t.Fatalf("结果消息 = %q", got)
	}
	if n := w.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1 AND args->>'via' = 'wechat'`, w.user); n != 3 {
		t.Fatalf("逐项审计（微信来源）= %d", n)
	}
}

// 优先级：同时有待确认与待回答的提问时，"同意" 作用于确认，提问保持等待。
func TestWechatConfirmBeforeQuestion(t *testing.T) {
	w := newWxConfirmEnv(t)
	ctx := context.Background()
	// 微信会话里的追问（员工在微信里交代的事）
	w.say(t, "整理拜访记录")
	var askID uuid.UUID
	w.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_task WHERE user_id = $1 AND goal = '整理拜访记录'`, w.user).Scan(&askID)
	})
	lease := w.now.Add(5 * time.Minute)
	if _, err := w.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: askID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.BeginTurn(ctx, BeginTurnInput{TaskID: askID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: askID, Seq: 1, Response: json.RawMessage(`{}`),
		CheckpointMessages: json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"x"}]}]`)}); err != nil {
		t.Fatal(err)
	}
	asking, _ := w.svc.GetTask(ctx, askID)
	if _, err := w.svc.AppendTaskEvent(ctx, asking.ID, TaskEventToolResult, map[string]any{"questions": []map[string]any{{"id": "q1", "text": "按客户还是按日期？"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: asking.ID, To: TaskWaitingUser, Trigger: TriggerAskUser,
		Waiting: &WaitingFor{Type: WaitingUser, ID: "ask_1"}}); err != nil {
		t.Fatal(err)
	}
	w.deliver(t)
	_, cid, _ := w.confirmTask(t, "新建客户")
	w.say(t, "同意")
	if st, _ := w.state(t, cid); st != "executed" {
		t.Fatalf("确认应先处理，实际 %s", st)
	}
	if cur, _ := w.svc.GetTask(ctx, asking.ID); cur.State != TaskWaitingUser {
		t.Fatalf("提问应保持等待，实际 %s", cur.State)
	}
	// 没有待确认后，下一条才作为回答
	w.say(t, "按客户")
	if cur, _ := w.svc.GetTask(ctx, asking.ID); cur.State != TaskRunning {
		t.Fatalf("之后的消息应作为回答，实际 %s", cur.State)
	}
}
