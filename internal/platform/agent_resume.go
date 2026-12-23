package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// Agent 确认/审批回灌（审计 H4-2，20.3.4/20.3.9）：
// 用户允许并执行成功、或拒绝/执行失败后，把该次工具调用结果写入等待中的回合、完成回合、写检查点，
// 并把任务从 waiting_approval 唤醒回 running；下一次 Claim/RunTask 从检查点继续（模型能看到工具结果）。
// 任务已被取消/超时/已恢复时幂等 no-op（返回 nil），不影响确认/审批本身的结果。
//
// 说明：审批路径由 cmd 的 lateApproved 在 InvokeApproved 成功后调用 ResumeAgentApprovalResult；
// 确认路径由 confirmationDecide 在执行/拒绝后调用 resumeAgentConfirmation。审批被拒绝/过期仍由
// waiting_approval 的 TTL 到期转 blocked（拒绝回灌审批留待后续）。

// ResumeAgentApprovalResult 审批通过并执行成功后回灌 Agent 任务（clientID 非 agent:<uuid> 时 no-op）。
func (s *Service) ResumeAgentApprovalResult(ctx context.Context, clientID, approvalInstanceID string, result json.RawMessage) error {
	return s.ResumeAgentWaitingResult(ctx, clientID, approvalInstanceID, result, false)
}

