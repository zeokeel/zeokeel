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

// 定时任务（第 21.13 节，ADR-252～255）的 PG 19 集成测试。

func (e *testEnv) routineCall(t *testing.T, p *contract.Principal, id string, args any) (map[string]any, error) {
	t.Helper()
	res, err := e.invokeSpec(t, e.svc.agentRoutineSpecs(), p, id, args)
	if err != nil {
		return nil, err
	}
	return mustJSON(t, res.Value), nil
}

func (e *testEnv) mustRoutineCall(t *testing.T, p *contract.Principal, id string, args any) map[string]any {
	t.Helper()
	out, err := e.routineCall(t, p, id, args)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return out
}

// seedRoutineExamples 准备契约示例用的固定定时任务（属于 exAdminUser）。
func (e *testEnv) seedRoutineExamples(t *testing.T) {
	t.Helper()
	e.exec(t, `DELETE FROM platform.agent_routine WHERE id IN ($1, $2)`, routineExampleID, routineExampleDeleteID)
	for _, id := range []string{routineExampleID, routineExampleDeleteID} {
		e.exec(t, `INSERT INTO platform.agent_routine (id, user_id, name, instruction, schedule, cron, workdays_only, timezone, enabled, next_fire_at, created_at, updated_at)
VALUES ($1, $2, '每日待办汇总', '汇总我今天的待办，按紧急程度排序后发给我', '{"kind":"workdays","time":"09:00"}', '0 9 * * *', true, 'Asia/Shanghai', true, now() + interval '1 day', now(), now())`,
			id, exAdminUser)
	}
}

