package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 后台命令（第 20.3.8 节 E3，第 21.8.1 节，ADR-473）：
//   - shell_exec：与 bash 相同的门控（来源、命令审批、写前记录），但命令在平台进程的后台协程里执行（internal/run），
//     不占 worker。wait=true（默认）时本回合结束后任务进入 waiting_external（waiting_for.id = "shell:<execId>"，
//     TTL = 命令超时 + 2 分钟宽限）；命令结束时把【命令结束】结果追加到检查点并回到 running。wait=false 时任务继续，
//     之后用 shell_output 查看、shell_kill 终止。
//   - shell_output：命令状态与输出（stdout 按字符 offset / length 分段读取）；运行中的增量输出暂不可读（沙箱执行接口
//     只在结束时返回结果），结束后完整输出另见 fullOutput（ADR-297）。
//   - shell_kill：终止仍在运行的命令。
//   - 等待超过 TTL：任务转 blocked(timeout)，命令被终止；任务取消时同样终止。
//   - 命令只在启动它的实例内运行：进程重启后命令丢失，超过 deadline 后 shell_output 判定为 lost。
// 每个任务同时最多 maxAgentShellJobs 个运行中的后台命令。

const (
	AgentToolShellExec   = "shell_exec"
	AgentToolShellOutput = "shell_output"
	AgentToolShellKill   = "shell_kill"

	agentShellWaitPrefix = "shell:"
	agentShellWaitGrace  = 2 * time.Minute
	// 后台命令存活心跳（ADR-507）：所在实例每 agentShellBeatEvery 更新一次；超过 agentShellLostAfter 未更新判定丢失。
	agentShellBeatEvery         = 20 * time.Second
	agentShellLostAfter         = 90 * time.Second
	agentShellJobDefaultTimeout = 30 * time.Minute
	agentShellJobMaxTimeout     = 2 * time.Hour
	maxAgentShellJobs           = 3
	agentShellOutputDefaultLen  = 8000
	agentShellOutputMaxLen      = 16000
	agentShellEndMarker         = "【命令结束】"
)

const (
	agentShellExecSchema = `{"type":"object","additionalProperties":false,"required":["command"],"properties":{` +
		`"command":{"type":"string","minLength":1,"maxLength":8000,"description":"要在后台执行的 shell 命令（bash -lc，工作目录与 bash 相同）"},` +
		`"timeoutMs":{"type":"integer","minimum":1000,"maximum":7200000,"description":"可选超时毫秒（默认 1800000 即 30 分钟，最长 2 小时）"},` +
		`"wait":{"type":"boolean","description":"默认 true：本任务暂停等命令结束，结束后自动把结果交给你；false：命令在后台跑、你继续做别的，用 shell_output 查看"},` +
		`"description":{"type":"string","maxLength":120,"description":"用一句中文概括这条命令在做什么，员工在对话里看到的是这句话"}}}`
	agentShellOutputSchema = `{"type":"object","additionalProperties":false,"required":["execId"],"properties":{` +
		`"execId":{"type":"string","format":"uuid","description":"shell_exec 返回的 execId"},` +
		`"offset":{"type":"integer","minimum":0,"description":"stdout 的起始字符位置（默认 0）"},` +
		`"length":{"type":"integer","minimum":1,"maximum":16000,"description":"最多返回的字符数（默认 8000）"}}}`
	agentShellKillSchema = `{"type":"object","additionalProperties":false,"required":["execId"],"properties":{` +
		`"execId":{"type":"string","format":"uuid","description":"shell_exec 返回的 execId"}}}`
)

func agentShellJobToolDefs() []AgentToolDef {
	return []AgentToolDef{
		{Name: AgentToolShellExec, Title: "后台执行命令", InputSchema: json.RawMessage(agentShellExecSchema),
			Description: "在后台执行耗时较长的命令（编译、批量转换、长时间脚本，最长 2 小时）；几分钟内能结束的命令仍用 bash。" +
				"默认本任务暂停等待，命令结束后结果自动交给你；wait=false 时命令在后台跑，用 shell_output 查看、shell_kill 终止。"},
		{Name: AgentToolShellOutput, Title: "查看后台命令", InputSchema: json.RawMessage(agentShellOutputSchema),
			Description: "查看 shell_exec 启动的命令的状态与输出（stdout 可用 offset / length 分段读取）。运行中的命令暂时看不到输出，结束后可读。"},
		{Name: AgentToolShellKill, Title: "终止后台命令", InputSchema: json.RawMessage(agentShellKillSchema),
			Description: "终止 shell_exec 启动、仍在运行的命令。"},
	}
}

