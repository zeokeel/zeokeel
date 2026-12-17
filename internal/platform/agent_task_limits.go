package platform

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 任务限额（第 20.3.7 节，ADR-307～310）：员工任务只按余额限制——默认不设模型调用次数、token 与写操作上限；
// 防失控靠行为保护（循环检测）与宽松的墙钟；到达任一上限时优雅收尾（agent_wrapup.go），上下文由 agent_context.go 管理。

// 管理员可调的任务上限设置（"AI 模型" 页 "单个任务的上限"，员工不可见）。
const (
	SettingAgentTaskMaxCost          = "agent.task.max_cost"           // 单个任务最高花费（金额，0 / 未设置 = 不限）
	SettingAgentTaskMaxActiveMinutes = "agent.task.max_active_minutes" // 单个任务最长连续运行分钟数（等待员工后重新计时）
	SettingAgentTaskLoopRepeat       = "agent.task.loop_repeat_limit"  // 同一工具相同参数连续重复多少次视为没有进展
	SettingAgentTaskErrorRepeat      = "agent.task.error_repeat_limit" // 同一错误连续多少次停止
	SettingAssistantContextWindow    = "assistant.context_window"      // 模型上下文窗口（token）

	defaultAgentTaskActiveMinutes = 120
	defaultAgentTaskLoopRepeat    = 20
	defaultAgentTaskErrorRepeat   = 5
	defaultAssistantContextWindow = 128000
)

// 收尾原因（budget_stop 事件的 kind；技术原因只给管理员看，员工看 agentBudgetStopMessage）。
const (
	agentStopModelCalls = "model_calls"
	agentStopTokens     = "tokens"
	agentStopWrites     = "writes"
	agentStopCost       = "cost"
	agentStopDeadline   = "deadline"
	agentStopLoop       = "loop"
	agentStopErrorLoop  = "error_loop"
	agentStopBalance    = "balance"

	// TaskEventBudgetStop 记录收尾的技术原因（kind / detail）；TaskEventBudgetExtended 记录员工点 "继续" 追加一份预算。
	TaskEventBudgetStop     = "budget_stop"
	TaskEventBudgetExtended = "budget_extended"

	// used 中的键：budgetGrants（已追加的份数）、budgetStop（工具分发中写操作上限到达的标记，下一回合收尾）。
	agentUsedBudgetGrantsKey = "budgetGrants"
	agentUsedBudgetStopKey   = "budgetStop"
)

//go:embed agent_task_limits.sql
var agentTaskLimitsSQLText string

var agentTaskLimitsSQL = parseNamedSQL(agentTaskLimitsSQLText)

func agentTaskLimitsQ(name string) string {
	return namedQ(agentTaskLimitsSQL, "agent_task_limits.sql", name)
}

// agentTaskLimits 是生效的任务上限设置。
type agentTaskLimits struct {
	MaxCostMicros int64 // 0 = 不限
	ActiveWindow  time.Duration
	LoopRepeat    int
	ErrorRepeat   int
	ContextWindow int64
}

func defaultAgentTaskLimits() agentTaskLimits {
	return agentTaskLimits{
		ActiveWindow: defaultAgentTaskActiveMinutes * time.Minute, LoopRepeat: defaultAgentTaskLoopRepeat,
		ErrorRepeat: defaultAgentTaskErrorRepeat, ContextWindow: defaultAssistantContextWindow,
	}
}

func loadAgentTaskLimitsTx(ctx context.Context, tx pgx.Tx) (agentTaskLimits, error) {
	l := defaultAgentTaskLimits()
	mins, err := routineIntSetting(ctx, tx, SettingAgentTaskMaxActiveMinutes, defaultAgentTaskActiveMinutes, 5, 1440)
	if err != nil {
		return l, err
	}
	l.ActiveWindow = time.Duration(mins) * time.Minute
	if l.LoopRepeat, err = routineIntSetting(ctx, tx, SettingAgentTaskLoopRepeat, defaultAgentTaskLoopRepeat, 3, 200); err != nil {
		return l, err
	}
	if l.ErrorRepeat, err = routineIntSetting(ctx, tx, SettingAgentTaskErrorRepeat, defaultAgentTaskErrorRepeat, 2, 50); err != nil {
		return l, err
	}
	win, err := routineIntSetting(ctx, tx, SettingAssistantContextWindow, defaultAssistantContextWindow, 8000, 2000000)
	if err != nil {
		return l, err
	}
	l.ContextWindow = int64(win)
	raw, err := store.GetSetting(ctx, tx, SettingAgentTaskMaxCost)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return l, fmt.Errorf("读取设置 %s: %w", SettingAgentTaskMaxCost, err)
	}
	if err == nil {
		var num json.Number
		if json.Unmarshal(raw, &num) == nil {
			if v, perr := parseBillingAmount(string(num)); perr == nil && v > 0 {
				l.MaxCostMicros = v
			}
		}
	}
	return l, nil
}

