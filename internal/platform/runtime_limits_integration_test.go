package platform

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// limitsEnv 准备运行时限额测试：fake 引擎、固定本机容量（4 核 / 8192 MB）、一名平台管理员与一名员工。
func limitsEnv(t *testing.T) (e *testEnv, eng *fakeRuntimeEngine, admin, user uuid.UUID) {
	t.Helper()
	e, eng = newRuntimeTestEnv(t, nil)
	e.svc.runtimeCapacity = func() RuntimeCapacity { return RuntimeCapacity{CPUMillis: 4000, MemoryMB: 8192} }
	e.isolateSettings(t, SettingRuntimeLimitsDefault)
	admin = e.seedUser(t, uniq("rt-lim-admin"))
	user = e.seedUser(t, uniq("rt-lim-user"))
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1)`, admin)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.role_binding WHERE subject_id = $1`, admin) })
	return e, eng, admin, user
}

func (e *testEnv) limitsCall(t *testing.T, p *contract.Principal, id string, args any) (map[string]any, error) {
	t.Helper()
	res, err := e.invokeSpec(t, e.svc.runtimeLimitSpecs(), p, id, args)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res.Value)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m, nil
}

// TestRuntimeLimitsEffectivePerExec（ADR-462）：每次执行前按「员工单独设置 ?? 全局默认 ?? 代码默认」计算限额，
// 已在运行的会话下一条命令即用新值，并回写 user_runtime 的 cpu/memory/disk 列。
func TestRuntimeLimitsEffectivePerExec(t *testing.T) {
	e, eng, admin, user := limitsEnv(t)
	ctx := context.Background()
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	run := func() (cpu, mem, disk int) {
		t.Helper()
		_, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"true"}})
		require.NoError(t, err)
		l := eng.execs[len(eng.execs)-1].Limits
		return l.CPUMillis, l.MemoryMB, l.DiskMB
	}
	cpu, mem, disk := run()
	assert.Equal(t, []int{1000, 1024, 2048}, []int{cpu, mem, disk}, "未设置时用代码默认")

	ap := principal(admin)
	_, err = e.limitsCall(t, ap, "platform.runtime.limits.default.set",
		map[string]any{"cpuMillis": 2000, "memoryMB": 2048, "workspaceMB": 4096, "sessionScratchMB": 3072})
	require.NoError(t, err)
	cpu, mem, disk = run()
	assert.Equal(t, []int{2000, 2048, 4096}, []int{cpu, mem, disk}, "全局默认下一条命令生效")
	assert.Equal(t, 4096, e.count(t, `SELECT disk_mb FROM platform.user_runtime WHERE id = $1`, rt.ID), "回写工作区上限")

	_, err = e.limitsCall(t, ap, "platform.runtime.limits.user.set", map[string]any{"userId": user.String(), "cpuMillis": 500})
	require.NoError(t, err)
	cpu, mem, disk = run()
	assert.Equal(t, []int{500, 2048, 4096}, []int{cpu, mem, disk}, "员工单独设置只覆盖给出的项")

	got, err := e.limitsCall(t, ap, "platform.runtime.limits.user.get", map[string]any{"userId": user.String()})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"cpuMillis": float64(500)}, got["override"])
	assert.Equal(t, map[string]any{"cpuMillis": float64(500), "memoryMB": float64(2048), "workspaceMB": float64(4096)}, got["effective"])

	_, err = e.limitsCall(t, ap, "platform.runtime.limits.user.set", map[string]any{"userId": user.String(), "cpuMillis": nil, "memoryMB": 4096})
	require.NoError(t, err)
	cpu, mem, _ = run()
	assert.Equal(t, []int{2000, 4096}, []int{cpu, mem}, "null 恢复沿用默认")

	_, err = e.limitsCall(t, ap, "platform.runtime.limits.user.clear", map[string]any{"userId": user.String()})
	require.NoError(t, err)
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM platform.user_runtime_limit WHERE user_id = $1`, user))
	cpu, mem, _ = run()
	assert.Equal(t, []int{2000, 2048}, []int{cpu, mem})

	// 三项都恢复默认时删除该行
	_, err = e.limitsCall(t, ap, "platform.runtime.limits.user.set", map[string]any{"userId": user.String(), "workspaceMB": 8192})
	require.NoError(t, err)
	_, err = e.limitsCall(t, ap, "platform.runtime.limits.user.set", map[string]any{"userId": user.String(), "workspaceMB": nil})
	require.NoError(t, err)
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM platform.user_runtime_limit WHERE user_id = $1`, user))

	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.limits.default.set' AND user_id = $1`, admin))
	assert.Equal(t, 4, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.limits.user.set' AND user_id = $1`, admin))
}

