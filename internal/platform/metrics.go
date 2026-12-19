package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Agent / 计费 / 沙箱的可观测性（第 15.7、15.8 节，ADR-248）。
//
// 计数器与直方图在发生处打点（预扣拒绝、回合结束、命令结束、出网记录落库）；两个 gauge（任务数、运行时数）
// 由 cmd/zeokeel 定期调用 AgentMetricGauges 读平台库得到——各实例读到的是同一份数据，告警规则用 max 聚合。

// PlatformMetrics 是平台领域的 Prometheus 打点；cmd/zeokeel 以 obs.Metrics 适配注入，为空时不打点。
type PlatformMetrics interface {
	// BudgetRejected 记一次预算拒绝；reason ∈ user_daily / user_month / dept / org / price_missing / other。
	BudgetRejected(reason string)
	// AgentTurn 记一个 Agent 回合的耗时；outcome 为回合状态（done / failed）或 error（推进本身出错）。
	AgentTurn(outcome string, d time.Duration)
	// SandboxExec 记一次沙箱命令的耗时；outcome ∈ ok / nonzero / timeout / canceled / error。
	SandboxExec(outcome string, d time.Duration)
	// SandboxEgress 累加已落库的沙箱出网字节（out：沙箱 → 目标；in：目标 → 沙箱）。
	SandboxEgress(out, in int64)
}

type noopMetrics struct{}

func (noopMetrics) BudgetRejected(string)             {}
func (noopMetrics) AgentTurn(string, time.Duration)   {}
func (noopMetrics) SandboxExec(string, time.Duration) {}
func (noopMetrics) SandboxEgress(int64, int64)        {}

func (s *Service) metrics() PlatformMetrics {
	if s.d.Metrics == nil {
		return noopMetrics{}
	}
	return s.d.Metrics
}

// budgetRejectReasons 是 zeokeel_budget_rejections_total 的 reason 取值（第 15.7 节）；其它值归为 other，防止标签基数失控。
// bounded: 只读常量表，初始化后不再写入。
var budgetRejectReasons = map[string]bool{"user_daily": true, "user_month": true, "dept": true, "org": true}

// budgetRejectReason 判断预扣错误是否属于"预算拒绝"并给出原因标签。
func budgetRejectReason(err error) (string, bool) {
	var ce *contract.Error
	if err == nil || !errors.As(err, &ce) {
		return "", false
	}
	switch ce.Code {
	case contract.CodePriceMissing:
		return "price_missing", true
	case contract.CodeBudgetExceeded:
		if r, _ := ce.Details["reason"].(string); budgetRejectReasons[r] {
			return r, true
		}
		return "other", true
	}
	return "", false
}

// sandboxExecOutcome 把命令结果归为 zeokeel_sandbox_exec_duration_seconds 的 outcome 标签。
func sandboxExecOutcome(res *RuntimeExecResult, err error) string {
	switch {
	case err != nil || res == nil:
		return "error"
	case res.TimedOut:
		return "timeout"
	case res.Canceled:
		return "canceled"
	case res.ExitCode != 0:
		return "nonzero"
	}
	return "ok"
}

// agentTurnOutcome 把一次推进归为 zeokeel_agent_turn_duration_seconds 的 outcome；没有回合时不计。
func agentTurnOutcome(res *AgentAdvanceResult, err error) (string, bool) {
	if err != nil {
		return "error", true
	}
	if res == nil || res.Turn == nil {
		return "", false
	}
	return string(res.Turn.State), true
}

//go:embed metrics.sql
var metricsSQLText string

var metricsSQL = parseNamedSQL(metricsSQLText)

// AgentTaskGaugeStates 是 zeokeel_agent_tasks 的 state 取值（未结束的任务状态）；没有任务的状态报 0。
var AgentTaskGaugeStates = []string{"queued", "running", "waiting_user", "waiting_approval", "waiting_external", "blocked"}

// RuntimeGaugeStates 是 zeokeel_sandbox_runtimes_active 的 state 取值。
var RuntimeGaugeStates = []string{"creating", "running", "resetting", "failed"}