// agentTaskLimits 读取任务上限设置；读取失败时用默认值（不因设置读取故障中断任务）。
func (s *Service) agentTaskLimits(ctx context.Context) agentTaskLimits {
	var out agentTaskLimits
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = loadAgentTaskLimitsTx(ctx, tx)
		return err
	})
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "读取任务上限设置失败，按默认值执行", "err", err)
		}
		return defaultAgentTaskLimits()
	}
	return out
}

// validateAgentTaskLimitSetting 校验任务上限设置（settings.go 调用）。
func validateAgentTaskLimitSetting(key string, v any) (bool, string) {
	intIn := func(lo, hi float64) bool {
		f, ok := v.(float64)
		return ok && f >= lo && f <= hi && f == math.Trunc(f)
	}
	switch key {
	case SettingAgentTaskMaxActiveMinutes:
		if !intIn(5, 1440) {
			return true, "必须是 5–1440 的整数（分钟）"
		}
	case SettingAgentTaskLoopRepeat:
		if !intIn(3, 200) {
			return true, "必须是 3–200 的整数"
		}
	case SettingAgentTaskErrorRepeat:
		if !intIn(2, 50) {
			return true, "必须是 2–50 的整数"
		}
	case SettingAssistantContextWindow:
		if !intIn(8000, 2000000) {
			return true, "必须是 8000–2000000 的整数（token）"
		}
	case SettingAgentTaskMaxCost:
		f, ok := v.(float64)
		if !ok || f < 0 {
			return true, "必须是不小于 0 的金额（0 表示不限）"
		}
		if _, err := parseBillingAmount(formatAgentCostSetting(f)); err != nil {
			return true, "必须是不小于 0 的金额，且最多 6 位小数"
		}
	default:
		return false, ""
	}
	return true, ""
}

func formatAgentCostSetting(f float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", f), "0"), ".")
}

// ---- 预算口径 ----

// dropLegacyAgentBudget 把升级前个人助理 / 定时任务冻结的旧默认预算 {12, 120000, 10} 视为未设置（ADR-310）。
func dropLegacyAgentBudget(b agentBudgetSpec) agentBudgetSpec {
	if b.MaxModelCalls != nil && *b.MaxModelCalls == 12 && b.MaxTokens != nil && *b.MaxTokens == 120000 &&
		b.MaxWrites != nil && *b.MaxWrites == 10 {
		b.MaxModelCalls, b.MaxTokens, b.MaxWrites = nil, nil, nil
	}
	return b
}

// scaled 返回追加 grants 份后的显式上限（(grants+1) 倍；未设置保持未设置）。
func (b agentBudgetSpec) scaled(grants int) agentBudgetSpec {
	if grants <= 0 {
		return b
	}
	k := grants + 1
	out := b
	if b.MaxModelCalls != nil {
		v := *b.MaxModelCalls * k
		out.MaxModelCalls = &v
	}
	if b.MaxTokens != nil {
		v := *b.MaxTokens * int64(k)
		out.MaxTokens = &v
	}
	if b.MaxWrites != nil {
		v := *b.MaxWrites * k
		out.MaxWrites = &v
	}
	return out
}

// agentBudgetExhaustedKind 返回模型调用前已到达的上限（空串表示未到达）。costUsed / costCap 为微元（costCap=0 不限）。
func agentBudgetExhaustedKind(b agentBudgetSpec, u agentUsedCounters, now time.Time, costUsed, costCap int64, stop string) (string, string) {
	switch {
	case b.DeadlineAt != nil && !now.Before(*b.DeadlineAt):
		return agentStopDeadline, "已到截止时间 " + b.DeadlineAt.UTC().Format(time.RFC3339)
	case b.MaxModelCalls != nil && u.ModelCalls >= *b.MaxModelCalls:
		return agentStopModelCalls, fmt.Sprintf("模型调用 %d / 上限 %d", u.ModelCalls, *b.MaxModelCalls)
	case b.MaxTokens != nil && u.totalTokens() >= *b.MaxTokens:
		return agentStopTokens, fmt.Sprintf("新增 token %d / 上限 %d", u.totalTokens(), *b.MaxTokens)
	case stop == agentStopWrites:
		limit := 0
		if b.MaxWrites != nil {
			limit = *b.MaxWrites
		}
		return agentStopWrites, fmt.Sprintf("写操作 %d / 上限 %d", u.Writes, limit)
	case costCap > 0 && costUsed >= costCap:
		return agentStopCost, fmt.Sprintf("任务花费 %s / 上限 %s", formatBillingAmount(costUsed), formatBillingAmount(costCap))
	}
	return "", ""
}

