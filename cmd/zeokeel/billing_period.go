package main

// 本文件装配计费维护系统任务（第 20.5.3、20.5.4、20.5.6 节）：周期开启当前账期并执行 carry_over 结转、
// 回收超时未结算的预扣。
//
// 接线步骤（lead 在 wire_workflow.go 的 openWorkflow 中、w.wf 创建并登记完内置任务之后加一行）：
//
//	w.registerBillingMaintenance() // 计费维护：月初账期/结转 + 超时预扣回收（billing_period.go）
//
// 任务名 billing_maintenance，cron 为 */10 * * * *（按 server.timezone 解释；每 10 分钟一次、幂等）：
// 既保证 UTC 月初（账期边界按 UTC 计算，与 server.timezone 可能不同）后尽快开启新账期，
// 也保证超时预扣的回收时延不超过约 10 分钟。处理器直接调用 platform.Service.MaintainBilling
// （先回收过期预扣、再开启账期并结转），不额外入队 platform.job，避免再登记 worker 处理器。

import (
	"context"
	"log/slog"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

const (
	// taskBillingMaintenance 是计费维护系统任务名（第 11.6 节内置定时任务表）。
	taskBillingMaintenance = "billing_maintenance"
	// cronBillingMaintenance 是计费维护任务的 cron（每 10 分钟；幂等）。
	cronBillingMaintenance = "*/10 * * * *"
)

// billingMaintainer 由 *platform.Service 实现（MaintainBilling）。
type billingMaintainer interface {
	MaintainBilling(ctx context.Context) (platform.BillingMaintenanceResult, error)
}

// billingMaintenanceHook 把一次计费维护包装成系统任务函数：
//   - 维护器为空时跳过（未启用平台服务）；
//   - 失败时记录错误并返回，由调度器按系统任务机制重试/记录 last_error；
//   - 成功时只在有回收或账期变更时记 info，避免每 10 分钟刷日志。
func billingMaintenanceHook(m billingMaintainer, log *slog.Logger) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if m == nil {
			return nil
		}
		res, err := m.MaintainBilling(ctx)
		if err != nil {
			if log != nil {
				log.ErrorContext(ctx, "计费维护任务失败", "err", err)
			}
			return err
		}
		if log != nil && (res.Reclaim.Reclaimed > 0 || res.Period.LedgerEntries > 0 || res.Period.DepartmentAccounts > 0 || res.Period.UserAccounts > 0) {
			log.InfoContext(ctx, "计费维护完成",
				"reclaimed", res.Reclaim.Reclaimed, "reclaimedAmountMicros", res.Reclaim.AmountMicros,
				"period", res.Period.Period, "orgAccounts", res.Period.OrgAccounts,
				"carryOverMicros", res.Period.CarryOverMicros, "ledgerEntries", res.Period.LedgerEntries,
				"departmentAccounts", res.Period.DepartmentAccounts, "userAccounts", res.Period.UserAccounts)
		}
		return nil
	}
}

// maintainBilling 是 billing_maintenance 系统任务的 Run 函数。
func (w *wiring) maintainBilling(ctx context.Context) error {
	if w.platform == nil {
		return nil
	}
	return billingMaintenanceHook(w.platform, w.log())(ctx)
}

// registerBillingMaintenance 登记计费维护系统任务；在 openWorkflow 创建 w.wf 之后调用。
func (w *wiring) registerBillingMaintenance() {
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskBillingMaintenance, Cron: cronBillingMaintenance, Run: w.maintainBilling})
}
