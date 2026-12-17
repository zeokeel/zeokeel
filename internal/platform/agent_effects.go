package platform

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 未决副作用的人工处理（第 20.3.9 节、ADR-199）。
//
// bash 与能力调用都在执行前写入「有副作用、无结果」的调用记录；进程中断（崩溃/优雅停机/沙箱连接中断）后
// 运行时不自动重做，任务转 blocked(incomplete_effect)。员工在任务卡上看到待处理的操作（命令原文；若沙箱在中断前
// 已记录输出则一并给出），并选择：
//   - rerun（重新执行）：把「用户确认重新执行」作为该调用的结果写入上下文并继续，模型下一回合重新发起同一操作
//     （仍受预算、确认与审批约束）；
//   - skip（跳过）：把「用户选择跳过」（及已记录的输出）作为结果写入上下文并继续，模型不得重做；
// 同一回合中排在中断调用之后、从未执行的调用一律记为 not_executed。处理后按 acknowledgeEffects 语义写检查点并继续。

const (
	EffectActionRerun = "rerun"
	EffectActionSkip  = "skip"

	// TaskEventEffectPending 在任务因未决副作用转 blocked 时写入（负载：effects 列表，供卡片展示三种选择）。
	TaskEventEffectPending = "effect_pending"
	// TaskEventEffectResolved 在员工处理未决副作用后写入（负载：action、callIds）。
	TaskEventEffectResolved = "effect_resolved"
)

//go:embed agent_effects.sql
var agentEffectsSQLText string

var agentEffectsSQL = parseNamedSQL(agentEffectsSQLText)

// PendingEffectOutput 是沙箱在中断前已记录的命令输出（sandbox_exec_result）。
type PendingEffectOutput struct {
	ExitCode   *int      `json:"exitCode,omitempty"`
	StdoutTail string    `json:"stdoutTail,omitempty"`
	StderrHead string    `json:"stderrHead,omitempty"`
	TimedOut   bool      `json:"timedOut,omitempty"`
	EndedAt    time.Time `json:"endedAt"`
}

// PendingEffect 是一条「有副作用但结果未记录」的调用。
type PendingEffect struct {
	TurnSeq      int                  `json:"turnSeq"`
	CallID       string               `json:"callId"`
	Kind         string               `json:"kind"` // command（沙箱命令）| operation（业务操作）
	Command      string               `json:"command,omitempty"`
	CapabilityID string               `json:"capabilityId,omitempty"`
	StartedAt    time.Time            `json:"startedAt"`
	Output       *PendingEffectOutput `json:"output,omitempty"`
}

// PendingTaskEffects 列出任务全部回合中未决的副作用调用（含沙箱已记录的输出）。
func (s *Service) PendingTaskEffects(ctx context.Context, taskID uuid.UUID) ([]PendingEffect, error) {
	var out []PendingEffect
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		turns, err := s.listTurnsTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		out, err = s.pendingEffectsTx(ctx, tx, taskID, turns)
		return err
	})
	return out, err
}

func (s *Service) pendingEffectsTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, turns []TurnRecord) ([]PendingEffect, error) {
	out := []PendingEffect{}
	for _, t := range turns {
		inputs := agentTurnToolInputs(t.Response)
		for _, c := range t.ToolCalls {
			if !c.SideEffect || c.HasResult() {
				continue
			}
			pe := PendingEffect{TurnSeq: t.Seq, CallID: c.ID, Kind: "operation", CapabilityID: c.CapabilityID, StartedAt: t.StartedAt}
			if c.CapabilityID == AgentToolBash {
				pe.Kind, pe.CapabilityID = "command", ""
				var in struct {
					Command string `json:"command"`
				}
				_ = json.Unmarshal(inputs[c.ID].Input, &in)
				pe.Command = strings.TrimSpace(in.Command)
				if pe.Command != "" {
					o, err := s.lookupExecOutputTx(ctx, tx, taskID, pe.Command, t.StartedAt)
					if err != nil {
						return nil, err
					}
					pe.Output = o
				}
			}
			out = append(out, pe)
		}
	}
	return out, nil
}

func (s *Service) lookupExecOutputTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, command string, since time.Time) (*PendingEffectOutput, error) {
	var o PendingEffectOutput
	var stdout, stderr *string
	var ended *time.Time
	err := tx.QueryRow(ctx, agentEffectsSQL["exec_output"], taskID, command, since).Scan(&o.ExitCode, &stdout, &stderr, &o.TimedOut, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取沙箱执行输出: %w", err)
	}
	if stdout != nil {
		o.StdoutTail = *stdout
	}
	if stderr != nil {
		o.StderrHead = *stderr
	}
	if ended != nil {
		o.EndedAt = *ended
	}
	return &o, nil
}

