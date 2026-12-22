package platform

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ADR-507：子任务的几个缺口——阻塞的子任务不再挡住下一轮、每轮只交回本轮结论、派出后主任务进入等待前子任务已全部结束
// 也能唤醒、取消主任务与子任务结束不再互相等锁、主任务转阻塞时停止子任务。

// roundsModel：主任务按已收到的【子任务结果】次数决定动作：0 次派 A、B；1 次派 C；2 次结束。子任务按目标给出结论。
func roundsModel() *subtaskModel {
	m := newSubtaskModel()
	for i := range m.steps {
		m.steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			text := subtaskReqText(req)
			if strings.Contains(req.System, "【子任务】") {
				for _, k := range []string{"A", "B", "C"} {
					if strings.Contains(text, "查询 "+k+" 公司") {
						return agentTextResponse(k + " 公司结论"), nil
					}
				}
				return agentTextResponse("其他结论"), nil
			}
			switch strings.Count(text, "全部子任务已结束，结论如下") {
			case 0:
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("sp1", AgentToolSpawnSubtasks,
					`{"tasks":[{"title":"查 A","goal":"查询 A 公司"},{"title":"查 B","goal":"查询 B 公司"}]}`)), nil
			case 1:
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("sp2", AgentToolSpawnSubtasks,
					`{"tasks":[{"title":"查 C","goal":"查询 C 公司"}]}`)), nil
			}
			return agentTextResponse("汇总完成"), nil
		}
	}
	return m
}

func roundsSetup(t *testing.T, e *testEnv, model *subtaskModel) *Task {
	t.Helper()
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery)}, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.payment.query"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat})
	return task
}

// 第一轮一个子任务阻塞（没有人会去继续）：主任务照样拿到结论，并能派第二轮；第二轮只交回第二轮的结论，
// 阻塞的旧子任务被取消。
func TestAgentSubtaskRoundsBlockedAndFresh(t *testing.T) {
	e := newTestEnv(t)
	model := roundsModel()
	task := roundsSetup(t, e, model)
	e.runClaimed(t, task.ID)
	kids := e.subtaskIDs(t, task.ID)
	if len(kids) != 2 {
		t.Fatalf("第一轮应派出 2 个子任务: %d", len(kids))
	}
	e.runClaimed(t, kids[0]) // A 完成
	lease := e.svc.d.Now().Add(time.Minute)
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: kids[1], To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: kids[1], To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled, Message: "心跳超时"}}); err != nil {
		t.Fatal(err)
	}
	if p, _ := e.svc.GetTask(context.Background(), task.ID); p.State != TaskRunning {
		t.Fatalf("阻塞的子任务按结束交回，主任务应恢复: %s", p.State)
	}
	p := e.runClaimed(t, task.ID) // 收到第一轮结论，派第二轮
	if p.State != TaskWaitingExternal {
		t.Fatalf("阻塞的子任务不应挡住第二轮: state=%s err=%+v", p.State, p.Error)
	}
	if k, _ := e.svc.GetTask(context.Background(), kids[1]); k.State != TaskCancelled {
		t.Fatalf("派下一轮时，上一轮阻塞的子任务应取消: %s", k.State)
	}
	all := e.subtaskIDs(t, task.ID)
	if len(all) != 3 {
		t.Fatalf("第二轮应派出 1 个子任务: %d", len(all))
	}
	e.runClaimed(t, all[2])
	final := e.runClaimed(t, task.ID)
	if final.State != TaskDone {
		t.Fatalf("主任务应完成: %s %+v", final.State, final.Error)
	}
	last := subtaskReqText(model.request(t, model.callCount()-1))
	i := strings.LastIndex(last, "【子任务结果】")
	round2 := last[i:]
	if !strings.Contains(round2, "C 公司结论") || strings.Contains(round2, "A 公司结论") || strings.Contains(round2, "2. ") {
		t.Fatalf("第二轮只应交回第二轮的结论: %s", round2)
	}
}

// 子任务在主任务进入等待之前就全部结束（派出与转入等待不在同一事务）：主任务进入等待后的补查立即唤醒它，不白等 12 小时。
// 用 SQL 模拟 "子任务结束时主任务还没进入等待"，再调用转入等待后的补查（agentSubtasksAfterWait，派出子任务的回合结束时调用）。
func TestAgentSubtasksFinishedBeforeParentWaits(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	task := roundsSetup(t, e, model)
	e.runClaimed(t, task.ID)
	var waiting []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT waiting_for FROM platform.agent_task WHERE id = $1`, task.ID).Scan(&waiting); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET state = 'running', waiting_for = NULL WHERE id = $1`, task.ID)
		return err
	})
	for _, id := range e.subtaskIDs(t, task.ID) {
		e.runClaimed(t, id)
	}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET state = 'waiting_external', waiting_for = $2 WHERE id = $1`, task.ID, waiting)
		return err
	})
	if err := e.svc.agentSubtasksAfterWait(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	if p, _ := e.svc.GetTask(context.Background(), task.ID); p.State != TaskRunning {
		t.Fatalf("子任务已全部结束，主任务进入等待后应立即恢复: %s", p.State)
	}
	final := e.runClaimed(t, task.ID)
	if final.State != TaskDone {
		t.Fatalf("主任务应汇总完成: %s", final.State)
	}
}

// 子任务行被别的事务锁着（正在流转）时取消主任务：取消不等子任务的锁（不再与子任务结束互相等待而死锁），
// 子任务在下一次流转时发现主任务已结束而取消自己。
func TestAgentSubtaskCancelDoesNotWaitChildLock(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	task := roundsSetup(t, e, model)
	e.runClaimed(t, task.ID)
	kids := e.subtaskIDs(t, task.ID)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM platform.agent_task WHERE id = $1 FOR UPDATE`, kids[0]); err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := e.svc.CancelTask(cctx, task.ID, nil); err != nil {
			t.Fatalf("子任务行被锁时取消主任务不应等待: %v", err)
		}
		return nil
	})
	if k, _ := e.svc.GetTask(context.Background(), kids[1]); k.State != TaskCancelled {
		t.Fatalf("没被锁的子任务照常取消: %s", k.State)
	}
	lease := e.svc.d.Now().Add(time.Minute)
	_, _ = e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: kids[0], To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
	if k, _ := e.svc.GetTask(context.Background(), kids[0]); k.State != TaskCancelled {
		t.Fatalf("主任务已结束，子任务下一次流转时应取消自己: %s", k.State)
	}
}

// 主任务等子任务超时转阻塞：子任务不再继续消耗额度（取消）。
func TestAgentSubtasksStopWhenParentBlocked(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	task := roundsSetup(t, e, model)
	e.runClaimed(t, task.ID)
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: task.ID, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout, Message: "等待超时"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range e.subtaskIDs(t, task.ID) {
		if k, _ := e.svc.GetTask(context.Background(), id); k.State != TaskCancelled {
			t.Fatalf("主任务转阻塞后子任务应取消: %s", k.State)
		}
	}
}
