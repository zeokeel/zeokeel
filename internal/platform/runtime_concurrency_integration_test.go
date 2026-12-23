package platform

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// TestAutoRuntimeConcurrency：未设置时同时执行数 = 本机内存（GB）× 80% 取整，至少 1（ADR-524）。
func TestAutoRuntimeConcurrency(t *testing.T) {
	for _, c := range []struct{ memMB, want int }{{128 * 1024, 102}, {96 * 1024, 76}, {8192, 6}, {1024, 1}, {0, 1}} {
		if got := autoRuntimeConcurrency(RuntimeCapacity{MemoryMB: c.memMB}); got != c.want {
			t.Errorf("内存 %d MB：自动同时执行数 = %d，want %d", c.memMB, got, c.want)
		}
	}
}

func (e *testEnv) concurrencyCall(t *testing.T, p *contract.Principal, id string, args any) (map[string]any, error) {
	t.Helper()
	res, err := e.invokeSpec(t, e.svc.runtimeConcurrencySpecs(), p, id, args)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res.Value)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m, nil
}

// TestRuntimeConcurrencySetting：平台管理员可查看、手动设置、恢复自动；没有设置（含老版本升级上来）时按本机内存自动计算；
// worker 每轮按当前值领取任务（ADR-524）。
func TestRuntimeConcurrencySetting(t *testing.T) {
	e, _, admin, user := limitsEnv(t) // 本机容量固定为 8192 MB → 自动 6
	e.isolateSettings(t, SettingRuntimeConcurrency)
	ctx := context.Background()
	pa := principal(admin)

	out, err := e.concurrencyCall(t, pa, "platform.runtime.concurrency.get", map[string]any{})
	require.NoError(t, err)
	require.Equal(t, float64(6), out["effective"])
	require.Equal(t, float64(6), out["auto"])
	require.Nil(t, out["value"])
	require.Equal(t, float64(8192), out["memoryMB"])
	require.Equal(t, 6, e.svc.AgentWorkerConcurrency(ctx))

	out, err = e.concurrencyCall(t, pa, "platform.runtime.concurrency.set", map[string]any{"value": 40})
	require.NoError(t, err)
	require.Equal(t, float64(40), out["effective"])
	require.Equal(t, float64(40), out["value"])
	require.Equal(t, 40, e.svc.AgentWorkerConcurrency(ctx))

	for _, bad := range []any{0, -1, 100001} {
		_, err = e.concurrencyCall(t, pa, "platform.runtime.concurrency.set", map[string]any{"value": bad})
		require.Equal(t, contract.CodeValidationFailed, contract.AsError(err).Code, "value=%v", bad)
	}
	_, err = e.concurrencyCall(t, pa, "platform.runtime.concurrency.set", map[string]any{"value": 1.5})
	require.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code) // 参数模式：必须是整数

	out, err = e.concurrencyCall(t, pa, "platform.runtime.concurrency.set", map[string]any{"value": nil})
	require.NoError(t, err)
	require.Nil(t, out["value"])
	require.Equal(t, 6, e.svc.AgentWorkerConcurrency(ctx))

	_, err = e.concurrencyCall(t, principal(user), "platform.runtime.concurrency.get", map[string]any{})
	require.Equal(t, contract.CodeForbidden, contract.AsError(err).Code)
	_, err = e.concurrencyCall(t, principal(user), "platform.runtime.concurrency.set", map[string]any{"value": 10})
	require.Equal(t, contract.CodeForbidden, contract.AsError(err).Code)
}
