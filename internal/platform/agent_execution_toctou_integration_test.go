package platform

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// blockingInvoker 在 InvokeConfirmed 内阻塞，用于确定性地制造“执行进行中”窗口（TOCTOU 测试）。
type blockingInvoker struct {
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
	once    sync.Once
	res     *contract.Result
	err     error
	calls   int
}

func (b *blockingInvoker) InvokeConfirmed(context.Context, *contract.Principal, string, json.RawMessage, uuid.UUID) (*contract.Result, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	b.once.Do(func() { close(b.started) })
	<-b.release
	return b.res, b.err
}

// mustTaskUsed 读取任务 used JSON。
func mustTaskUsed(t *testing.T, e *testEnv, taskID uuid.UUID) json.RawMessage {
	t.Helper()
	raw := e.browserQueryOne(t, `SELECT used::text FROM platform.agent_task WHERE id = $1`, taskID)
	if raw == "" {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(raw)
}

// 审计 H4-3：确认执行占位期间取消被拒绝（不出现“已取消但仍执行”）；执行完成并回灌后可正常取消。
func TestAgentConfirmationExecutionSerializesCancel(t *testing.T) {
	b := &blockingInvoker{started: make(chan struct{}), release: make(chan struct{}), res: &contract.Result{Value: map[string]any{"deleted": true, "id": "r1"}}}
	e := newTestEnv(t, func(d *Deps) {
		d.Confirmed = b
		d.Catalog = fakeCatalog{"crm.opportunity.delete": {Title: "删除商机", App: "crm", Input: json.RawMessage(`{"type":"object"}`)}}
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("toctou_c_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"删除商机 r1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.opportunity.delete", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.opportunity.delete", `{"id":"r1"}`)
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-toctou"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	decideDone := make(chan error, 1)
	go func() {
		_, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
		decideDone <- err
	}()
	select {
	case <-b.started:
	case <-time.After(5 * time.Second):
		t.Fatal("确认执行未开始")
	}
	// 执行进行中：取消必须被拒绝（占位生效），不能取消后仍执行。
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err == nil {
		t.Fatal("执行进行中取消应返回 conflict")
	} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "正在执行") {
		t.Fatalf("取消错误应 conflict 且提示正在执行: %v", err)
	}
	close(b.release)
	select {
	case err := <-decideDone:
		if err != nil {
			t.Fatalf("decide: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("decide 未完成")
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskRunning {
		t.Fatalf("执行+回灌后应 running: %s err=%+v", cur.State, cur.Error)
	}
	if ex := parseAgentExecuting(mustTaskUsed(t, e, task.ID)); ex != "" {
		t.Fatalf("执行占位应已释放: %q", ex)
	}
	// 执行完成后再取消：正常成功。
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("执行完成后取消应成功: %v", err)
	}
	if b.calls != 1 {
		t.Fatalf("能力执行次数 = %d，want 1", b.calls)
	}
}

// 审计 H4-3：执行前先取消 → 确认执行被拒绝且不调用能力；执行失败时占位释放、任务仍可取消。
func TestAgentConfirmationCancelBeforeExecutionAndFailureReleasesReservation(t *testing.T) {
	t.Run("先取消后执行：不执行", func(t *testing.T) {
		b := &blockingInvoker{started: make(chan struct{}), release: make(chan struct{}), res: &contract.Result{Value: map[string]any{"id": "r1"}}}
		e := newTestEnv(t, func(d *Deps) {
			d.Confirmed = b
			d.Catalog = fakeCatalog{"crm.opportunity.delete": {Title: "删除商机", App: "crm", Input: json.RawMessage(`{"type":"object"}`)}}
		})
		ctx := context.Background()
		user := e.seedUser(t, uniq("toctou_pre_u"))
		conv := e.seedAgentConversation(t, user)
		task := e.createAgentTask(t, user, conv)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"删除商机 r1"}]}]}`)}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.opportunity.delete", SideEffect: true}}); err != nil {
			t.Fatal(err)
		}
		recordWaitingToolUse(t, e, task.ID, "call-1", "crm.opportunity.delete", `{"id":"r1"}`)
		c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-toctou2"}`)
		c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
		if err := e.svc.CreateConfirmation(ctx, c); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
			TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
			Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
			t.Fatal(err)
		}
		if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"}); err == nil {
			t.Fatal("任务已取消后确认不得执行")
		}
		if b.calls != 0 {
			t.Fatalf("取消后不得调用能力: calls=%d", b.calls)
		}
	})
	t.Run("执行失败释放占位且可取消", func(t *testing.T) {
		e := newTestEnv(t)
		ctx := context.Background()
		user := e.seedUser(t, uniq("toctou_err_u"))
		conv := e.seedAgentConversation(t, user)
		task := e.createAgentTask(t, user, conv)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同"}]}]}`)}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
			TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
			Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-err"},
		}); err != nil {
			t.Fatal(err)
		}
		_, err := e.svc.ExecuteAgentApproval(ctx, "agent:"+task.ID.String(), "appr-err", func(context.Context) (*contract.Result, error) {
			return nil, contract.Errorf(contract.CodeUnavailable, "上游暂不可用")
		})
		if err == nil {
			t.Fatal("执行失败应返回错误")
		}
		if ex := parseAgentExecuting(mustTaskUsed(t, e, task.ID)); ex != "" {
			t.Fatalf("执行失败后占位应释放: %q", ex)
		}
		if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
			t.Fatalf("占位释放后应可取消: %v", err)
		}
	})
}

