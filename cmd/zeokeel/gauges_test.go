package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/obs"
	"github.com/zeokeel/zeokeel/internal/schema"
)

func TestUpdateMigrationGauges(t *testing.T) {
	reg := obs.NewRegistry()
	m, err := obs.NewMetrics(reg)
	require.NoError(t, err)
	status := map[string]string{"a": "running", "b": "paused", "c": "failed", "d": "completed"}
	list := func(_ context.Context, app string, _ int) ([]*schema.Migration, error) {
		if app == "e" {
			return nil, errors.New("不可用")
		}
		if s, ok := status[app]; ok {
			return []*schema.Migration{{Status: s}}, nil
		}
		return nil, nil
	}
	updateMigrationGauges(context.Background(), m, []string{"a", "b", "c", "d", "e", "f"}, list)
	val := func(name, app string) float64 {
		v, _ := reg.Value(name, app)
		return v
	}
	assert.Equal(t, 1.0, val("zeokeel_migration_running", "a"))
	assert.Equal(t, 0.0, val("zeokeel_migration_paused", "a"))
	assert.Equal(t, 1.0, val("zeokeel_migration_paused", "b"))
	assert.Equal(t, 1.0, val("zeokeel_migration_paused", "c"), "失败等待人工处理也算暂停")
	assert.Equal(t, 0.0, val("zeokeel_migration_running", "d"))
	assert.Equal(t, 0.0, val("zeokeel_migration_paused", "f"))
}

func TestUpdateAgentGauges(t *testing.T) {
	reg := obs.NewRegistry()
	m, err := obs.NewMetrics(reg)
	require.NoError(t, err)
	src := func(context.Context) (map[string]int64, map[string]int64, error) {
		return map[string]int64{"blocked": 3, "running": 1}, map[string]int64{"failed": 2}, nil
	}
	updateAgentGauges(context.Background(), m, src)
	v, _ := reg.Value("zeokeel_agent_tasks", "blocked")
	assert.Equal(t, 3.0, v)
	v, _ = reg.Value("zeokeel_sandbox_runtimes_active", "failed")
	assert.Equal(t, 2.0, v)
	// 读取失败保持原值
	updateAgentGauges(context.Background(), m, func(context.Context) (map[string]int64, map[string]int64, error) {
		return nil, nil, errors.New("不可用")
	})
	v, _ = reg.Value("zeokeel_agent_tasks", "blocked")
	assert.Equal(t, 3.0, v)
}

func TestPlatformMetricsAdapter(t *testing.T) {
	reg := obs.NewRegistry()
	m, err := obs.NewMetrics(reg)
	require.NoError(t, err)
	a := platformMetrics{m}
	a.BudgetRejected("org")
	a.BudgetRejected("org")
	a.SandboxEgress(100, 40)
	a.AgentTurn("done", 2*time.Second)
	a.SandboxExec("ok", time.Second)
	v, _ := reg.Value("zeokeel_budget_rejections_total", "org")
	assert.Equal(t, 2.0, v)
	v, _ = reg.Value("zeokeel_sandbox_egress_bytes_total", "out")
	assert.Equal(t, 100.0, v)
	v, _ = reg.Value("zeokeel_sandbox_egress_bytes_total", "in")
	assert.Equal(t, 40.0, v)
}