func TestRoutineCreateListAndLimits(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("rt_u"))
	p := principal(u)

	out := e.mustRoutineCall(t, p, "platform.agent.routine.create", map[string]any{
		"name": "每日待办汇总", "instruction": "汇总我的待办发给我",
		"schedule": map[string]any{"kind": "workdays", "time": "09:00"},
	})
	if out["description"] != "每个工作日 09:00" || out["timezone"] != "Asia/Shanghai" || out["enabled"] != true {
		t.Fatalf("create 输出 %v", out)
	}
	if out["nextRunAt"] == nil {
		t.Fatal("应计算下次运行时间")
	}
	list := e.mustRoutineCall(t, p, "platform.agent.routine.list", map[string]any{})
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list = %v", list)
	}
	limits := list["limits"].(map[string]any)
	if limits["maxPerUser"].(float64) != 20 || limits["minIntervalMinutes"].(float64) != 15 || limits["used"].(float64) != 1 {
		t.Fatalf("limits = %v", limits)
	}
	// 最短间隔
	_, err := e.routineCall(t, p, "platform.agent.routine.create", map[string]any{
		"name": "太频繁", "instruction": "x", "schedule": map[string]any{"kind": "interval", "everyMinutes": 5},
	})
	wantCode(t, err, contract.CodeValidationFailed)
	// 数量上限（可配置）
	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('agent.routines_per_user', '1', now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.setting WHERE key = 'agent.routines_per_user'`) })
	_, err = e.routineCall(t, p, "platform.agent.routine.create", map[string]any{
		"name": "第二个", "instruction": "x", "schedule": map[string]any{"kind": "daily", "time": "08:00"},
	})
	wantCode(t, err, contract.CodeValidationFailed)

	// 他人不可见、不可改
	other := principal(e.seedUser(t, uniq("rt_o")))
	id := out["id"].(string)
	_, err = e.routineCall(t, other, "platform.agent.routine.get", map[string]any{"routineId": id})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.routineCall(t, other, "platform.agent.routine.delete", map[string]any{"routineId": id})
	wantCode(t, err, contract.CodeNotFound)

	// 预览：描述与下 3 次运行时间
	pv := e.mustRoutineCall(t, p, "platform.agent.routine.preview", map[string]any{
		"schedule": map[string]any{"kind": "weekly", "time": "18:00", "weekdays": []int{1, 3}},
	})
	if pv["description"] != "每周一、周三 18:00" || len(pv["nextRuns"].([]any)) != 3 {
		t.Fatalf("preview = %v", pv)
	}
}

// 助理（Agent 通道）可以调用；外部 MCP / API 被拒绝；界面里员工亲手建不需确认，Agent 调用 Risk=high 必弹确认卡。
func TestRoutineChannelsAndRisk(t *testing.T) {
	e := newTestEnv(t)
	var create, preview contract.CapabilitySpec
	for _, sp := range e.svc.agentRoutineSpecs() {
		switch sp.ID {
		case "platform.agent.routine.create":
			create = sp
		case "platform.agent.routine.preview":
			preview = sp
		}
	}
	if create.Risk != contract.RiskHigh || create.Confirm != contract.ConfirmNone || !create.Expose.MCP {
		t.Fatalf("create risk=%v confirm=%v expose=%v", create.Risk, create.Confirm, create.Expose)
	}
	if preview.Expose.MCP {
		t.Fatal("preview 仅界面")
	}
	u := e.seedUser(t, uniq("rt_ch"))
	for ch, ok := range map[contract.Channel]bool{contract.ChannelUI: true, contract.ChannelAgent: true, contract.ChannelMCP: false, contract.ChannelAPI: false, contract.ChannelWorkflow: false} {
		err := create.Authorize(context.Background(), &contract.Principal{UserID: u, Channel: ch}, nil)
		if (err == nil) != ok {
			t.Errorf("通道 %s：err=%v，期望允许=%v", ch, err, ok)
		}
	}
	if create.DryRun == nil {
		t.Fatal("create 需要确认卡预览")
	}
	raw, _ := json.Marshal(map[string]any{"name": "每日待办汇总", "instruction": "汇总我的待办发给我",
		"schedule": map[string]any{"kind": "workdays", "time": "09:00"}})
	pv, err := create.DryRun(context.Background(), &contract.Call{Principal: &contract.Principal{UserID: u, Channel: contract.ChannelAgent}, Args: raw})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"每日待办汇总", "每个工作日 09:00", "汇总我的待办发给我", "下次运行"} {
		if !strings.Contains(pv, want) {
			t.Errorf("预览缺少 %q：%s", want, pv)
		}
	}
}

func (e *testEnv) createRoutine(t *testing.T, p *contract.Principal, name string) uuid.UUID {
	t.Helper()
	out := e.mustRoutineCall(t, p, "platform.agent.routine.create", map[string]any{
		"name": name, "instruction": "汇总我的待办发给我", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
	})
	return uuid.MustParse(out["id"].(string))
}

func TestRoutineTickCreatesTaskOnce(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("rt_tick"))
	p := principal(u)
	id := e.createRoutine(t, p, "每日待办汇总")
	// 让它到期（错过了两次：只补最近一次）
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '2 days' WHERE id = $1`, id)

	n, err := e.svc.RoutineTick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Fatalf("应触发 ≥ 1 个，实际 %d", n)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id); c != 1 {
		t.Fatalf("运行记录 = %d，want 1（只补最近一次）", c)
	}
	var taskID, convID uuid.UUID
	var status string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT task_id, conversation_id, status FROM platform.agent_routine_run WHERE routine_id = $1`, id).Scan(&taskID, &convID, &status)
	})
	if status != "running" {
		t.Fatalf("run status = %s", status)
	}
	task, err := e.svc.GetTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Origin != TaskOriginAutonomous || len(task.Source) != 1 || task.Source[0] != SourceRoutine || task.UserID != u {
		t.Fatalf("任务 origin=%s source=%v user=%s", task.Origin, task.Source, task.UserID)
	}
	if !strings.Contains(task.Goal, "每日待办汇总") || task.ConversationID != convID {
		t.Fatalf("goal=%q conv=%s", task.Goal, task.ConversationID)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE id = $1 AND user_id = $2 AND kind = 'personal' AND title = '定时任务：每日待办汇总'`, convID, u); c != 1 {
		t.Fatal("应创建定时任务的固定对话")
	}
	if c := e.count(t, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1 AND result->>'routineId' = $2`, convID, id.String()); c != 1 {
		t.Fatal("应在对话中写入运行开始消息")
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine WHERE id = $1 AND next_fire_at > now() AND conversation_id = $2`, id, convID); c != 1 {
		t.Fatal("next_fire_at 应推进到未来并记住对话")
	}
	// 再次 tick 不重复
	if _, err := e.svc.RoutineTick(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id); c != 1 {
		t.Fatalf("重复触发：%d", c)
	}

	// 上一次还在运行：到期时写 skipped
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '1 minute' WHERE id = $1`, id)
	if _, err := e.svc.RoutineTick(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND status = 'skipped' AND error LIKE '%还没结束%'`, id); c != 1 {
		t.Fatal("上一次未结束时应记一条跳过")
	}

	// 任务完成：运行记录 done + 摘要；通知带对话链接、标题含定时任务名；不再发通用 "任务已完成"
	lease := time.Now().Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskDone, Trigger: TriggerComplete,
		Result: json.RawMessage(`{"summary":"今天有 3 条待办"}`)}); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE task_id = $1 AND status = 'done' AND summary = '今天有 3 条待办' AND finished_at IS NOT NULL`, taskID); c != 1 {
		t.Fatal("运行记录应为 done 并带摘要")
	}
	if c := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND kind = 'agent_task' AND title = '定时任务「每日待办汇总」已完成' AND link->>'conversation' = $2`, u, convID.String()); c != 1 {
		t.Fatal("应发定时任务完成通知并直达对话")
	}
	if c := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND title = '任务已完成'`, u); c != 0 {
		t.Fatal("定时任务触发的任务不应再发通用任务通知")
	}
	// get 带运行记录
	got := e.mustRoutineCall(t, p, "platform.agent.routine.get", map[string]any{"routineId": id.String()})
	if runs := got["runs"].([]any); len(runs) != 2 {
		t.Fatalf("runs = %v", runs)
	}
	if lr := got["lastRun"].(map[string]any); lr["status"] == nil {
		t.Fatalf("lastRun = %v", lr)
	}
}

func TestRoutineRunNowPauseAndAdmin(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("rt_now"))
	p := principal(u)
	id := e.createRoutine(t, p, "周报提醒")

	out := e.mustRoutineCall(t, p, "platform.agent.routine.run_now", map[string]any{"routineId": id.String()})
	if out["taskId"] == nil || out["conversationId"] == nil {
		t.Fatalf("run_now = %v", out)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND trigger = 'manual'`, id); c != 1 {
		t.Fatal("应记一条手动运行")
	}
	// 上一次还没结束：conflict
	_, err := e.routineCall(t, p, "platform.agent.routine.run_now", map[string]any{"routineId": id.String()})
	wantCode(t, err, contract.CodeConflict)

	// 员工暂停 → 不在到期列表
	e.mustRoutineCall(t, p, "platform.agent.routine.pause", map[string]any{"routineId": id.String()})
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '1 minute' WHERE id = $1`, id)
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine WHERE id = $1 AND NOT enabled AND next_fire_at IS NULL`, id); c != 0 {
		// pause 后 next_fire_at 被清空，上面 UPDATE 又写回；Tick 仍须跳过 enabled=false
	}
	before := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id)
	if _, err := e.svc.RoutineTick(ctx); err != nil {
		t.Fatal(err)
	}
	if after := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id); after != before {
		t.Fatal("暂停的定时任务不应触发")
	}
	res := e.mustRoutineCall(t, p, "platform.agent.routine.resume", map[string]any{"routineId": id.String()})
	if res["enabled"] != true || res["nextRunAt"] == nil {
		t.Fatalf("resume = %v", res)
	}

	// 管理员：全员概况 + 暂停某人的定时任务；员工不能自行恢复
	adm := e.mustRoutineCall(t, e.admin, "platform.agent.routine.admin_list", map[string]any{"userId": u.String()})
	if items := adm["items"].([]any); len(items) != 1 || items[0].(map[string]any)["user"].(map[string]any)["id"] != u.String() {
		t.Fatalf("admin_list = %v", adm)
	}
	if _, ok := adm["summary"].(map[string]any)["total"]; !ok {
		t.Fatalf("summary = %v", adm["summary"])
	}
	e.mustRoutineCall(t, e.admin, "platform.agent.routine.admin_pause", map[string]any{"routineId": id.String(), "paused": true, "reason": "调用量异常"})
	got := e.mustRoutineCall(t, p, "platform.agent.routine.get", map[string]any{"routineId": id.String()})
	if got["adminPaused"] != true || got["adminPauseReason"] != "调用量异常" {
		t.Fatalf("get = %v", got)
	}
	_, err = e.routineCall(t, p, "platform.agent.routine.resume", map[string]any{"routineId": id.String()})
	wantCode(t, err, contract.CodeConflict)
	if c := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND title LIKE '%管理员暂停%'`, u); c != 1 {
		t.Fatal("管理员暂停应通知员工")
	}
	e.mustRoutineCall(t, e.admin, "platform.agent.routine.admin_pause", map[string]any{"routineId": id.String(), "paused": false})
	got = e.mustRoutineCall(t, p, "platform.agent.routine.get", map[string]any{"routineId": id.String()})
	if got["adminPaused"] != false {
		t.Fatalf("恢复后 = %v", got)
	}

	// 删除
	e.mustRoutineCall(t, p, "platform.agent.routine.delete", map[string]any{"routineId": id.String()})
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine WHERE id = $1`, id); c != 0 {
		t.Fatal("应删除")
	}
}