// ResumeAgentWaitingResult 把一次性工具结果回灌到 waiting_approval 任务并唤醒回 running。
// result 为该工具调用的结果 JSON；isError 表示结果应作为错误 tool_result 回灌（拒绝/执行失败）。
func (s *Service) ResumeAgentWaitingResult(ctx context.Context, clientID, waitingID string, result json.RawMessage, isError bool) error {
	taskID, ok := agentTaskIDFromClientID(clientID)
	if !ok || waitingID == "" {
		return nil
	}
	raw := bytes.TrimSpace(result)
	if len(raw) == 0 || !json.Valid(raw) {
		raw = json.RawMessage(`{}`)
	}
	var resumedAtTurn int
	var resumedCall TurnToolCall // 回灌的调用（补发 tool_result 与卡片，ADR-278）
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) && (ce.Code == contract.CodeNotFound || ce.Code == contract.CodeConflict) {
				return nil
			}
			return err
		}
		// 仅当任务仍在该等待上才回灌；已取消/超时/已恢复/等待已变化 → 幂等 no-op。
		if task.State != TaskWaitingApproval || task.WaitingFor == nil || task.WaitingFor.ID != waitingID {
			return nil
		}
		turns, err := s.listTurnsTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		var turn *TurnRecord
		for i := range turns {
			if turns[i].State == TurnStreaming {
				turn = &turns[i]
			}
		}
		if turn == nil {
			return nil
		}
		calls := slices.Clone(turn.ToolCalls)
		idx := -1
		for i, c := range calls {
			if c.SideEffect && !c.HasResult() {
				idx = i
				break
			}
		}
		if idx < 0 {
			for i, c := range calls {
				if !c.HasResult() {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			return nil
		}
		// 双保险：恢复前复核持久化响应与该调用配对（旧数据/损坏数据不写非法检查点）。
		if err := s.validateWaitingTurnForResumeTx(ctx, tx, taskID); err != nil {
			return err
		}
		calls[idx].Result = raw
		resumedCall = calls[idx]
		callsArg, err := encodeToolCalls(calls)
		if err != nil {
			return err
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_turn_record SET state = 'done', tool_calls = $3::jsonb, ended_at = $4
WHERE task_id = $1 AND seq = $2 AND state = 'streaming'`, taskID, turn.Seq, callsArg, now); err != nil {
			return fmt.Errorf("完成等待中的回合: %w", err)
		}
		// 组装下一回合的检查点消息：本回合请求 messages + assistant（text/tool_use）+ 全部工具结果。
		var req agentTurnRequestRecord
		_ = json.Unmarshal(turn.Request, &req)
		base := stripAgentExternalMessages(req.Messages)
		if len(base) == 0 {
			base = []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: task.Goal}}}}
		}
		var resp AgentModelResponse
		_ = json.Unmarshal(turn.Response, &resp)
		resultBlocks := make([]AgentContentBlock, 0, len(calls))
		for i, c := range calls {
			resultBlocks = append(resultBlocks, agentToolResultBlock(c.ID, string(c.Result), isError && i == idx))
		}
		next := appendAgentNextMessages(base, resp.Content, resultBlocks)
		if _, err := s.saveCheckpointTx(ctx, tx, SaveCheckpointInput{
			TaskID: taskID, TurnSeq: turn.Seq, Messages: encodeAgentMessages(next),
		}, now); err != nil {
			return err
		}
		// 默认墙钟任务：等待审批/确认期间不计入 15m；恢复时顺延为 now+15m（显式 deadlineAt 不延长）。
		if err := s.extendDefaultAgentDeadlineTx(ctx, tx, task, now); err != nil {
			return err
		}
		if _, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
			TaskID: taskID, To: TaskRunning, Trigger: TriggerWaitResolved,
		}, nil); err != nil {
			return err
		}
		resumedAtTurn = turn.Seq
		return nil
	})
	if err != nil {
		return err
	}
	if resumedAtTurn > 0 {
		s.emitResumedToolResult(ctx, taskID, resumedAtTurn, resumedCall, isError)
		s.agentEmitEvent(ctx, taskID, TaskEventTurnCompleted, map[string]any{
			"seq": resumedAtTurn, "resumed": true, "toolResult": isError,
		})
	}
	return nil
}

// resumeAgentConfirmation 在确认被允许/拒绝后尝试回灌 Agent 任务（非 agent 确认或任务已不在等待时 no-op）。
func (s *Service) resumeAgentConfirmation(ctx context.Context, conf *PendingConfirmation, result json.RawMessage, isError bool) {
	if conf == nil {
		return
	}
	if err := s.ResumeAgentWaitingResult(ctx, conf.ClientID, conf.ID.String(), result, isError); err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("确认结果回灌 Agent 任务失败", "confirmationId", conf.ID.String(), "error", err)
		}
	}
}

// AgentConfirmationDeniedResult 是用户拒绝确认时回灌给模型的工具结果（业务语言，不暴露内部细节）。
func AgentConfirmationDeniedResult() json.RawMessage {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code": "confirmation_denied", "message": "用户拒绝了该操作，请勿重复尝试，可向用户说明或换一种方式",
	}})
	return rawJSON(b)
}

// extendDefaultAgentDeadlineTx 对未显式设置 deadlineAt 的任务，把持久化的默认墙钟截止时间顺延为 now+单任务连续运行上限（默认 120 分钟，ADR-307）。
// 用于 waiting_approval 恢复与 blocked 继续：等待/阻塞不应消耗默认 15 分钟执行窗口（H3-1/H4-2）。
func (s *Service) extendDefaultAgentDeadlineTx(ctx context.Context, tx pgx.Tx, task *Task, now time.Time) error {
	if task == nil {
		return nil
	}
	if b := parseAgentBudget(task.Budget); b.DeadlineAt != nil {
		return nil
	}
	rawMap := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(task.Used)) > 0 {
		if err := json.Unmarshal(task.Used, &rawMap); err != nil {
			rawMap = map[string]json.RawMessage{}
		}
	}
	limits, err := loadAgentTaskLimitsTx(ctx, tx) // 默认 120 分钟，管理员可调（ADR-307）
	if err != nil {
		return err
	}
	deadline := now.Add(limits.ActiveWindow).UTC().Format(time.RFC3339)
	b, _ := json.Marshal(deadline)
	rawMap["deadlineAt"] = b
	usedJSON, err := json.Marshal(rawMap)
	if err != nil {
		return fmt.Errorf("编码任务 used: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = $2::jsonb, updated_at = GREATEST(updated_at, $3) WHERE id = $1`,
		task.ID, string(usedJSON), now); err != nil {
		return fmt.Errorf("顺延任务墙钟: %w", err)
	}
	task.Used = usedJSON
	return nil
}

var _ = uuid.Nil

// ---- 确认/审批执行与取消的串行化（审计 H4-3 TOCTOU）----
//
// 设计：执行前在任务行上原子「占位」used.executing=<token>（与等待状态/TTL 校验同一事务），
// 取消/超时/失败等离开 waiting_approval 的迁移（transitionTaskTx）见占位即返回 conflict（请稍后重试）；
// 执行完成（含回灌/running）后释放占位。因此取消与执行二者必有明确先后：
//   - 取消先提交 → 占位事务见任务已 cancelled → 不执行；
//   - 执行先占位 → 取消被拒绝（不出现“已取消但仍执行”）；执行完成后再取消正常生效。
//
// 进程崩溃时占位随任务保持，需人工/维护清理（当前由 24h waiting TTL→blocked 收敛；占位不阻止 blocked 迁移以外路径）。
const (
	agentExecutingKey        = "executing"
	agentExecutionStaleAfter = 10 * time.Minute // 占位超过该时长视为进程崩溃遗留，允许取消/超时收敛（避免永久卡死）
)

// agentExecutionRenewInterval 是执行期间刷新占位时间戳的间隔（测试可缩短；须明显小于 stale 阈值）。
var agentExecutionRenewInterval = 5 * time.Minute

// agentExecutionTimeout 是单次确认/审批执行的上限（防 handler 挂死导致占位永久续期、任务永远无法取消；测试可缩短）。
var agentExecutionTimeout = 5 * time.Minute

// newAgentExecutionToken 生成带时间戳的执行占位 token；时间戳用于判断崩溃遗留占位是否过期。
func newAgentExecutionToken(kind, id string, now time.Time) string {
	// 毫秒时间戳：同一秒内的续期也能被观察到（秒级会让 10ms 测试/短续期产生相同 token）。
	return kind + ":" + id + ":" + strconv.FormatInt(now.UnixMilli(), 10)
}

func parseAgentExecuting(raw json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	v, ok := m[agentExecutingKey]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

// agentExecutionFresh 报告占位是否仍新鲜（未超过 stale 阈值）；无法解析时间戳按非新鲜处理（允许取消收敛）。
func agentExecutionFresh(token string, now time.Time) bool {
	i := strings.LastIndex(token, ":")
	if i < 0 || i+1 >= len(token) {
		return false
	}
	ts, err := strconv.ParseInt(token[i+1:], 10, 64)
	if err != nil {
		return false
	}
	t := time.UnixMilli(ts)
	if ts < 1_000_000_000_000 { // 兼容秒级旧 token（测试/历史）
		t = time.Unix(ts, 0)
	}
	return now.Sub(t) <= agentExecutionStaleAfter
}

// reserveAgentExecution 在任务行锁内校验 waiting_approval/等待 TTL 并写入执行占位；返回释放函数。
func (s *Service) reserveAgentExecution(ctx context.Context, taskID uuid.UUID, waitingID, token string) (func(), error) {
	prefix := token
	if i := strings.LastIndex(token, ":"); i > 0 {
		prefix = token[:i]
	}
	var tokMu sync.Mutex // 保护 curToken
	var opMu sync.Mutex  // 串行化续期更新与释放，避免释放后又被续期写回
	curToken := token
	renewCtx, stopRenew := context.WithCancel(context.Background())
	release := func() {
		stopRenew()
		opMu.Lock()
		defer opMu.Unlock()
		tokMu.Lock()
		tok := curToken
		tokMu.Unlock()
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := s.platformWrite(bg, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = COALESCE(used, '{}'::jsonb) - $2
WHERE id = $1 AND used->>$2 = $3`, taskID, agentExecutingKey, tok)
			return err
		}); err != nil && s.d.Logger != nil {
			s.d.Logger.Warn("释放 Agent 执行占位失败（将等待陈旧阈值自动收敛）", "taskId", taskID.String(), "error", err)
		}
	}
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		now := s.d.Now()
		if task.State != TaskWaitingApproval || task.WaitingFor == nil || task.WaitingFor.ID != waitingID {
			return contract.Errorf(contract.CodeConflict, "任务已不在等待该操作的状态，不能执行")
		}
		if task.WaitingFor.ExpiresAt.IsZero() || !task.WaitingFor.ExpiresAt.After(now) {
			return contract.Errorf(contract.CodeConflict, "任务等待已超时，不能执行该操作")
		}
		if ex := parseAgentExecuting(task.Used); ex != "" && agentExecutionFresh(ex, now) {
			return contract.Errorf(contract.CodeConflict, "该任务的操作正在执行中，请稍后重试")
		}
		// 升级前旧等待回合可能缺少持久化 assistant 响应：无法重建 tool_use/tool_result 配对；在调用能力前 fail-closed，
		// 不执行副作用，提示取消后重新发起（审计 H4-2 升级残余）。
		if err := s.validateWaitingTurnForResumeTx(ctx, tx, taskID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used, '{}'::jsonb), '{executing}', to_jsonb($2::text)), updated_at = GREATEST(updated_at, $3) WHERE id = $1`,
			taskID, token, now); err != nil {
			return fmt.Errorf("写入执行占位: %w", err)
		}
		return nil
	})
	if err != nil {
		stopRenew()
		return nil, err
	}
	// 执行期间定期刷新占位时间戳（长执行 > stale 阈值仍保持串行化；进程崩溃则停止刷新，10 分钟后可收敛）。
	if agentExecutionRenewInterval > 0 {
		run.Go(renewCtx, "agent-exec-renew", func(c context.Context) error {
			t := time.NewTicker(agentExecutionRenewInterval)
			defer t.Stop()
			for {
				select {
				case <-c.Done():
					return nil
				case <-t.C:
				}
				opMu.Lock()
				if c.Err() != nil {
					opMu.Unlock()
					return nil
				}
				tokMu.Lock()
				old := curToken
				next := prefix + ":" + strconv.FormatInt(s.d.Now().UnixMilli(), 10)
				tokMu.Unlock()
				bg, cancel := context.WithTimeout(context.WithoutCancel(c), 3*time.Second)
				var rows int64
				uerr := s.platformWrite(bg, func(ctx context.Context, tx pgx.Tx) error {
					tag, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used, '{}'::jsonb), '{executing}', to_jsonb($3::text)), updated_at = GREATEST(updated_at, $4)
WHERE id = $1 AND used->>'executing' = $2`, taskID, old, next, s.d.Now())
					if err == nil {
						rows = tag.RowsAffected()
					}
					return err
				})
				cancel()
				if uerr != nil {
					opMu.Unlock()
					if s.d.Logger != nil {
						s.d.Logger.Warn("刷新 Agent 执行占位失败", "taskId", taskID.String(), "error", uerr)
					}
					continue
				}
				if rows == 0 {
					opMu.Unlock()
					return nil // 占位已被清理/替换，停止续期
				}
				tokMu.Lock()
				curToken = next
				tokMu.Unlock()
				opMu.Unlock()
			}
		}, func(name string, err error) {
			if s.d.Logger != nil {
				s.d.Logger.Error("Agent 执行占位续期异常", "taskId", taskID.String(), "error", err)
			}
		})
	}
	return release, nil
}

// validateWaitingTurnForResumeTx 校验等待中的 streaming 回合能安全恢复：存在未决调用，且有持久化 assistant tool_use 响应
// 与未决调用 ID 配对；否则拒绝执行（升级前旧数据 fail-closed，不产生非法检查点/不执行副作用）。
func (s *Service) validateWaitingTurnForResumeTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) error {
	turns, err := s.listTurnsTx(ctx, tx, taskID)
	if err != nil {
		return err
	}
	for i := range turns {
		if turns[i].State != TurnStreaming {
			continue
		}
		t := turns[i]
		pendingID := ""
		for _, c := range t.ToolCalls {
			if !c.HasResult() {
				pendingID = c.ID
				break
			}
		}
		if pendingID == "" {
			continue
		}
		if len(bytes.TrimSpace(t.Response)) == 0 {
			return contract.Errorf(contract.CodeConflict, "等待回合缺少模型响应（可能为升级前数据），无法恢复工具调用配对；请取消后重新发起")
		}
		var resp AgentModelResponse
		if err := json.Unmarshal(t.Response, &resp); err != nil {
			return contract.Errorf(contract.CodeConflict, "等待回合模型响应损坏，无法恢复；请取消后重新发起")
		}
		paired := false
		for _, b := range resp.Content {
			if b.Type == AgentBlockToolUse && b.ID == pendingID {
				paired = true
				break
			}
		}
		if !paired {
			return contract.Errorf(contract.CodeConflict, "等待回合缺少与未决调用配对的 assistant tool_use，无法恢复；请取消后重新发起")
		}
	}
	return nil
}

// ExecuteAgentApproval 在审批通过后执行冻结调用并回灌 Agent 任务（审计 H4-3：执行占位串行化取消）。
// 非 agent:<uuid> 的 client 直接执行 invoke（保持既有审批行为）；执行失败/回灌失败返回错误让 workflow 幂等重试。
func (s *Service) ExecuteAgentApproval(ctx context.Context, clientID, approvalID string, invoke func(context.Context) (*contract.Result, error)) (*contract.Result, error) {
	taskID, ok := agentTaskIDFromClientID(clientID)
	if !ok {
		return invoke(ctx)
	}
	release, rerr := s.reserveAgentExecution(ctx, taskID, approvalID, newAgentExecutionToken("approval", approvalID, s.d.Now()))
	if rerr != nil {
		return nil, rerr
	}
	defer release()
	invokeCtx := ctx
	cancelInvoke := func() {}
	if agentExecutionTimeout > 0 {
		invokeCtx, cancelInvoke = context.WithTimeout(ctx, agentExecutionTimeout)
	}
	defer cancelInvoke()
	res, err := invoke(invokeCtx)
	if err != nil {
		return nil, err
	}
	var resultJSON json.RawMessage = json.RawMessage(`{}`)
	if res != nil {
		if res.Value != nil {
			if b, jerr := json.Marshal(res.Value); jerr == nil {
				resultJSON = rawJSON(b)
			}
		} else if res.Text != "" {
			if b, jerr := json.Marshal(map[string]any{"text": res.Text}); jerr == nil {
				resultJSON = rawJSON(b)
			}
		}
	}
	if rerr := s.ResumeAgentApprovalResult(ctx, clientID, approvalID, resultJSON); rerr != nil {
		return nil, rerr
	}
	return res, nil
}

// AnswerAgentUserQuestion 提交 waiting_user 任务的回答并恢复 running（20.3.4 追问卡：写入回答 → running）。
// 回答以「用户回答」消息追加到最新检查点（保持 assistant ask_user tool_use / tool_result 配对），再写新检查点并迁移；
// 默认墙钟顺延（等待不计入 15m）。仅 waiting_user 可提交；非该状态返回 conflict。
func (s *Service) AnswerAgentUserQuestion(ctx context.Context, taskID uuid.UUID, answers json.RawMessage, actor *uuid.UUID) (*Task, error) {
	raw := bytes.TrimSpace(answers)
	if len(raw) == 0 || !json.Valid(raw) || bytes.Equal(raw, []byte("null")) {
		return nil, validationf("answers", reasonInvalid, "answers 必须是合法 JSON 对象")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) == 0 {
		return nil, validationf("answers", reasonInvalid, "answers 必须是非空 JSON 对象（如 {\"q1\":\"Q4\"}）")
	}
	if len(raw) > 8000 {
		return nil, validationf("answers", reasonInvalid, "answers 不得超过 8000 字节")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, validationf("answers", reasonInvalid, "answers 必须是合法 JSON")
	}
	var out *Task
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		if task.State != TaskWaitingUser || task.WaitingFor == nil {
			return contract.Errorf(contract.CodeConflict, "任务当前不在等待用户回答（%s）", task.State)
		}
		if task.WaitingFor.ExpiresAt.IsZero() || !task.WaitingFor.ExpiresAt.After(s.d.Now()) {
			return contract.Errorf(contract.CodeConflict, "任务等待回答已超时，不能提交回答")
		}
		cp, err := s.latestCheckpointTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if cp == nil || cp.TurnSeq < 1 {
			return contract.Errorf(contract.CodeConflict, "任务没有可恢复的检查点，无法提交回答")
		}
		msgs, err := decodeAgentMessages(cp.Messages)
		if err != nil {
			return err
		}
		msgs = append(msgs, AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{{
			Type: AgentBlockText, Text: "【用户回答】" + compact.String(),
		}}})
		now := s.d.Now()
		if _, err := s.saveCheckpointTx(ctx, tx, SaveCheckpointInput{
			TaskID: taskID, TurnSeq: cp.TurnSeq, Messages: encodeAgentMessages(msgs),
		}, now); err != nil {
			return err
		}
		if err := s.extendDefaultAgentDeadlineTx(ctx, tx, task, now); err != nil {
			return err
		}
		if err := recordBashApprovalTx(ctx, tx, task, obj); err != nil {
			return err
		}
		if err := s.recordBrowserGrantTx(ctx, tx, task, obj); err != nil { // 站点授权（ADR-293）
			return err
		}
		updated, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
			TaskID: taskID, To: TaskRunning, Trigger: TriggerWaitResolved, Actor: actor,
		}, nil)
		if err != nil {
			return err
		}
		out = updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ResumeAgentApprovalOutcome 审批实例以 rejected/withdrawn 结束时，把拒绝结果回灌等待中的 Agent 任务（H4-2 审批拒绝/撤回路径）。
// 审批通过的执行结果由 cmd lateApproved 的 ExecuteAgentApproval 回灌；本方法只处理未执行（拒绝/撤回）的结束状态。
// 找不到等待该审批的 Agent 任务时 no-op；回灌失败返回错误，由调用方重试/记录。
func (s *Service) ResumeAgentApprovalOutcome(ctx context.Context, approvalInstanceID uuid.UUID, status string) error {
	if approvalInstanceID == uuid.Nil {
		return nil
	}
	msg := ""
	switch status {
	case "rejected":
		msg = "审批被拒绝，操作未执行；请向用户说明或调整方案后重试"
	case "withdrawn":
		msg = "审批已被发起人撤回，操作未执行；请向用户说明或调整方案"
	case "failed":
		msg = "审批已通过但执行失败，操作可能未完成；请向用户说明或确认后重试"
	case "expired":
		msg = "审批超过 24 小时仍未处理，已自动撤回，操作未执行；请告诉用户，并建议重新发起或线下催办审批人"
	default:
		return nil
	}
	// 回调来自审批请求/任务处理 goroutine：使用脱离取消的短超时上下文，避免请求取消导致标记/回灌/清理半途而废。
	bg, cancelBG := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancelBG()
	ctx = bg
	var taskID uuid.UUID
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_task
WHERE state = 'waiting_approval' AND waiting_for->>'id' = $1 ORDER BY created_at DESC LIMIT 1`, approvalInstanceID.String()).Scan(&taskID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("查找等待审批的 Agent 任务: %w", err)
	}
	// 先持久化待回灌结果标记（含 approvalId，扫描时校验当前等待 ID，避免旧标记错误唤醒新等待）；
	// 回调失败/进程中断后由 ResumeStaleAgentApprovals 重试；成功后按 approvalId 清除标记。
	marker, _ := json.Marshal(map[string]any{"status": status, "approvalId": approvalInstanceID.String()})
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used, '{}'::jsonb), '{approvalOutcome}', $2::jsonb), updated_at = GREATEST(updated_at, $3) WHERE id = $1`,
			taskID, string(marker), s.d.Now())
		return err
	}); err != nil {
		return fmt.Errorf("记录审批结束待回灌标记: %w", err)
	}
	result, _ := json.Marshal(map[string]any{"error": map[string]any{"code": "approval_" + status, "message": msg}})
	if rerr := s.ResumeAgentWaitingResult(ctx, "agent:"+taskID.String(), approvalInstanceID.String(), rawJSON(result), true); rerr != nil {
		return rerr
	}
	if cerr := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = COALESCE(used, '{}'::jsonb) - 'approvalOutcome'
WHERE id = $1 AND used->'approvalOutcome'->>'approvalId' = $2`, taskID, approvalInstanceID.String())
		return err
	}); cerr != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("清除审批结束标记失败（下轮维护将按 approvalId 校验并清理）", "taskId", taskID.String(), "error", cerr)
		}
	}
	return nil
}

