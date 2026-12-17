package main

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/store"
)

// quota.bulk_max / quota.export_rows_per_day 修改后经 settings_changed 事件在各实例生效，无需重启（第 8.12 节、第 15.1.2 节）。
func TestSettingsChanged_Quotas(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	w := &wiring{pools: &store.Pools{Runtime: rt}, data: data.New(data.Deps{})}
	defBulk, defExport := w.data.Quotas()

	const upsert = `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`
	superExec(t, d, upsert, "quota.bulk_max", "5")
	defer superExec(t, d, `DELETE FROM platform.setting WHERE key IN ('quota.bulk_max', 'quota.export_rows_per_day')`)

	w.settingsChanged(ctx, "ratelimit.read_rps")
	b, _ := w.data.Quotas()
	assert.Equal(t, defBulk, b, "与额度无关的键不重新读取")

	w.settingsChanged(ctx, "quota.bulk_max")
	b, e := w.data.Quotas()
	assert.Equal(t, 5, b, "设置变更后立即生效")
	assert.Equal(t, defExport, e)

	superExec(t, d, upsert, "quota.export_rows_per_day", "42")
	superExec(t, d, `DELETE FROM platform.setting WHERE key = 'quota.bulk_max'`)
	w.settingsChanged(ctx, "") // 重连后全部重新读取
	b, e = w.data.Quotas()
	assert.Equal(t, defBulk, b, "设置删除后回到默认值")
	assert.Equal(t, 42, e)

	// 按角色覆盖的导出额度（quota.export_rows_per_day.roles，第 8.12 节）。
	defer superExec(t, d, `DELETE FROM platform.setting WHERE key = 'quota.export_rows_per_day.roles'`)
	superExec(t, d, upsert, "quota.export_rows_per_day.roles", `{"crm": {"sales": 900}}`)
	w.settingsChanged(ctx, "quota.export_rows_per_day.roles")
	assert.Equal(t, 900, w.data.ExportLimit("crm", []string{"sales"}))
	assert.Equal(t, 42, w.data.ExportLimit("crm", []string{"viewer"}))
	superExec(t, d, `DELETE FROM platform.setting WHERE key = 'quota.export_rows_per_day.roles'`)
	w.settingsChanged(ctx, "quota.export_rows_per_day.roles")
	assert.Equal(t, 42, w.data.ExportLimit("crm", []string{"sales"}), "删除覆盖设置后回到全局值")
}