// agentTurnToolInputs 解析回合响应中的 tool_use（按调用 ID 索引）。
func agentTurnToolInputs(raw json.RawMessage) map[string]AgentContentBlock {
	out := map[string]AgentContentBlock{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out
	}
	var resp AgentModelResponse
	if json.Unmarshal(raw, &resp) != nil {
		return out
	}
	for _, b := range resp.Content {
		if b.Type == AgentBlockToolUse {
			out[b.ID] = b
		}
	}
	return out
}

// ResolveTaskEffects 按员工的选择处理 blocked 任务的未决副作用并继续（rerun / skip）。
func (s *Service) ResolveTaskEffects(ctx context.Context, taskID uuid.UUID, action string, actor *uuid.UUID) (*ResumeResult, error) {
	var out *ResumeResult
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		out, err = s.resolveTaskEffectsTx(ctx, tx, task, action, actor)
		return err
	})
	return out, err
}

func (s *Service) resolveTaskEffectsTx(ctx context.Context, tx pgx.Tx, task *Task, action string, actor *uuid.UUID) (*ResumeResult, error) {
	if action != EffectActionRerun && action != EffectActionSkip {
		return nil, validationf("action", reasonInvalid, "action 只能是 rerun 或 skip")
	}
	if task.State != TaskBlocked {
		return nil, contract.Errorf(contract.CodeConflict, "只有已暂停（blocked）的任务可以处理未完成的操作，当前为 %s", task.State)
	}
	turns, err := s.listTurnsTx(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	pending, err := s.pendingEffectsTx(ctx, tx, task.ID, turns)
	if err != nil {
		return nil, err
	}
	if len(pending) == 0 {
		return nil, contract.Errorf(contract.CodeConflict, "该任务没有需要处理的未完成操作")
	}
	byCall := map[string]PendingEffect{}
	for _, p := range pending {
		byCall[fmt.Sprintf("%d/%s", p.TurnSeq, p.CallID)] = p
	}
	callIDs := []string{}
	now := s.d.Now()
	for _, t := range turns {
		if !t.HasUnresolvedSideEffect() {
			continue
		}
		calls := slices.Clone(t.ToolCalls)
		recorded := map[string]bool{}
		for i := range calls {
			recorded[calls[i].ID] = true
			if !calls[i].SideEffect || calls[i].HasResult() {
				continue
			}
			calls[i].Result = agentEffectResolution(action, byCall[fmt.Sprintf("%d/%s", t.Seq, calls[i].ID)])
			callIDs = append(callIDs, calls[i].ID)
		}
		// 同一回合中从未执行（未记录）的调用：补「未执行」结果，保证 tool_use 与 tool_result 成对。
		var resp AgentModelResponse
		if json.Unmarshal(t.Response, &resp) == nil {
			for _, b := range resp.Content {
				if b.Type != AgentBlockToolUse || recorded[b.ID] {
					continue
				}
				raw, _ := json.Marshal(map[string]any{"status": "not_executed", "message": "前一个操作中断，此操作没有执行；如仍需要请重新发起"})
				calls = append(calls, TurnToolCall{ID: b.ID, CapabilityID: b.Name, Result: raw})
			}
		}
		callsArg, err := encodeToolCalls(calls)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, agentEffectsSQL["update_tool_calls"], task.ID, t.Seq, callsArg); err != nil {
			return nil, fmt.Errorf("写入处理结果: %w", err)
		}
	}
	if _, err := s.appendTaskEventTx(ctx, tx, task.ID, TaskEventEffectResolved, map[string]any{"action": action, "callIds": callIDs}, now); err != nil {
		return nil, err
	}
	fresh, err := s.loadTaskTx(ctx, tx, task.ID, true)
	if err != nil {
		return nil, err
	}
	return s.resumeTaskTx(ctx, tx, fresh, actor, true)
}

func agentEffectResolution(action string, p PendingEffect) json.RawMessage {
	m := map[string]any{}
	switch action {
	case EffectActionRerun:
		m["status"] = "rerun_requested"
		m["message"] = "上次执行被中断，结果未知；用户确认重新执行，请重新发起同一操作"
	default:
		m["status"] = "skipped_by_user"
		m["message"] = "上次执行被中断，用户选择跳过；不要重新执行该操作"
		if p.Output != nil {
			m["message"] = "执行过程中任务被中断，以下是中断前记录的输出；用户选择不再重新执行"
			m["output"] = p.Output
		}
	}
	b, _ := json.Marshal(m)
	return b
}

// emitPendingEffects 在任务因未决副作用转 blocked 后写 effect_pending 事件（尽力而为）。
func (s *Service) emitPendingEffects(ctx context.Context, taskID uuid.UUID) {
	pend, err := s.PendingTaskEffects(context.WithoutCancel(ctx), taskID)
	if err != nil || len(pend) == 0 {
		return
	}
	s.agentEmitEvent(ctx, taskID, TaskEventEffectPending, map[string]any{"effects": pend, "actions": []string{EffectActionRerun, EffectActionSkip}})
}