// agentBudgetNear 报告本次调用是否已接近上限（ADR-308：只剩本次调用、token / 花费余量 < 15%、墙钟余量 < 10%）。
func agentBudgetNear(b agentBudgetSpec, u agentUsedCounters, now time.Time, window time.Duration, costUsed, costCap int64) bool {
	if b.MaxModelCalls != nil && u.ModelCalls+1 >= *b.MaxModelCalls {
		return true
	}
	if b.MaxTokens != nil && *b.MaxTokens > 0 && (*b.MaxTokens-u.totalTokens())*100 < *b.MaxTokens*15 {
		return true
	}
	if b.DeadlineAt != nil && window > 0 && b.DeadlineAt.Sub(now)*10 < window {
		return true
	}
	if costCap > 0 && (costCap-costUsed)*100 < costCap*15 {
		return true
	}
	return false
}

// agentBudgetStopMessage 是员工可见的业务说明（不出现 token、调用次数等术语）。
func agentBudgetStopMessage(kind string) string {
	switch kind {
	case agentStopLoop:
		return "助理多次重复同一个操作没有进展，已暂停。上面是目前的进展；可以换个说法告诉助理，或点“继续”再试一次。"
	case agentStopNoProgress:
		return "助理连续多轮都没有找到新的信息，已先停下来。上面是目前的情况；可以补充资料名称、所在位置等线索后再问，或点“继续”再试一次。"
	case agentStopErrorLoop:
		return "助理连续多次遇到同一个问题，已暂停。上面是目前的进展；可以换个说法告诉助理，或点“继续”再试一次。"
	case agentStopBalance:
		return "余额或预算不足，任务已暂停。请联系管理员调整预算后点“继续”。"
	case agentStopDeadline:
		return "这个任务运行时间较长，已达到单次任务的上限。上面是目前的进展，点“继续”可以接着完成。"
	}
	return "这个任务步骤较多，已达到单次任务的上限。上面是目前的进展，点“继续”可以接着完成；如需调整上限请联系管理员。"
}

// agentBudgetStopMessageNoSummary 是没能做收尾调用（余额 / 每日上限不足）时的说明。
func agentBudgetStopMessageNoSummary(kind string) string {
	if kind == agentStopBalance {
		return agentBudgetStopMessage(kind)
	}
	return "这个任务已达到单次任务的上限，暂时无法整理阶段性结论。点“继续”可以接着完成；如需调整上限请联系管理员。"
}

// ---- 循环检测（ADR-308） ----

func agentCanonicalJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(bytes.TrimSpace(raw))
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// agentDetectLoop 从消息末尾倒序检查 "没有进展"：连续的助理回合都调用同一工具 + 相同参数达到 loopLimit，
// 或连续的工具结果是同一个错误达到errLimit。纯文字的助理回复 / 员工文字消息会打断连续计数。
func agentDetectLoop(msgs []AgentMessage, loopLimit, errLimit int) (string, string) {
	if loopLimit > 0 {
		sig, n := "", 0
		for i := len(msgs) - 1; i >= 0; i-- {
			m := msgs[i]
			if m.Role != AgentRoleAssistant {
				continue
			}
			var parts []string
			for _, b := range m.Content {
				if b.Type == AgentBlockToolUse {
					parts = append(parts, b.Name+" "+agentCanonicalJSON(b.Input))
				}
			}
			if len(parts) == 0 {
				break
			}
			cur := strings.Join(parts, "\n")
			if n > 0 && cur != sig {
				break
			}
			sig = cur
			n++
		}
		if n >= loopLimit {
			name := sig
			if i := strings.IndexByte(name, ' '); i > 0 {
				name = name[:i]
			}
			return agentStopLoop, fmt.Sprintf("同一工具相同参数连续 %d 次：%s", n, name)
		}
	}
	if errLimit > 0 {
		errSig, n := "", 0
	scan:
		for i := len(msgs) - 1; i >= 0; i-- {
			m := msgs[i]
			if m.Role != AgentRoleUser {
				continue
			}
			hasResult := false
			for j := len(m.Content) - 1; j >= 0; j-- {
				b := m.Content[j]
				if b.Type != AgentBlockToolResult {
					continue
				}
				hasResult = true
				if !b.IsError || (n > 0 && b.Content != errSig) {
					break scan
				}
				errSig = b.Content
				n++
			}
			if !hasResult {
				break
			}
		}
		if n >= errLimit {
			return agentStopErrorLoop, fmt.Sprintf("同一错误连续 %d 次：%s", n, truncateAgentRunes(errSig, 200))
		}
	}
	return "", ""
}

