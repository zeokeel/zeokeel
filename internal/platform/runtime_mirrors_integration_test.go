package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRuntimeExecMirrorEnv（ADR-418）：每次沙箱执行都注入软件源环境变量——未设置时为默认国内源；
// 管理员改为私有源后下一条命令立即生效；调用方显式给出的同名变量优先。
func TestRuntimeExecMirrorEnv(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-mirror"))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	t.Cleanup(func() {
		e.exec(t, `DELETE FROM platform.setting WHERE key IN ($1, $2)`, SettingRuntimeMirrorNPM, SettingRuntimeMirrorPyPI)
	})
	e.exec(t, `DELETE FROM platform.setting WHERE key IN ($1, $2)`, SettingRuntimeMirrorNPM, SettingRuntimeMirrorPyPI)

	run := func(env ...string) map[string]string {
		t.Helper()
		_, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"echo", "x"}, Env: env})
		require.NoError(t, err)
		return envMap(eng.execs[len(eng.execs)-1].Env)
	}

	env := run()
	assert.Equal(t, DefaultRuntimeNPMRegistry, env["NPM_CONFIG_REGISTRY"])
	assert.Equal(t, DefaultRuntimeNPMRegistry, env["COREPACK_NPM_REGISTRY"])
	assert.Equal(t, DefaultRuntimePyPIIndex, env["PIP_INDEX_URL"])
	assert.Equal(t, DefaultRuntimePyPIIndex, env["UV_DEFAULT_INDEX"])
	assert.Equal(t, DefaultRuntimePyPIIndex, env["UV_INDEX_URL"])

	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, to_jsonb($2::text), now()), ($3, to_jsonb($4::text), now())`,
		SettingRuntimeMirrorNPM, "https://nexus.corp.local/repository/npm/", SettingRuntimeMirrorPyPI, "https://nexus.corp.local/repository/pypi/simple/")
	got, err := e.svc.RuntimeMirrors(ctx)
	require.NoError(t, err)
	assert.Equal(t, RuntimeMirrors{NPMRegistry: "https://nexus.corp.local/repository/npm/", PyPIIndex: "https://nexus.corp.local/repository/pypi/simple/"}, got)
	env = run()
	assert.Equal(t, "https://nexus.corp.local/repository/npm/", env["NPM_CONFIG_REGISTRY"])
	assert.Equal(t, "https://nexus.corp.local/repository/pypi/simple/", env["UV_DEFAULT_INDEX"])

	env = run("PIP_INDEX_URL=https://my.own/simple/")
	assert.Equal(t, "https://my.own/simple/", env["PIP_INDEX_URL"], "调用方显式给出的同名变量优先")
	assert.Equal(t, "https://nexus.corp.local/repository/pypi/simple/", env["UV_INDEX_URL"])
}
