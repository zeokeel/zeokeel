package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
)

// platform.app.delete 经 AppLifecycle.EnqueueDelete 入队 app.delete（不再返回 unavailable）。
func TestAppLifecycle_EnqueueDelete(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	app := platform.AppRecord{ID: uuid.New(), Key: uniqueKey("lcdel")}
	var id uuid.UUID
	require.NoError(t, store.InTx(ctx, rt, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		id, err = appLifecycle{}.EnqueueDelete(ctx, tx, app, false, uuid.MustParse(store.SystemUserID))
		return err
	}))
	defer superExec(t, d, `DELETE FROM platform.job WHERE id = $1`, id)
	assert.Equal(t, appDeleteJobKind, superQuery[string](t, d, `SELECT kind FROM platform.job WHERE id = $1`, id))
}

// 第 6.19.2 节第 2 步：实例处理 app_status（deleting）后在 platform.instance.loaded 中写入 "<key>": -1。
func TestAckAppUnloaded(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	w := &wiring{instanceID: uuid.New(), pools: &store.Pools{Runtime: rt}}
	superExec(t, d, `INSERT INTO platform.instance (id, hostname, version, roles, started_at, last_seen, loaded) VALUES ($1, 'h', 'v', '{api}', now(), now(), '{"crm": 3}')`, w.instanceID)
	defer superExec(t, d, `DELETE FROM platform.instance WHERE id = $1`, w.instanceID)
	require.NoError(t, w.ackAppUnloaded(ctx, "ackapp"))
	assert.Equal(t, `{"crm": 3, "ackapp": -1, "ackapp@test": -1}`, superQuery[string](t, d, `SELECT loaded::text FROM platform.instance WHERE id = $1`, w.instanceID))
	// 只卸载测试环境（重置、删除测试环境）
	require.NoError(t, w.ackAppUnloaded(ctx, "crm@test"))
	assert.Equal(t, `{"crm": 3, "ackapp": -1, "crm@test": -1, "ackapp@test": -1}`, superQuery[string](t, d, `SELECT loaded::text FROM platform.instance WHERE id = $1`, w.instanceID))
}