// 助理被管理员暂停时，定时任务到期写 skipped 并说明原因（失败可见）。
func TestRoutineSkippedWhenAssistantSuspended(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("rt_susp"))
	id := e.createRoutine(t, principal(u), "日报")
	raw, _ := json.Marshal([]map[string]any{{"userId": u, "at": time.Now()}})
	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingAssistantSuspendedUsers, string(raw))
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.setting WHERE key = $1`, settingAssistantSuspendedUsers) })
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '1 minute' WHERE id = $1`, id)
	if _, err := e.svc.RoutineTick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND status = 'skipped' AND task_id IS NULL AND error LIKE '%暂停%'`, id); c != 1 {
		t.Fatal("助理被暂停时应记跳过")
	}
}

// 定时任务用量记 purpose = routine，管理员可按用途筛选（ADR-254）。
func TestRoutineUsagePurpose(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("rt_bill"))
	model := uniq("rt_price")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})
	r, err := e.billingReserveCall(t, BillingReserveInput{UserID: u, Purpose: "routine", ModelID: model, EstimateMicros: 1})
	if err != nil {
		t.Fatalf("routine 用途预扣: %v", err)
	}
	if err := e.billingSettleCall(t, r, BillingUsage{InputTokens: 10, OutputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE user_id = $1 AND purpose = 'routine'`, u); c != 1 {
		t.Fatalf("usage_record routine = %d", c)
	}
	out := e.mustInvoke(t, e.admin, "platform.billing.usage.query", map[string]any{"purpose": "routine", "userId": u.String(),
		"from": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "to": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if items, _ := out["items"].([]any); len(items) != 1 {
		t.Fatalf("按用途筛选 = %v", out)
	}
}