// agentParseShellExec 解析 shell_exec 参数：超时默认 30 分钟，1 秒–2 小时；wait 默认 true。
func agentParseShellExec(call agentToolCall) (string, time.Duration, bool, error) {
	var in struct {
		Command   string `json:"command"`
		TimeoutMS int64  `json:"timeoutMs"`
		Wait      *bool  `json:"wait"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return "", 0, false, fmt.Errorf("参数不是合法 JSON 对象")
	}
	cmd := strings.TrimSpace(in.Command)
	if cmd == "" {
		return "", 0, false, fmt.Errorf("command 不能为空")
	}
	if len([]rune(cmd)) > 8000 {
		return "", 0, false, fmt.Errorf("command 不得超过 8000 个字符")
	}
	timeout := agentShellJobDefaultTimeout
	if in.TimeoutMS != 0 {
		if in.TimeoutMS < 1000 || in.TimeoutMS > int64(agentShellJobMaxTimeout/time.Millisecond) {
			return "", 0, false, fmt.Errorf("timeoutMs 必须在 1000–7200000 之间")
		}
		timeout = time.Duration(in.TimeoutMS) * time.Millisecond
	}
	wait := in.Wait == nil || *in.Wait
	return cmd, timeout, wait, nil
}

// agentShellWaitJob 报告任务是否在等后台命令，返回命令 ID。
func agentShellWaitJob(t *Task) (uuid.UUID, bool) {
	if t == nil || t.State != TaskWaitingExternal || t.WaitingFor == nil || !strings.HasPrefix(t.WaitingFor.ID, agentShellWaitPrefix) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(strings.TrimPrefix(t.WaitingFor.ID, agentShellWaitPrefix))
	return id, err == nil
}

// ---- 本实例内运行中的命令 ----

type agentShellJobHandle struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	killed bool
}

// bounded: 按进行中的后台命令一项，命令结束时删除。
var agentShellJobs sync.Map // uuid.UUID → *agentShellJobHandle

// cancelAgentShellJobs 终止任务的全部后台命令（任务取消后调用）。
func (s *Service) cancelAgentShellJobs(ctx context.Context, taskID uuid.UUID) {
	var ids []uuid.UUID
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, taskToolsQ("shell_job_running_ids"), taskID)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		s.logWarn("读取任务的后台命令失败", "taskId", taskID.String(), "error", err)
		return
	}
	for _, id := range ids {
		s.killAgentShellJob(ctx, id, "任务已停止")
	}
}

// killAgentShellJob 把命令记为 killed 并终止本实例内的进程（不在本实例的命令会在超时后自行结束）。
func (s *Service) killAgentShellJob(ctx context.Context, jobID uuid.UUID, why string) bool {
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, taskToolsQ("shell_job_mark"), jobID, "killed", s.d.Now())
		return err
	}); err != nil {
		s.logWarn("记录后台命令终止失败", "execId", jobID.String(), "reason", why, "error", err)
	}
	v, ok := agentShellJobs.Load(jobID)
	if !ok {
		return false
	}
	h := v.(*agentShellJobHandle)
	h.mu.Lock()
	h.killed = true
	h.mu.Unlock()
	h.cancel()
	return true
}

func (s *Service) logWarn(msg string, args ...any) {
	if s.d.Logger != nil {
		s.d.Logger.Warn(msg, args...)
	}
}

// agentShellJob 是 agent_shell_job 的一行。
type agentShellJob struct {
	ID          uuid.UUID
	TaskID      uuid.UUID
	Command     string
	Description string
	Wait        bool
	Status      string
	StartedAt   time.Time
	DeadlineAt  time.Time
	EndedAt     *time.Time
	Result      json.RawMessage
}

func (s *Service) getAgentShellJob(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id uuid.UUID) (*agentShellJob, error) {
	var j agentShellJob
	var res []byte
	err := q.QueryRow(ctx, taskToolsQ("shell_job_get"), id).Scan(&j.ID, &j.TaskID, &j.Command, &j.Description, &j.Wait,
		&j.Status, &j.StartedAt, &j.DeadlineAt, &j.EndedAt, &res)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("后台命令")
	}
	if err != nil {
		return nil, fmt.Errorf("读取后台命令: %w", err)
	}
	j.Result = res
	return &j, nil
}

// agentStartShellJob 登记并在后台启动命令；返回命令 ID。
func (s *Service) agentStartShellJob(ctx context.Context, task *Task, shell AgentShell, cmd, desc string, timeout time.Duration, wait bool) (uuid.UUID, error) {
	id := s.d.NewID()
	now := s.d.Now()
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// 心跳过期的命令（实例重启后丢失）先判定丢失，不占名额（ADR-507）。
		if _, err := s.markStaleShellJobsTx(ctx, tx, &task.ID, 10); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, taskToolsQ("shell_job_running_count"), task.ID).Scan(&n); err != nil {
			return fmt.Errorf("统计运行中的后台命令: %w", err)
		}
		if n >= maxAgentShellJobs {
			return contract.Errorf(contract.CodeConflict, "本任务已有 %d 个后台命令在运行，请先等它们结束或用 shell_kill 终止", n)
		}
		if _, err := tx.Exec(ctx, taskToolsQ("shell_job_insert"), id, task.ID, task.UserID, cmd, truncateAgentRunes(desc, 120), wait,
			now, now.Add(timeout)); err != nil {
			return fmt.Errorf("登记后台命令: %w", err)
		}
		return nil
	})
	if err != nil {
		return uuid.Nil, err
	}
	jobCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h := &agentShellJobHandle{cancel: cancel}
	agentShellJobs.Store(id, h)
	snapshot := *task
	run.Go(jobCtx, "agent-shell-beat", func(c context.Context) error {
		s.agentShellBeat(c, id, h)
		return nil
	}, func(name string, err error) {
		s.logWarn("后台命令心跳异常", "execId", id.String(), "error", err)
	})
	run.Go(jobCtx, "agent-shell-job", func(c context.Context) error {
		defer agentShellJobs.Delete(id)
		defer cancel()
		res, xerr := shell.Exec(c, &snapshot, cmd, timeout)
		h.mu.Lock()
		killed := h.killed
		h.mu.Unlock()
		// 命令结束后的落库与唤醒不受取消影响。
		return s.finishAgentShellJob(context.WithoutCancel(c), id, snapshot.ID, res, xerr, killed)
	}, func(name string, err error) {
		s.logWarn("后台命令收尾失败", "execId", id.String(), "error", err)
	})
	return id, nil
}

// agentShellJobResult 把执行结果整理为工具结果（与 bash 同形；沙箱执行 ID 记为 runId，避免与 execId 混淆）。
func agentShellJobResult(res *AgentShellResult, xerr error) map[string]any {
	if res == nil {
		msg := "命令执行失败"
		if ce := contract.AsError(xerr); ce != nil && ce.Message != "" {
			msg = ce.Message
		} else if xerr != nil {
			msg = xerr.Error()
		}
		return map[string]any{"error": map[string]any{"code": "unavailable", "message": msg}}
	}
	out := map[string]any{"exitCode": res.ExitCode, "timedOut": res.TimedOut, "stdout": res.Stdout, "stderr": res.Stderr,
		"durationMs": res.DurationMS}
	if res.Canceled {
		out["canceled"] = true
	}
	if res.Warning != "" {
		out["warning"] = res.Warning
	}
	if res.ExecID != "" {
		out["runId"] = res.ExecID
	}
	if res.FullOutput != "" {
		out["fullOutput"] = res.FullOutput
	}
	if res.FullStderr != "" {
		out["fullStderr"] = res.FullStderr
	}
	if res.FullOutput != "" || res.FullStderr != "" {
		out["fullOutputHint"] = agentSpillHint
	}
	return out
}

// finishAgentShellJob 记录命令结果；任务正在等这条命令时追加【命令结束】并唤醒任务。
func (s *Service) finishAgentShellJob(ctx context.Context, jobID, taskID uuid.UUID, res *AgentShellResult, xerr error, killed bool) error {
	// 执行期间出过网的输出属于外部内容（ADR-241）：先标记任务，再唤醒，避免唤醒后的回合按旧来源判定。
	if res != nil {
		if src := agentShellOutputTaint(res); src != "" {
			if _, err := s.ensureTaskExternalSource(ctx, taskID, src); err != nil && !agentIsTerminalErr(err) {
				return err
			}
		}
	}
	status := "done"
	if killed {
		status = "killed"
	}
	out := agentShellJobResult(res, xerr)
	raw, _ := json.Marshal(out)
	if len(raw) > 60000 { // 列约束 64KB：摘要本身 ≤ 16KB，这里只防意外
		raw, _ = json.Marshal(map[string]any{"error": map[string]any{"code": "internal", "message": "命令输出过大，请查看 fullOutput"}})
	}
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
				return nil
			}
			return err
		}
		if _, err := tx.Exec(ctx, taskToolsQ("shell_job_finish"), jobID, status, s.d.Now(), string(raw)); err != nil {
			return fmt.Errorf("记录后台命令结果: %w", err)
		}
		return s.wakeShellWaitTx(ctx, tx, task, jobID)
	})
}

// wakeShellWaitTx 任务正在等这条命令且命令已结束时：追加【命令结束】结果并回到 running（幂等）。
func (s *Service) wakeShellWaitTx(ctx context.Context, tx pgx.Tx, task *Task, jobID uuid.UUID) error {
	if id, ok := agentShellWaitJob(task); !ok || id != jobID {
		return nil
	}
	job, err := s.getAgentShellJob(ctx, tx, jobID)
	if err != nil {
		return err
	}
	if job.Status == "running" {
		return nil
	}
	head, _ := json.Marshal(map[string]any{"execId": jobID.String(), "status": job.Status})
	text := agentShellEndMarker + "后台命令已结束 " + string(head) + "\n结果：" + string(job.Result)
	return s.resumeWaitingWithMessageTx(ctx, tx, task, text)
}

// agentShellAfterWait 进入等待后复核：命令若在进入等待之前已经结束，立即唤醒（避免错过结束事件只能等到超时）。
func (s *Service) agentShellAfterWait(ctx context.Context, taskID, jobID uuid.UUID) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		return s.wakeShellWaitTx(ctx, tx, task, jobID)
	})
}

// agentShellJobForTask 读取属于该任务的命令；其他任务的命令一律 not_found。
func (s *Service) agentShellJobForTask(ctx context.Context, task *Task, raw json.RawMessage) (*agentShellJob, error) {
	var in struct {
		ExecID string `json:"execId"`
	}
	_ = json.Unmarshal(raw, &in)
	id, err := uuid.Parse(strings.TrimSpace(in.ExecID))
	if err != nil {
		return nil, validationf("execId", reasonInvalid, "execId 必须是 shell_exec 返回的 ID")
	}
	var job *agentShellJob
	err = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		job, err = s.getAgentShellJob(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	if job.TaskID != task.ID {
		return nil, notFound("后台命令")
	}
	// 心跳过期仍是 running、且不在本实例运行：进程已丢失（实例重启等，ADR-507）。
	if job.Status == "running" {
		if lost, err := s.sweepLostShellJob(ctx, job.ID); err != nil {
			return nil, err
		} else if lost {
			if job, err = s.reloadShellJob(ctx, job.ID); err != nil {
				return nil, err
			}
		}
	}
	return job, nil
}

// agentShellOutput 实现 shell_output。
func (s *Service) agentShellOutput(ctx context.Context, task *Task, raw json.RawMessage) (map[string]any, error) {
	var in struct {
		Offset int `json:"offset"`
		Length int `json:"length"`
	}
	_ = json.Unmarshal(raw, &in)
	if in.Offset < 0 {
		return nil, validationf("offset", reasonInvalid, "offset 不能为负")
	}
	if in.Length <= 0 {
		in.Length = agentShellOutputDefaultLen
	}
	if in.Length > agentShellOutputMaxLen {
		in.Length = agentShellOutputMaxLen
	}
	job, err := s.agentShellJobForTask(ctx, task, raw)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"execId": job.ID.String(), "status": job.Status, "command": job.Command,
		"startedAt": job.StartedAt.UTC().Format(time.RFC3339)}
	switch job.Status {
	case "running":
		out["elapsedSeconds"] = int(s.d.Now().Sub(job.StartedAt).Seconds())
		out["deadlineAt"] = job.DeadlineAt.UTC().Format(time.RFC3339)
		out["note"] = "命令仍在运行；运行中的输出暂时无法读取，结束后再查看"
		return out, nil
	case "lost":
		out["note"] = "命令所在的服务已重启，命令没有执行完，也没有输出；需要的话请重新执行"
		return out, nil
	}
	if job.EndedAt != nil {
		out["endedAt"] = job.EndedAt.UTC().Format(time.RFC3339)
	}
	var res map[string]any
	if len(job.Result) > 0 {
		_ = json.Unmarshal(job.Result, &res)
	}
	for k, v := range res {
		if k == "stdout" {
			continue
		}
		out[k] = v
	}
	stdout, _ := res["stdout"].(string)
	runes := []rune(stdout)
	if in.Offset > len(runes) {
		in.Offset = len(runes)
	}
	end := min(in.Offset+in.Length, len(runes))
	out["stdout"] = string(runes[in.Offset:end])
	out["offset"], out["totalLength"] = in.Offset, len(runes)
	if end < len(runes) {
		out["nextOffset"] = end
	}
	return out, nil
}

// agentShellKill 实现 shell_kill。
func (s *Service) agentShellKill(ctx context.Context, task *Task, raw json.RawMessage) (map[string]any, error) {
	job, err := s.agentShellJobForTask(ctx, task, raw)
	if err != nil {
		return nil, err
	}
	if job.Status != "running" {
		return map[string]any{"execId": job.ID.String(), "status": job.Status, "note": "命令已经结束，无需终止"}, nil
	}
	if !s.killAgentShellJob(ctx, job.ID, "shell_kill") {
		return map[string]any{"execId": job.ID.String(), "status": "killed",
			"note": "命令不在当前服务实例上运行，已记为终止；进程会在超时（" + job.DeadlineAt.UTC().Format(time.RFC3339) + "）前自行结束"}, nil
	}
	return map[string]any{"execId": job.ID.String(), "status": "killed"}, nil
}

// agentRunShellReadTool 执行 shell_output / shell_kill，错误转为工具结果。
func (s *Service) agentRunShellReadTool(ctx context.Context, task *Task, call agentToolCall) ([]byte, bool, error) {
	if call.InputError != "" {
		return agentTaskToolErr(validationf("input", reasonInvalid, "参数不合法：%s", call.InputError)), true, nil
	}
	var out map[string]any
	var err error
	if call.Name == AgentToolShellKill {
		out, err = s.agentShellKill(ctx, task, call.Input)
	} else {
		out, err = s.agentShellOutput(ctx, task, call.Input)
	}
	if err != nil {
		if !isContractErr(err) {
			return nil, false, err
		}
		return agentTaskToolErr(err), true, nil
	}
	raw, _ := json.Marshal(out)
	return raw, false, nil
}

// shellBeatEvery 返回心跳间隔（测试可调短）。
func (s *Service) shellBeatEvery() time.Duration {
	if s.shellBeat > 0 {
		return s.shellBeat
	}
	return agentShellBeatEvery
}

// agentShellBeat 在命令运行期间定时写心跳（ADR-507）：命令被别的实例记为结束（shell_kill、取消落到另一个实例）
// 或任务已结束（done / failed / cancelled，wait=false 的命令不再有人读取）时终止本地进程。jobCtx 结束即退出。
func (s *Service) agentShellBeat(ctx context.Context, id uuid.UUID, h *agentShellJobHandle) {
	t := time.NewTicker(s.shellBeatEvery())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var status string
		var taskState TaskState
		err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, taskToolsQ("shell_job_beat"), id, s.d.Now()).Scan(&status, &taskState)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return // 命令行已随任务删除
		}
		if err != nil {
			if ctx.Err() == nil {
				s.logWarn("写后台命令心跳失败", "execId", id.String(), "error", err)
			}
			continue
		}
		switch {
		case status != "running":
			h.mu.Lock()
			h.killed = status == "killed"
			h.mu.Unlock()
			h.cancel()
			return
		case taskState.IsTerminal():
			s.killAgentShellJob(context.WithoutCancel(ctx), id, "任务已结束")
			return
		}
	}
}

// localShellJobIDs 返回本实例正在运行的命令。
func localShellJobIDs() []uuid.UUID {
	ids := []uuid.UUID{}
	agentShellJobs.Range(func(k, _ any) bool {
		ids = append(ids, k.(uuid.UUID))
		return true
	})
	return ids
}

var agentShellLostResult = `{"error":{"code":"unavailable","message":"命令所在的服务实例已重启或停止，命令没有运行完；需要时请重新执行"}}`

// markStaleShellJobsTx 在事务内把心跳过期的 running 命令判定为丢失（不含本实例正在运行的），返回判定的命令。
// taskID 为空时不限任务。
func (s *Service) markStaleShellJobsTx(ctx context.Context, tx pgx.Tx, taskID *uuid.UUID, limit int) ([][2]uuid.UUID, error) {
	now := s.d.Now()
	rows, err := tx.Query(ctx, taskToolsQ("shell_job_stale"), now.Add(-agentShellLostAfter), now.Add(-agentShellWaitGrace), localShellJobIDs(), taskID, limit)
	if err != nil {
		return nil, fmt.Errorf("查找丢失的后台命令: %w", err)
	}
	var out [][2]uuid.UUID
	for rows.Next() {
		var p [2]uuid.UUID
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, p := range out {
		if _, err := tx.Exec(ctx, taskToolsQ("shell_job_lost"), p[0], now, agentShellLostResult); err != nil {
			return nil, fmt.Errorf("记录后台命令丢失: %w", err)
		}
	}
	return out, nil
}

// SweepLostShellJobs 是维护扫描的一步（ADR-507）：心跳过期的后台命令判定丢失，等它的任务立即唤醒（不必等满命令超时）。
// 每条命令一个事务，先锁任务再改命令（与 finishAgentShellJob 的加锁顺序相同）。
func (s *Service) SweepLostShellJobs(ctx context.Context, limit int) (int, error) {
	var stale [][2]uuid.UUID
	now := s.d.Now()
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, taskToolsQ("shell_job_stale"), now.Add(-agentShellLostAfter), now.Add(-agentShellWaitGrace), localShellJobIDs(), nil, limit)
		if err != nil {
			return fmt.Errorf("查找丢失的后台命令: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var p [2]uuid.UUID
			if err := rows.Scan(&p[0], &p[1]); err != nil {
				return err
			}
			stale = append(stale, p)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range stale {
		if lost, err := s.sweepLostShellJob(ctx, p[0]); err != nil {
			s.logWarn("判定后台命令丢失失败", "execId", p[0].String(), "error", err)
		} else if lost {
			n++
		}
	}
	return n, nil
}

// sweepLostShellJob 命令心跳过期时判定丢失并唤醒等它的任务；返回是否判定。
func (s *Service) sweepLostShellJob(ctx context.Context, jobID uuid.UUID) (bool, error) {
	lost := false
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		job, err := s.getAgentShellJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		task, err := s.loadTaskTx(ctx, tx, job.TaskID, true)
		if err != nil {
			return err
		}
		marked, err := s.markStaleShellJobsTx(ctx, tx, &job.TaskID, 50)
		if err != nil {
			return err
		}
		for _, p := range marked {
			if p[0] == jobID {
				lost = true
			}
		}
		if !lost {
			return nil
		}
		return s.wakeShellWaitTx(ctx, tx, task, jobID)
	})
	return lost, err
}

func (s *Service) reloadShellJob(ctx context.Context, id uuid.UUID) (*agentShellJob, error) {
	var job *agentShellJob
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		job, err = s.getAgentShellJob(ctx, tx, id)
		return err
	})
	return job, err
}
