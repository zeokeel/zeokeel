package main

import (
	"context"
	"time"

	"github.com/zeokeel/zeokeel/internal/obs"
	"github.com/zeokeel/zeokeel/internal/schema"
)

// migrationLister 是 (*schema.Service).ListMigrations。
type migrationLister func(ctx context.Context, app string, limit int) ([]*schema.Migration, error)

// updateMigrationGauges 按各应用最近一次迁移的状态设置 zeokeel_migration_running / zeokeel_migration_paused（第 15.7 节）。
// schema 没有指标注入点，由 cmd 定期读取迁移行适配；paused 与 failed（等待人工处理）均视为暂停。读取失败的应用保持原值。
func updateMigrationGauges(ctx context.Context, m *obs.Metrics, apps []string, list migrationLister) {
	for _, app := range apps {
		ms, err := list(ctx, app, 1)
		if err != nil {
			continue
		}
		running, paused := 0.0, 0.0
		if len(ms) > 0 {
			switch ms[0].Status {
			case "running", "approved":
				running = 1
			case "paused", "failed":
				paused = 1
			}
		}
		m.MigrationRunning.WithLabelValues(app).Set(running)
		m.MigrationPaused.WithLabelValues(app).Set(paused)
	}
}

// agentGaugeSource 是 (*platform.Service).AgentMetricGauges。
type agentGaugeSource func(ctx context.Context) (tasks, runtimes map[string]int64, err error)

// updateAgentGauges 设置 zeokeel_agent_tasks 与 zeokeel_sandbox_runtimes_active（第 15.7 节，ADR-248）；读取失败保持原值。
func updateAgentGauges(ctx context.Context, m *obs.Metrics, src agentGaugeSource) {
	tasks, runtimes, err := src(ctx)
	if err != nil {
		return
	}
	for st, n := range tasks {
		m.AgentTasks.WithLabelValues(st).Set(float64(n))
	}
	for st, n := range runtimes {
		m.SandboxRuntimesActive.WithLabelValues(st).Set(float64(n))
	}
}

// platformMetrics 把 obs.Metrics 适配为 platform.PlatformMetrics（预算拒绝、回合、沙箱命令与出网打点）。
type platformMetrics struct{ m *obs.Metrics }

func (p platformMetrics) BudgetRejected(reason string) {
	p.m.BudgetRejections.WithLabelValues(reason).Inc()
}

func (p platformMetrics) AgentTurn(outcome string, d time.Duration) {
	if p.m == nil {
		return
	}
	p.m.AgentTurnDuration.WithLabelValues(outcome).Observe(d.Seconds())
}

func (p platformMetrics) SandboxExec(outcome string, d time.Duration) {
	if p.m == nil {
		return
	}
	p.m.SandboxExecDuration.WithLabelValues(outcome).Observe(d.Seconds())
}

func (p platformMetrics) SandboxEgress(out, in int64) {
	if p.m == nil {
		return
	}
	if out > 0 {
		p.m.SandboxEgressBytes.WithLabelValues("out").Add(float64(out))
	}
	if in > 0 {
		p.m.SandboxEgressBytes.WithLabelValues("in").Add(float64(in))
	}
}