// 统计窗口：阻塞任务没有自动到期，只计近 24 小时进入阻塞的（否则历史阻塞会让告警常亮）；
// 失败的运行时行永久保留用于审计，只计近 15 分钟失败的。
const (
	agentBlockedWindow  = 24 * time.Hour
	runtimeFailedWindow = 15 * time.Minute
)

// AgentMetricGauges 读取 zeokeel_agent_tasks 与 zeokeel_sandbox_runtimes_active 的当前值（按状态计数；缺省状态为 0）。
func (s *Service) AgentMetricGauges(ctx context.Context) (tasks, runtimes map[string]int64, err error) {
	now := s.d.Now()
	tasks, runtimes = map[string]int64{}, map[string]int64{}
	for _, st := range AgentTaskGaugeStates {
		tasks[st] = 0
	}
	for _, st := range RuntimeGaugeStates {
		runtimes[st] = 0
	}
	err = store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		if err := scanStateCounts(ctx, tx, metricsSQL["agent_tasks"], tasks, now.Add(-agentBlockedWindow)); err != nil {
			return fmt.Errorf("统计 Agent 任务: %w", err)
		}
		if err := scanStateCounts(ctx, tx, metricsSQL["runtimes"], runtimes, now.Add(-runtimeFailedWindow)); err != nil {
			return fmt.Errorf("统计会话运行时: %w", err)
		}
		return nil
	})
	return tasks, runtimes, err
}

func scanStateCounts(ctx context.Context, tx pgx.Tx, sql string, out map[string]int64, since time.Time) error {
	rows, err := tx.Query(ctx, sql, since)
	if err != nil {
		return err
	}
	var st string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&st, &n}, func() error { out[st] = n; return nil })
	return err
}

// ---- 系统状态页的健康卡（platform.system.status 的 health 段）----

// AgentHealthCounts 是"助理"健康卡的计数。
type AgentHealthCounts struct {
	Running    int64 `json:"running"`    // 执行中 + 排队
	Waiting    int64 `json:"waiting"`    // 等员工回答或确认
	Blocked24h int64 `json:"blocked24h"` // 近 24 小时进入阻塞、尚未处理
	Failed24h  int64 `json:"failed24h"`  // 近 24 小时失败
	Done24h    int64 `json:"done24h"`    // 近 24 小时完成
}

// agentBlockedDegraded 与告警 ZeoKeelAgentTasksBlocked 的阈值一致。
const agentBlockedDegraded = 20

func assistantHealthStatus(configured bool, c AgentHealthCounts) string {
	switch {
	case !configured:
		return "off"
	case c.Blocked24h > agentBlockedDegraded:
		return "degraded"
	}
	return "ok"
}

func runtimeHealthStatus(enabled bool, failed15m int64) string {
	switch {
	case !enabled:
		return "off"
	case failed15m > 0:
		return "degraded"
	}
	return "ok"
}

func billingHealthStatus(r BillingReadiness) string {
	if len(r.Problems) > 0 {
		return "degraded"
	}
	return "ok"
}

// healthSchema 是 platform.system.status 输出中 health 段的 Schema。
const healthSchema = `"health":{"type":"object","properties":{` +
	`"assistant":{"type":"object","properties":{"status":{"type":"string"},"running":{"type":"integer"},"waiting":{"type":"integer"},` +
	`"blocked24h":{"type":"integer"},"failed24h":{"type":"integer"},"done24h":{"type":"integer"}},"required":["status"]},` +
	`"billing":{"type":"object","properties":{"status":{"type":"string"},"enforced":{"type":"boolean"},` +
	`"problems":{"type":"array","items":{"type":"string"}},"notes":{"type":"array","items":{"type":"string"}}},"required":["status","enforced"]},` +
	`"runtime":{"type":"object","properties":{"status":{"type":"string"},"enabled":{"type":"boolean"},"reason":{"type":"string"},` +
	`"active":{"type":"integer"},"failed15m":{"type":"integer"},"diskMode":{"type":"string"},"diskReason":{"type":"string"}},"required":["status","enabled"]},` +
	`"ops":{"type":"object","properties":{` +
	`"checks":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},` +
	`"status":{"type":"string","enum":["ok","info","warning","error"]},"message":{"type":"string"},"details":{"type":"array","items":{"type":"string"}}},"required":["id","name","status"]}},` +
	`"failedJobs":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"queue":{"type":"string"},"kind":{"type":"string"},` +
	`"finishedAt":` + dateTime + `,"lastError":{"type":"string"}},"required":["id","queue","kind"]}}},"required":["checks","failedJobs"]}}}`

