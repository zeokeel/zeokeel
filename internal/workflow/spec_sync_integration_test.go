package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 11.4.3 节：流程发起的写入在 ctx 中带链深度，写 outbox 时记入 zeokeeldepth。
func TestWriteOutboxStampsChainDepthFromContext(t *testing.T) {
	te := newTestEnv(t)
	ev, _ := NewEvent(te.env.DeploymentID, te.app, "x.y", te.app+"/o", map[string]any{}, time.Now())
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return WriteOutbox(contract.WithChainDepth(ctx, 3), tx, te.app, ev)
	})
	var raw []byte
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT event FROM `+te.names.SysSchema+`.outbox WHERE id = $1`, ev.ID).Scan(&raw)
	})
	var m map[string]any
	json.Unmarshal(raw, &m)
	if m["zeokeeldepth"] != 3.0 {
		t.Fatalf("%s", raw)
	}
}

// 第 5.7.2 节：zeokeelnoautomation 的事件不生成 workflow.trigger / workflow.listen 任务，其他订阅者照常。
func TestNoAutomationEventSkipsWorkflowSubscribers(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"a": 1}}}]`)))
	ev, _ := NewEvent(te.env.DeploymentID, te.app, "x.y", te.app+"/o", map[string]any{}, time.Now())
	ev.Extensions = map[string]any{"zeokeelnoautomation": true}
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error { return WriteOutbox(ctx, tx, te.app, ev) })
	te.runJobs(t, 5)
	if n := len(te.jobs(t, KindWorkflowTrigger)); n != 0 {
		t.Fatalf("不应触发流程: %d", n)
	}
	defs, err := te.e.d.Defs.Current(context.Background(), te.app)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range te.e.subscribers(te.app, uuid.New(), ev, defs, true) {
		if strings.HasPrefix(s.Name, "workflow.") {
			t.Fatalf("不应有流程订阅者: %s", s.Name)
		}
	}
	ev.Extensions = nil
	if subs := te.e.subscribers(te.app, uuid.New(), ev, defs, true); len(subs) != 2 {
		t.Fatalf("普通事件: %+v", subs)
	}
}

// 第 11.4.1 节：执行器内部状态存在 flow_instance.state，context 只保存 $context。
func TestInterpreterStateInStateColumn(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`,
		`[{"s": {"set": {"a": 1}, "export": {"as": "${ {'k': 1} }"}}}, {"w": {"wait": {"hours": 1}}}]`)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 5)
	var ctxRaw, stRaw []byte
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT context, state FROM `+te.names.SysSchema+`.flow_instance`).Scan(&ctxRaw, &stRaw)
	})
	var c, st map[string]any
	json.Unmarshal(ctxRaw, &c)
	json.Unmarshal(stRaw, &st)
	if len(c) != 1 || c["k"] != 1.0 {
		t.Fatalf("context 只含 export 的内容: %s", ctxRaw)
	}
	if _, ok := st["frames"]; !ok {
		t.Fatalf("state: %s", stRaw)
	}
}

// 第 11.4.2 节：for.each / for.at / catch.as 不得使用 task 的保留名。
func TestCompileRejectsReservedLoopVariableNames(t *testing.T) {
	for _, do := range []string{
		`[{"f": {"for": {"in": "${ [1] }", "each": "input"}, "do": [{"s": {"set": {"a": 1}}}]}}]`,
		`[{"f": {"for": {"in": "${ [1] }", "at": "name"}, "do": [{"s": {"set": {"a": 1}}}]}}]`,
		`[{"t": {"try": [{"s": {"set": {"a": 1}}}], "catch": {"as": "output"}}}]`,
		`[{"t": {"try": [{"s": {"set": {"a": 1}}}], "catch": {"as": "reference"}}}]`,
	} {
		_, err := CompileWorkflow(WorkflowResource{ID: "w", Name: "w", Spec: []byte(flowSpec("crm", "", do))}, testEngine, nil, "paas.example.com")
		if err == nil {
			t.Fatalf("应拒绝: %s", do)
		}
	}
}

// 第 11.6 节：修改 cron 后调度键改变，从当前时间重新计算；旧键的行删除。
func TestSchedulerCronChangeResetsStart(t *testing.T) {
	te := newTestEnv(t)
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.schedule_state`)
		return err
	})
	spec := func(cron string) string {
		return `{"document": {"dsl": "1.1.0", "namespace": "` + te.app + `", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"},
	  "schedule": {"cron": "` + cron + `"}, "do": [{"s": {"set": {"a": 1}}}]}`
	}
	key := func(cron string) string {
		sum := sha256.Sum256([]byte(cron + " Asia/Shanghai"))
		return "wf:" + te.app + ":flw_d:" + hex.EncodeToString(sum[:])[:8]
	}
	te.publish(t, 1, wfResource("daily", "flw_d", spec("0 9 * * *")))
	ctx := context.Background()
	t0 := time.Date(2026, 12, 8, 0, 30, 0, 0, time.UTC)
	te.e.ScheduleOnce(ctx, t0)
	te.publish(t, 2, wfResource("daily", "flw_d", spec("0 8 * * *")))
	t1 := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	if _, err := te.e.ScheduleOnce(ctx, t1); err != nil {
		t.Fatal(err)
	}
	if n := len(te.jobs(t, KindWorkflowTrigger)); n != 0 {
		t.Fatalf("修改 cron 后不按旧的上次触发时间补发: %d", n)
	}
	if _, ok := te.scheduleState(t, key("0 9 * * *")); ok {
		t.Fatal("旧键应删除")
	}
	if at, ok := te.scheduleState(t, key("0 8 * * *")); !ok || !at.Equal(t1) {
		t.Fatalf("新键从当前时间开始: %v %v", at, ok)
	}
}

// 第 5.7.2 节：审批事件 data 含发起人。
func TestApprovalCompletedEventHasInitiator(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	id, _ := f.start(t, "big", map[string]any{})
	if err := f.e.Withdraw(context.Background(), p(f.initiator), f.app, id); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, ev := range f.events(t) {
		if strings.HasSuffix(ev.Type, ".approval.completed") {
			var d map[string]any
			json.Unmarshal(ev.Data, &d)
			if d["initiator"] != f.initiator.String() || d["result"] != "withdrawn" {
				t.Fatalf("%v", d)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("没有 completed 事件")
	}
}
