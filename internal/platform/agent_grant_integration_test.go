package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// grantAwareInvoker 在 registryLikeInvoker 之上模拟 registry 对 AgentGrantExcluded 的处理：写操作按 autonomous 判定。
func grantAwareInvoker(t *testing.T, e *testEnv, tools []AgentToolInfo) *agentFakeInvoker {
	inner := registryLikeInvoker(t, e, tools)
	kinds := map[string]contract.Kind{}
	for _, i := range tools {
		kinds[i.ID] = i.Kind
	}
	out := &agentFakeInvoker{}
	out.fn = func(ctx context.Context, p *contract.Principal, capID string, args json.RawMessage) (*contract.Result, error) {
		cp := *p
		if cp.AgentGrantExcluded && kinds[capID] != contract.KindQuery {
			cp.AgentOrigin = contract.AgentOriginAutonomous
		}
		return inner.fn(ctx, &cp, capID, args)
	}
	return out
}

// GrantToken 端到端（ADR-476）：员工指令任务创建即签发令牌（caps = allowedCaps、24 小时）；令牌有效时低风险写直接执行，
// 撤销或过期后同一任务的写操作改为确认卡并写 grant_excluded；autonomous 任务不签发；他人不能撤销。
func TestAgentGrantTokenEndToEnd(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	tools := autoRuleTools()
	inv := grantAwareInvoker(t, e, tools)
	cat := &agentFakeCatalog{infos: tools}
	user := e.seedUser(t, uniq("grant_u"))
	conv := e.seedAgentConversation(t, user)

	newTask := func(source []string, caps []string) *Task {
		t.Helper()
		return e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
			in.Source = source
			in.AllowedCaps = caps
			in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
		})
	}
	run := func(task *Task, calls ...string) *Task {
		t.Helper()
		steps := []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){}
		for i, c := range calls {
			steps = append(steps, invokeStep("g"+string(rune('0'+i)), c))
		}
		steps = append(steps, textStep("好了"))
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &agentFakeModel{steps: steps}, Invoker: inv, Tools: cat})
		lease := e.svc.d.Now().Add(2 * time.Minute)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatalf("claim: %v", err)
		}
		res, err := e.svc.RunTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		return res.Task
	}
	type tokenRow struct {
		jti       uuid.UUID
		user      uuid.UUID
		message   uuid.UUID
		caps      []byte
		issued    time.Time
		expires   time.Time
		revokedAt *time.Time
	}
	tokenOf := func(taskID uuid.UUID) *tokenRow {
		t.Helper()
		var r tokenRow
		var jti *uuid.UUID
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT grant_jti FROM platform.agent_task WHERE id = $1`, taskID).Scan(&jti); err != nil {
				return err
			}
			if jti == nil {
				return nil
			}
			return tx.QueryRow(ctx, `SELECT jti, user_id, message_id, caps, issued_at, expires_at, revoked_at FROM platform.agent_grant_token WHERE jti = $1`, *jti).
				Scan(&r.jti, &r.user, &r.message, &r.caps, &r.issued, &r.expires, &r.revokedAt)
		})
		if jti == nil {
			return nil
		}
		return &r
	}
	directive := []string{SourceConsoleInput}

	// 1) 签发：员工指令任务有令牌，caps = allowedCaps，有效期 24 小时；autonomous 任务没有
	scoped := []string{"crm.customer.query", "crm.customer.create"}
	t1 := newTask(directive, scoped)
	tok := tokenOf(t1.ID)
	if tok == nil {
		t.Fatal("员工指令任务应签发 GrantToken")
	}
	var caps []string
	_ = json.Unmarshal(tok.caps, &caps)
	if tok.user != user || tok.message != t1.ID || len(caps) != 2 || caps[0] != scoped[0] || caps[1] != scoped[1] ||
		tok.expires.Sub(tok.issued) != agentGrantTTL || tok.revokedAt != nil {
		t.Fatalf("令牌 = %+v caps=%v", tok, caps)
	}
	if tokenOf(newTask([]string{SourceConsoleInput, SourceBrowserPage}, scoped).ID) != nil {
		t.Fatal("autonomous 任务不应签发令牌")
	}

	// 子任务继承主任务来源（ADR-469）：不另签令牌，沿用主任务的令牌（主任务撤销后子任务同样失效）
	child := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
		in.Source, in.AllowedCaps, in.ParentTaskID = directive, []string{"crm.customer.query"}, &t1.ID
	})
	if ct := tokenOf(child.ID); ct == nil || ct.jti != tok.jti {
		t.Fatalf("子任务应沿用主任务的令牌：%+v", ct)
	}
	// 主任务结束时子任务被取消并把结论写进主任务黑板（created_by_task_id 不级联）：测试结束时置空，免得其他测试清表失败
	t.Cleanup(func() {
		e.exec(t, `UPDATE platform.agent_blackboard SET created_by_task_id = NULL WHERE user_id = $1`, user)
	})

	// 2) 令牌有效、范围内：低风险新建直接执行
	if got := run(t1, "crm_customer_create"); got.State != TaskDone {
		t.Fatalf("令牌覆盖时应直接执行：%s", got.State)
	}

	// 3) 撤销：他人 not_found；本人撤销后写操作改为确认卡，写 grant_revoked / grant_excluded
	t2 := newTask(directive, []string{contract.AgentAllCaps})
	_, err := e.invoke(t, principal(e.seedUser(t, uniq("grant_o"))), "platform.agent.grant.revoke", map[string]any{"taskId": t2.ID})
	wantCode(t, err, contract.CodeNotFound)
	out := e.mustInvoke(t, principal(user), "platform.agent.grant.revoke", map[string]any{"taskId": t2.ID})
	if out["revoked"] != true {
		t.Fatalf("revoke = %v", out)
	}
	if again := e.mustInvoke(t, principal(user), "platform.agent.grant.revoke", map[string]any{"taskId": t2.ID}); again["revoked"] != false {
		t.Fatalf("重复撤销应返回 revoked=false：%v", again)
	}
	if tokenOf(t2.ID).revokedAt == nil {
		t.Fatal("撤销后 revoked_at 应有值")
	}
	if got := run(t2, "crm_customer_create"); got.State != TaskWaitingApproval {
		t.Fatalf("撤销后写操作应弹确认卡：%s", got.State)
	}
	evs, _ := e.svc.ListTaskEvents(ctx, t2.ID, 0, 300)
	if len(agentEventsOfType(evs, TaskEventGrantRevoked)) != 1 {
		t.Fatal("应写 grant_revoked 事件")
	}
	ex := agentEventsOfType(evs, TaskEventGrantExcluded)
	var p map[string]any
	if len(ex) != 1 || json.Unmarshal(ex[0].Payload, &p) != nil || p["reason"] != "revoked" || p["capabilityId"] != "crm.customer.create" {
		t.Fatalf("grant_excluded = %v", ex)
	}

	// 4) 过期：写操作改为确认卡；读操作不受影响
	t3 := newTask(directive, []string{contract.AgentAllCaps})
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_grant_token SET issued_at = now() - interval '2 days', expires_at = now() - interval '1 day' WHERE jti = $1`, tokenOf(t3.ID).jti)
		return err
	})
	if got := run(t3, "crm_customer_query", "crm_customer_create"); got.State != TaskWaitingApproval {
		t.Fatalf("过期后写操作应弹确认卡：%s", got.State)
	}
	evs, _ = e.svc.ListTaskEvents(ctx, t3.ID, 0, 300)
	ex = agentEventsOfType(evs, TaskEventGrantExcluded)
	if len(ex) != 1 || json.Unmarshal(ex[0].Payload, &p) != nil || p["reason"] != "expired" {
		t.Fatalf("过期的 grant_excluded = %v", ex)
	}

	// 5) 没有令牌的员工指令任务（升级前创建）：行为不变
	t4 := newTask(directive, []string{contract.AgentAllCaps})
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET grant_jti = NULL WHERE id = $1`, t4.ID)
		return err
	})
	if got := run(t4, "crm_customer_create"); got.State != TaskDone {
		t.Fatalf("没有令牌的旧任务应保持原行为：%s", got.State)
	}
	if RequirementFor("platform.agent.grant.revoke") != RequireLoggedIn {
		t.Fatal("撤销授权应为登录用户（handler 校验本人）")
	}
}
