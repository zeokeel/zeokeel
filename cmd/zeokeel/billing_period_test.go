package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

type fakeBillingMaintainer struct {
	res   platform.BillingMaintenanceResult
	err   error
	calls int
}

func (f *fakeBillingMaintainer) MaintainBilling(context.Context) (platform.BillingMaintenanceResult, error) {
	f.calls++
	return f.res, f.err
}

func billingTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestBillingMaintenanceHook：计费维护钩子调用 MaintainBilling，失败时把错误返回给调度器（重试），nil 维护器安全跳过。
func TestBillingMaintenanceHook(t *testing.T) {
	require.NoError(t, billingMaintenanceHook(nil, nil)(context.Background()))

	f := &fakeBillingMaintainer{res: platform.BillingMaintenanceResult{
		Reclaim: platform.BillingReclaimResult{Reclaimed: 1, AmountMicros: 1_000_000},
		Period:  platform.BillingPeriodOpenResult{Period: "2027-01-01", OrgAccounts: 1, CarryOverMicros: 50_000_000, LedgerEntries: 1},
	}}
	require.NoError(t, billingMaintenanceHook(f, billingTestLogger())(context.Background()))
	assert.Equal(t, 1, f.calls)

	boom := errors.New("boom")
	f = &fakeBillingMaintainer{err: boom}
	err := billingMaintenanceHook(f, billingTestLogger())(context.Background())
	require.ErrorIs(t, err, boom)
	assert.Equal(t, 1, f.calls)
}

// TestRegisterBillingMaintenance：登记 billing_maintenance 系统任务（每 10 分钟，幂等）；platform 未初始化时跳过执行。
func TestRegisterBillingMaintenance(t *testing.T) {
	w := &wiring{wf: &workflow.Engine{}}
	w.registerBillingMaintenance()
	var task *workflow.SystemTask
	for _, st := range w.wf.SystemTasks() {
		if st.Name == taskBillingMaintenance {
			x := st
			task = &x
		}
	}
	require.NotNil(t, task, "应登记 %s 系统任务", taskBillingMaintenance)
	assert.Equal(t, cronBillingMaintenance, task.Cron)
	require.NotNil(t, task.Run)
	require.NoError(t, task.Run(context.Background()))
}