// 审计 H4-3：审批执行同样占位串行化——执行中取消被拒绝，完成后回灌 running，再取消成功。
func TestAgentApprovalExecutionSerializesCancel(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("toctou_appr_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.contract.publish", `{"id":"c1"}`)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-toctou"},
	}); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.ExecuteAgentApproval(ctx, "agent:"+task.ID.String(), "appr-toctou", func(context.Context) (*contract.Result, error) {
			once.Do(func() { close(started) })
			<-release
			return &contract.Result{Value: map[string]any{"published": true, "id": "c1"}}, nil
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("审批执行未开始")
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err == nil {
		t.Fatal("审批执行进行中取消应 conflict")
	} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict {
		t.Fatalf("取消应 conflict: %v", err)
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ExecuteAgentApproval: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("审批执行未完成")
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskRunning || cur.WaitingFor != nil {
		t.Fatalf("审批执行+回灌后应 running: state=%s waiting=%+v err=%+v", cur.State, cur.WaitingFor, cur.Error)
	}
	if ex := parseAgentExecuting(mustTaskUsed(t, e, task.ID)); ex != "" {
		t.Fatalf("执行占位应已释放: %q", ex)
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("执行完成后取消应成功: %v", err)
	}
}

// 审计 H4-3 崩溃遗留：过期的执行占位不得永久阻止取消/超时（10 分钟后视为陈旧，允许取消收敛）。
func TestAgentStaleExecutionReservationDoesNotBlockCancel(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("toctou_stale_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-stale"},
	}); err != nil {
		t.Fatal(err)
	}
	// 模拟进程崩溃遗留的旧占位（2020 年）。
	e.exec(t, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used,'{}'::jsonb), '{executing}', to_jsonb('approval:appr-stale:1577836800'::text)) WHERE id = $1`, task.ID)
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("陈旧占位不应阻止取消: %v", err)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskCancelled {
		t.Fatalf("应 cancelled: %s", cur.State)
	}
}

// 审计 H4-2 升级残余：升级前旧等待回合无持久化 assistant 响应 → 确认执行 fail-closed（不执行副作用、不写非法检查点），
// 任务保持 waiting_approval 可取消；错误提示业务语言。
func TestAgentConfirmationOldWaitingTurnWithoutResponseFailsClosed(t *testing.T) {
	b := &blockingInvoker{started: make(chan struct{}), release: make(chan struct{}), res: &contract.Result{Value: map[string]any{"id": "r1"}}}
	e := newTestEnv(t, func(d *Deps) {
		d.Confirmed = b
		d.Catalog = fakeCatalog{"crm.opportunity.delete": {Title: "删除商机", App: "crm", Input: json.RawMessage(`{"type":"object"}`)}}
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("h42old_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"删除商机 r1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	// 旧数据：只有 pending 调用，没有 RecordTurnResponse。
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.opportunity.delete", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-old"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"}); err != nil {
		t.Fatalf("decide 应返回失败结果而非错误: %v", err)
	}
	if b.calls != 0 {
		t.Fatalf("旧等待回合缺响应时不得执行副作用: calls=%d", b.calls)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskWaitingApproval {
		t.Fatalf("任务应保持 waiting_approval: %s", cur.State)
	}
	if ex := parseAgentExecuting(mustTaskUsed(t, e, task.ID)); ex != "" {
		t.Fatalf("失败后不应残留执行占位: %q", ex)
	}
	conf, _ := e.svc.GetConfirmation(ctx, c.ID)
	if conf.Status != ConfirmationFailed {
		t.Fatalf("确认应 failed: %s", conf.Status)
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("缺响应未执行后应可取消: %v", err)
	}
}

// 审计 H4-3 长执行：执行期间续期占位时间戳（> stale 阈值仍保持串行化）；完成后清理。
func TestAgentExecutionReservationRenewsDuringLongExecution(t *testing.T) {
	old := agentExecutionRenewInterval
	agentExecutionRenewInterval = 10 * time.Millisecond
	t.Cleanup(func() { agentExecutionRenewInterval = old })

	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("toctou_renew_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.contract.publish", `{"id":"c1"}`)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-renew"},
	}); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.ExecuteAgentApproval(ctx, "agent:"+task.ID.String(), "appr-renew", func(context.Context) (*contract.Result, error) {
			close(started)
			<-release
			return &contract.Result{Value: map[string]any{"published": true}}, nil
		})
		done <- err
	}()
	<-started
	t1 := parseAgentExecuting(mustTaskUsed(t, e, task.ID))
	if t1 == "" {
		t.Fatal("应写入执行占位")
	}
	time.Sleep(60 * time.Millisecond)
	t2 := parseAgentExecuting(mustTaskUsed(t, e, task.ID))
	if t2 == "" || t2 == t1 {
		t.Fatalf("长执行期间占位应续期: t1=%q t2=%q", t1, t2)
	}
	if !agentExecutionFresh(t2, time.Now()) {
		t.Fatalf("续期后的占位应新鲜: %q", t2)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("ExecuteAgentApproval: %v", err)
	}
	if ex := parseAgentExecuting(mustTaskUsed(t, e, task.ID)); ex != "" {
		t.Fatalf("完成后占位应清理: %q", ex)
	}
}

// 审计 H4-3 挂死执行：单次确认/审批执行有超时上限（默认 5 分钟，测试缩短）；超时后释放占位、任务可取消/重试，
// 不会因 handler 挂死永久阻止取消。
func TestAgentApprovalExecutionTimeoutReleasesReservation(t *testing.T) {
	old := agentExecutionTimeout
	agentExecutionTimeout = 20 * time.Millisecond
	t.Cleanup(func() { agentExecutionTimeout = old })

	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("toctou_timeout_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.contract.publish", `{"id":"c1"}`)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-timeout"},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.ExecuteAgentApproval(ctx, "agent:"+task.ID.String(), "appr-timeout", func(ctx context.Context) (*contract.Result, error) {
		<-ctx.Done() // 模拟挂死但尊重 ctx 的 handler
		return nil, ctx.Err()
	})
	if err == nil {
		t.Fatal("执行超时应返回错误")
	}
	if ex := parseAgentExecuting(mustTaskUsed(t, e, task.ID)); ex != "" {
		t.Fatalf("超时后应释放占位: %q", ex)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskWaitingApproval {
		t.Fatalf("超时后任务应保持 waiting_approval 可重试: %s", cur.State)
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("超时释放占位后应可取消: %v", err)
	}
}