// TestRuntimeLimitsDefaultGetAndValidation：get 返回生效默认值与本机容量；set 超出范围或本机容量返回 validation_failed。
func TestRuntimeLimitsDefaultGetAndValidation(t *testing.T) {
	e, _, admin, user := limitsEnv(t)
	ap := principal(admin)
	got, err := e.limitsCall(t, ap, "platform.runtime.limits.default.get", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"cpuMillis": float64(1000), "memoryMB": float64(1024), "workspaceMB": float64(2048), "sessionScratchMB": float64(2048),
		"capacity": map[string]any{"cpuMillis": float64(4000), "memoryMB": float64(8192)}}, got)

	bad := []map[string]any{
		{"cpuMillis": 4001, "memoryMB": 1024, "workspaceMB": 2048, "sessionScratchMB": 2048},  // 超过本机 CPU
		{"cpuMillis": 1000, "memoryMB": 8193, "workspaceMB": 2048, "sessionScratchMB": 2048},  // 超过本机内存
		{"cpuMillis": 100, "memoryMB": 1024, "workspaceMB": 2048, "sessionScratchMB": 2048},   // 低于下限
		{"cpuMillis": 1000, "memoryMB": 1024, "workspaceMB": 100, "sessionScratchMB": 2048},   // 低于下限
		{"cpuMillis": 1000, "memoryMB": 1024, "workspaceMB": 2048, "sessionScratchMB": 70000}, // 超过上限
	}
	for _, in := range bad {
		_, err := e.limitsCall(t, ap, "platform.runtime.limits.default.set", in)
		require.Error(t, err, "%v", in)
		assert.Equal(t, contract.CodeValidationFailed, asErr(t, err).Code, "%v", in)
	}
	_, err = e.limitsCall(t, ap, "platform.runtime.limits.user.set", map[string]any{"userId": user.String(), "memoryMB": 9000})
	require.Error(t, err)
	assert.Equal(t, contract.CodeValidationFailed, asErr(t, err).Code)
	_, err = e.limitsCall(t, ap, "platform.runtime.limits.user.get", map[string]any{"userId": uuid.Must(uuid.NewV7()).String()})
	require.Error(t, err)
	assert.Equal(t, contract.CodeNotFound, asErr(t, err).Code)
}

// TestRuntimeLimitsAdminOnly：只有 platform_admin 能读写限额；普通员工与 org_admin 都不行；能力只在界面暴露。
func TestRuntimeLimitsAdminOnly(t *testing.T) {
	e, _, _, user := limitsEnv(t)
	orgAdmin := e.seedUser(t, uniq("rt-lim-oa"))
	dept := e.seedBillingDept(t, uniq("rt-lim-d"))
	e.billingAddUserDept(t, user, dept)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept)
	for _, sp := range e.svc.runtimeLimitSpecs() {
		assert.False(t, sp.Expose.MCP, "%s 仅界面", sp.ID)
		assert.True(t, sp.Expose.UI, "%s 仅界面", sp.ID)
	}
	for _, p := range []uuid.UUID{user, orgAdmin} {
		_, err := e.limitsCall(t, principal(p), "platform.runtime.limits.default.get", map[string]any{})
		require.Error(t, err)
		_, err = e.limitsCall(t, principal(p), "platform.runtime.limits.user.set", map[string]any{"userId": user.String(), "cpuMillis": 2000})
		require.Error(t, err)
		assert.Equal(t, contract.CodeForbidden, asErr(t, err).Code)
	}
}

// TestRuntimeMineLimits：员工在 platform.runtime.mine 看到本人生效的 CPU/内存/工作区上限；workspace.limitMB 即工作区上限。
func TestRuntimeMineLimits(t *testing.T) {
	e, _, admin, user := limitsEnv(t)
	_, err := e.limitsCall(t, principal(admin), "platform.runtime.limits.user.set", map[string]any{"userId": user.String(), "cpuMillis": 1500, "workspaceMB": 5120})
	require.NoError(t, err)
	res, err := e.invokeSpec(t, e.svc.runtimeSpecs(), principal(user), "platform.runtime.mine", map[string]any{})
	require.NoError(t, err)
	b, _ := json.Marshal(res.Value)
	var out struct {
		Limits    map[string]int `json:"limits"`
		Workspace struct {
			LimitMB int `json:"limitMB"`
		} `json:"workspace"`
	}
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, map[string]int{"cpuMillis": 1500, "memoryMB": 1024, "workspaceMB": 5120}, out.Limits)
	assert.Equal(t, 5120, out.Workspace.LimitMB)
}

// TestRuntimeLimitsScratchOnCreateAndReset：会话临时空间在创建与重置会话时按当前全局值传给引擎（ADR-462）。
func TestRuntimeLimitsScratchOnCreateAndReset(t *testing.T) {
	e, eng, admin, user := limitsEnv(t)
	ctx := context.Background()
	_, err := e.limitsCall(t, principal(admin), "platform.runtime.limits.default.set",
		map[string]any{"cpuMillis": 1000, "memoryMB": 1024, "workspaceMB": 2048, "sessionScratchMB": 3072})
	require.NoError(t, err)
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	require.NotEmpty(t, eng.prepares)
	assert.Equal(t, 3072, eng.prepares[len(eng.prepares)-1].Limits.ScratchMB, "创建时")

	_, err = e.limitsCall(t, principal(admin), "platform.runtime.limits.default.set",
		map[string]any{"cpuMillis": 1000, "memoryMB": 1024, "workspaceMB": 2048, "sessionScratchMB": 4096})
	require.NoError(t, err)
	_, err = e.svc.ResetRuntime(ctx, rt.ID, &admin)
	require.NoError(t, err)
	assert.Equal(t, 4096, eng.prepares[len(eng.prepares)-1].Limits.ScratchMB, "重置时")
}