// failedJobOut 是 health.ops 中一条最终失败的任务。
type failedJobOut struct {
	ID         uuid.UUID `json:"id"`
	Queue      string    `json:"queue"`
	Kind       string    `json:"kind"`
	FinishedAt time.Time `json:"finishedAt"`
	LastError  string    `json:"lastError,omitempty"`
}

// opsHealth 读取运维检查卡的失败任务部分（ADR-481）；doctor 检查在事务外由 systemHealth 补上（它们自己读库）。
func (s *Service) opsHealth(ctx context.Context, tx pgx.Tx, now time.Time) (map[string]any, error) {
	jobs := []failedJobOut{}
	rows, err := tx.Query(ctx, metricsSQL["failed_jobs_recent"], now.Add(-24*time.Hour))
	if err != nil {
		return nil, fmt.Errorf("读取失败任务: %w", err)
	}
	var j failedJobOut
	if _, err := pgx.ForEachRow(rows, []any{&j.ID, &j.Queue, &j.Kind, &j.FinishedAt, &j.LastError}, func() error {
		jobs = append(jobs, j)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("读取失败任务: %w", err)
	}
	return map[string]any{"failedJobs": jobs}, nil
}

// systemHealth 组装三张健康卡（只读；任一部分读取失败时整段返回错误，由调用方决定是否降级）。
func (s *Service) systemHealth(ctx context.Context, assistantConfigured bool) (map[string]any, error) {
	now := s.d.Now()
	var c AgentHealthCounts
	var active, failed15m int64
	var ops map[string]any
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, metricsSQL["agent_health"], now.Add(-agentBlockedWindow)).
			Scan(&c.Running, &c.Waiting, &c.Blocked24h, &c.Failed24h, &c.Done24h); err != nil {
			return fmt.Errorf("统计助理任务: %w", err)
		}
		if err := tx.QueryRow(ctx, metricsSQL["runtime_health"], now.Add(-runtimeFailedWindow)).Scan(&active, &failed15m); err != nil {
			return fmt.Errorf("统计会话运行时: %w", err)
		}
		var err error
		ops, err = s.opsHealth(ctx, tx, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	checks := []store.Check{}
	if s.d.OpsChecks != nil {
		checks = append(checks, s.d.OpsChecks(ctx)...)
	}
	ops["checks"] = checks
	br, err := s.BillingReadiness(ctx)
	if err != nil {
		return nil, err
	}
	rt := map[string]any{"enabled": false, "active": active, "failed15m": failed15m}
	if _, _, rerr := s.requireRuntimeAvailable(); rerr == nil {
		rt["enabled"] = true
	} else if ce := contract.AsError(rerr); ce != nil {
		rt["reason"] = ce.Message
	}
	rt["status"] = runtimeHealthStatus(rt["enabled"].(bool), failed15m)
	// 磁盘配额方式（ADR-270）：image=硬限制；measure=软限制（附原因）。软限制不改变卡片状态。
	if rt["enabled"].(bool) {
		if di, ok := s.runtimeEngine().(RuntimeDiskImages); ok {
			mode, reason := di.DiskMode()
			rt["diskMode"], rt["diskReason"] = mode, reason
		}
	}
	return map[string]any{
		"assistant": map[string]any{"status": assistantHealthStatus(assistantConfigured, c), "running": c.Running, "waiting": c.Waiting,
			"blocked24h": c.Blocked24h, "failed24h": c.Failed24h, "done24h": c.Done24h},
		"billing": map[string]any{"status": billingHealthStatus(br), "enforced": br.Enforced, "problems": br.Problems, "notes": br.Notes},
		"runtime": rt,
		"ops":     ops,
	}, nil
}