// ---- used 中的预算份数与停止标记 ----

func agentUsedBudgetGrants(raw json.RawMessage) int {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	var n int
	_ = json.Unmarshal(m[agentUsedBudgetGrantsKey], &n)
	return n
}

func agentUsedBudgetStop(raw json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	var s string
	_ = json.Unmarshal(m[agentUsedBudgetStopKey], &s)
	return s
}

// mutateAgentUsedRawTx 在已开启的事务内锁定任务行并读改写 used 的原始键。
func (s *Service) mutateAgentUsedRawTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, fn func(map[string]json.RawMessage)) (json.RawMessage, error) {
	var raw []byte
	if err := tx.QueryRow(ctx, agentTaskLimitsQ("task_used_lock"), taskID).Scan(&raw); err != nil {
		return nil, fmt.Errorf("读取任务 used: %w", err)
	}
	m := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil {
			m = map[string]json.RawMessage{}
		}
	}
	fn(m)
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("编码任务 used: %w", err)
	}
	if _, err := tx.Exec(ctx, agentTaskLimitsQ("task_used_update"), taskID, string(b), s.d.Now()); err != nil {
		return nil, fmt.Errorf("更新任务 used: %w", err)
	}
	return b, nil
}

// markAgentBudgetStop 在工具分发中到达显式写操作上限时记下停止标记，下一回合做收尾调用。
func (s *Service) markAgentBudgetStop(ctx context.Context, taskID uuid.UUID, kind string) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := s.mutateAgentUsedRawTx(ctx, tx, taskID, func(m map[string]json.RawMessage) {
			b, _ := json.Marshal(kind)
			m[agentUsedBudgetStopKey] = b
		})
		return err
	})
}

// grantAgentBudgetTx 是员工对 blocked(budget_exhausted) 点 "继续"：追加一份预算、墙钟从现在重新计时、清除停止标记（ADR-308）。
func (s *Service) grantAgentBudgetTx(ctx context.Context, tx pgx.Tx, task *Task, now time.Time) error {
	if task == nil || task.State != TaskBlocked || task.Error == nil || task.Error.Reason != ReasonBudgetExhausted {
		return nil
	}
	limits, err := loadAgentTaskLimitsTx(ctx, tx)
	if err != nil {
		return err
	}
	grants := 0
	used, err := s.mutateAgentUsedRawTx(ctx, tx, task.ID, func(m map[string]json.RawMessage) {
		_ = json.Unmarshal(m[agentUsedBudgetGrantsKey], &grants)
		grants++
		g, _ := json.Marshal(grants)
		m[agentUsedBudgetGrantsKey] = g
		delete(m, agentUsedBudgetStopKey)
		d, _ := json.Marshal(now.Add(limits.ActiveWindow).UTC().Format(time.RFC3339))
		m["deadlineAt"] = d
	})
	if err != nil {
		return err
	}
	task.Used = used
	if _, err := s.appendTaskEventTx(ctx, tx, task.ID, TaskEventBudgetExtended, map[string]any{"grants": grants}, now); err != nil {
		return fmt.Errorf("写预算追加事件: %w", err)
	}
	return nil
}

// agentTaskCostMicros 返回任务已结算的模型费用合计（微元）。
func (s *Service) agentTaskCostMicros(ctx context.Context, taskID uuid.UUID) (int64, error) {
	var txt string
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, agentTaskLimitsQ("task_cost_sum"), taskID).Scan(&txt)
	})
	if err != nil {
		return 0, fmt.Errorf("统计任务花费: %w", err)
	}
	v, err := parseBillingAmount(txt)
	if err != nil {
		return 0, fmt.Errorf("解析任务花费: %w", err)
	}
	return v, nil
}
