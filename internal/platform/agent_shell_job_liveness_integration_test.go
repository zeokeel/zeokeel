package platform

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ADR-507：后台命令的存活心跳。所在实例定时写 heartbeat_at，并据数据库状态终止本地进程（别的实例记了 killed、
// 任务已结束）；心跳过期的 running 命令判定丢失（实例重启），等它的任务立即唤醒，也不再占每个任务 3 个的名额。

// shellWaitingTask 让任务启动一条 wait=true 的后台命令并进入等待，返回任务与命令 ID。
func shellWaitingTask(t *testing.T, e *testEnv, sh *agentJobShell, wait bool) (*Task, string) {
	t.Helper()
	model := &agentFakeModel{}
	args := `{"command":"make all"}`
	if !wait {
		args = `{"command":"python serve.py","wait":false}`
	}
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s1", AgentToolShellExec, args)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的"), nil
		},
	}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	<-sh.started
	var id uuid.UUID
	personalChatScan(t, e, `SELECT id FROM platform.agent_shell_job WHERE task_id = $1`, []any{task.ID}, &id)
	return task, id.String()
}

// 实例重启：命令进程没了、数据库里仍是 running。心跳过期后维护扫描判定丢失，等它的任务立即唤醒（不再等满命令超时）。
func TestAgentShellLostAfterRestartWakesTask(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	sh := newAgentJobShell()
	defer close(sh.release)
	task, id := shellWaitingTask(t, e, sh, true)
	jid := uuid.MustParse(id)
	agentShellJobs.Delete(jid) // 模拟本实例重启：进程句柄没了
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_shell_job SET heartbeat_at = $2 WHERE id = $1`, jid, e.svc.d.Now().Add(-10*time.Minute))
		return err
	})
	n, err := e.svc.SweepLostShellJobs(context.Background(), 10)
	if err != nil || n != 1 {
		t.Fatalf("应判定 1 条命令丢失: %d %v", n, err)
	}
	if st := shellJobStatus(t, e, id); st != "lost" {
		t.Fatalf("命令状态 = %s", st)
	}
	cur, _ := e.svc.GetTask(context.Background(), task.ID)
	if cur.State != TaskRunning {
		t.Fatalf("等这条命令的任务应立即唤醒: %s", cur.State)
	}
	cp := latestCheckpointText(t, e, task.ID)
	if !strings.Contains(cp, agentShellEndMarker) || !strings.Contains(cp, `\"status\":\"lost\"`) {
		t.Fatalf("唤醒消息应说明命令丢失: %s", cp)
	}
}

// 心跳过期的命令不占名额：重启后任务再启动命令不会被 "已有 3 个后台命令在运行" 拒绝。
func TestAgentShellLostJobsFreeSlots(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	sh := newAgentJobShell()
	defer close(sh.release)
	task, _ := shellWaitingTask(t, e, sh, false)
	old := e.svc.d.Now().Add(-10 * time.Minute)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_shell_job SET heartbeat_at = $2 WHERE task_id = $1`, task.ID, old); err != nil {
			return err
		}
		for i := 0; i < 3; i++ {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_shell_job (id, task_id, user_id, command, wait, status, started_at, deadline_at, heartbeat_at)
VALUES ($1, $2, $3, 'old', false, 'running', $4, $5, $4)`, uuid.New(), task.ID, task.UserID, old, old.Add(2*time.Hour)); err != nil {
				return err
			}
		}
		return nil
	})
	agentShellJobs.Range(func(k, _ any) bool { agentShellJobs.Delete(k); return true }) // 重启：本实例没有任何命令
	if _, err := e.svc.agentStartShellJob(context.Background(), task, sh, "make again", "", time.Minute, false); err != nil {
		t.Fatalf("心跳过期的命令不应占名额: %v", err)
	}
}

// 别的实例把命令记为 killed（shell_kill / 取消落到另一个实例）：所在实例的心跳发现后终止本地进程。
func TestAgentShellKilledElsewhereStopsLocalProcess(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	e.svc.shellBeat = 20 * time.Millisecond
	sh := newAgentJobShell()
	defer close(sh.release)
	_, id := shellWaitingTask(t, e, sh, true)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_shell_job SET status = 'killed', ended_at = now() WHERE id = $1`, uuid.MustParse(id))
		return err
	})
	waitFor(t, "心跳发现别处记为 killed 后终止本地进程", 5*time.Second, sh.wasCanceled)
}

// 任务正常结束（done / failed）后，wait=false 的后台命令不再继续占用沙箱：心跳发现任务已结束即终止并记为 killed。
func TestAgentShellJobsStopAfterTaskEnds(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	e.svc.shellBeat = 20 * time.Millisecond
	sh := newAgentJobShell()
	defer close(sh.release)
	task, id := shellWaitingTask(t, e, sh, false)
	if cur, _ := e.svc.GetTask(context.Background(), task.ID); cur.State != TaskDone {
		t.Fatalf("任务应已完成: %s", cur.State)
	}
	waitFor(t, "任务结束后终止后台命令", 5*time.Second, sh.wasCanceled)
	waitFor(t, "命令记为 killed", 5*time.Second, func() bool { return shellJobStatus(t, e, id) == "killed" })
}

func latestCheckpointText(t *testing.T, e *testEnv, taskID uuid.UUID) string {
	t.Helper()
	cp, err := e.svc.LatestCheckpoint(context.Background(), taskID)
	if err != nil || cp == nil {
		t.Fatalf("读取检查点: %v", err)
	}
	return string(cp.Messages)
}