// ResumeStaleAgentApprovals 维护补偿：审批拒绝/撤回回调失败时 ResumeAgentApprovalOutcome 已写入待回灌标记；
// 扫描仍 waiting_approval 且带 approvalOutcome 标记的任务重试回灌（成功清除标记；幂等；失败下轮重试）。
func (s *Service) ResumeStaleAgentApprovals(ctx context.Context, limit int) int {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	type item struct {
		taskID    uuid.UUID
		waitingID string
		status    string
	}
	var items []item
	var stale []uuid.UUID
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, qerr := tx.Query(ctx, `SELECT id, waiting_for->>'id', used->'approvalOutcome' FROM platform.agent_task
WHERE state = 'waiting_approval' AND used ? 'approvalOutcome' ORDER BY created_at ASC LIMIT $1`, limit)
		if qerr != nil {
			return qerr
		}
		defer r.Close()
		for r.Next() {
			var x item
			var markerRaw []byte
			if err := r.Scan(&x.taskID, &x.waitingID, &markerRaw); err != nil {
				return err
			}
			var m struct {
				Status     string `json:"status"`
				ApprovalID string `json:"approvalId"`
			}
			if err := json.Unmarshal(markerRaw, &m); err != nil || m.Status == "" || m.ApprovalID != x.waitingID {
				// 旧格式/陈旧标记（与当前等待 ID 不匹配）：读完后清理并跳过，避免旧审批结果唤醒新的等待。
				// 不在 rows 循环里另开写事务（会同时占两条连接，审计 6.2-7）。
				stale = append(stale, x.taskID)
				continue
			}
			x.status = m.Status
			items = append(items, x)
		}
		return r.Err()
	})
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("扫描待补偿审批结果失败", "error", err)
		}
		return 0
	}
	for _, tid := range stale {
		if cerr := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = COALESCE(used, '{}'::jsonb) - 'approvalOutcome' WHERE id = $1`, tid)
			return err
		}); cerr != nil && s.d.Logger != nil {
			s.d.Logger.Warn("清理陈旧审批结果标记失败", "taskId", tid.String(), "error", cerr)
		}
	}
	resumed := 0
	for _, x := range items {
		instID, perr := uuid.Parse(x.waitingID)
		if perr != nil {
			continue
		}
		if rerr := s.ResumeAgentApprovalOutcome(ctx, instID, x.status); rerr != nil {
			if s.d.Logger != nil {
				s.d.Logger.Warn("补偿回灌审批结束结果失败", "taskId", x.taskID.String(), "status", x.status, "error", rerr)
			}
			continue
		}
		resumed++
	}
	return resumed
}

// ResumeStaleAgentConfirmations 维护补偿：确认已进入终态（executed/failed/rejected）但 Agent 任务仍停在 waiting_approval
// （例如回灌时 DB 暂态失败只记日志、进程在回灌前崩溃后由 CleanupConfirmations 收敛）时，重新回灌并恢复 running。
// 由 worker 维护扫描每个 tick 调用；幂等（任务已不在等待时 no-op）；单条失败只记日志、下轮重试。
func (s *Service) ResumeStaleAgentConfirmations(ctx context.Context, limit int) int {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	type stale struct {
		taskID      uuid.UUID
		confID      string
		status      string
		result      []byte
		agentResult []byte
		used        []byte
	}
	var rows []stale
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, qerr := tx.Query(ctx, `SELECT t.id, pc.id::text, pc.status, pc.result, pc.agent_result, t.used
FROM platform.agent_task t JOIN platform.pending_confirmation pc ON pc.id = CASE WHEN pg_input_is_valid(t.waiting_for->>'id', 'uuid') THEN (t.waiting_for->>'id')::uuid END
WHERE t.state = 'waiting_approval' AND pc.status IN ('executed', 'failed', 'rejected')
ORDER BY t.created_at ASC LIMIT $1`, limit)
		if qerr != nil {
			return qerr
		}
		defer r.Close()
		for r.Next() {
			var x stale
			if err := r.Scan(&x.taskID, &x.confID, &x.status, &x.result, &x.agentResult, &x.used); err != nil {
				return err
			}
			rows = append(rows, x)
		}
		return r.Err()
	})
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("扫描待补偿确认失败", "error", err)
		}
		return 0
	}
	resumed := 0
	for _, x := range rows {
		// 执行占位仍新鲜（确认/审批正在执行/回灌中）：跳过，避免与 confirmationDecide 的完整结果回灌竞态；
		// 释放后（或崩溃 10 分钟陈旧后）下一 tick 再补偿。
		if ex := parseAgentExecuting(rawJSON(bytes.TrimSpace(x.used))); ex != "" && agentExecutionFresh(ex, s.d.Now()) {
			continue
		}
		var result json.RawMessage
		isErr := x.status != "executed"
		// 优先 agent_result（完整结果/真实错误）；旧数据无该列时退回 result（identProjection）或通用错误。
		full := bytes.TrimSpace(x.agentResult)
		if isErr {
			if len(full) > 0 && json.Valid(full) {
				result = rawJSON(full)
			} else {
				msg := "确认执行失败，操作未执行；请向用户说明"
				code := "confirmation_failed"
				if x.status == "rejected" {
					msg, code = "用户拒绝了该操作，请勿重复尝试，可向用户说明或换一种方式", "confirmation_denied"
				}
				b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": msg}})
				result = rawJSON(b)
			}
		} else {
			if len(full) > 0 && json.Valid(full) {
				result = rawJSON(full)
			} else {
				result = rawJSON(bytes.TrimSpace(x.result))
			}
			if len(result) == 0 || !json.Valid(result) {
				result = json.RawMessage(`{}`)
			}
		}
		if rerr := s.ResumeAgentWaitingResult(ctx, "agent:"+x.taskID.String(), x.confID, result, isErr); rerr != nil {
			if s.d.Logger != nil {
				s.d.Logger.Warn("补偿回灌确认结果失败", "taskId", x.taskID.String(), "confirmationId", x.confID, "error", rerr)
			}
			continue
		}
		resumed++
	}
	return resumed
}

// agentShellExecCancels 记录正在执行的 bash 任务 → 取消函数：任务取消时联动取消沙箱命令（避免取消后 shell 继续产生副作用）。
// bounded: 按正在执行 bash 的任务一项，执行结束 unregisterAgentShellExec / 取消时 cancelAgentShellExec 删除。
var agentShellExecCancels sync.Map // uuid.UUID -> context.CancelFunc

func registerAgentShellExec(taskID uuid.UUID, cancel context.CancelFunc) {
	agentShellExecCancels.Store(taskID, cancel)
}

func unregisterAgentShellExec(taskID uuid.UUID, _ context.CancelFunc) {
	// 同一任务串行执行单条 bash；取消函数不可比较，直接删除（若已有新执行会重新注册）。
	agentShellExecCancels.Delete(taskID)
}

// cancelAgentShellExec 取消该任务正在执行的 bash（若有）；由取消任务路径调用。
func cancelAgentShellExec(taskID uuid.UUID) {
	if v, ok := agentShellExecCancels.LoadAndDelete(taskID); ok {
		if f, ok := v.(context.CancelFunc); ok {
			f()
		}
	}
}
