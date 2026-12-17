package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

func deleteJob(t *testing.T, key string, appID uuid.UUID, backup bool, seq int, created time.Time) *queue.Job {
	t.Helper()
	p, err := json.Marshal(map[string]any{"app": key, "appId": appID, "exportBackup": backup, "createdBy": store.SystemUserID, "seq": seq})
	require.NoError(t, err)
	return &queue.Job{ID: uuid.New(), Kind: appDeleteJobKind, Payload: p, CreatedAt: created}
}

// 第 6.19.2 节：app.delete 任务分阶段执行（停用 → 等待任务与实例确认 → 导出备份 → 撤销 → DROP → 删除附件 → 清理），
// 每步可重复执行。
func TestAppDeleteJob(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	key := uniqueKey("adel")
	n := newOpsApp(t, d, key, "deleting")
	appID := superQuery[uuid.UUID](t, d, `SELECT id FROM platform.app WHERE key = $1`, key)
	putLocalFile(t, d, n, key, []byte("attachment of adel"), "ready", true)
	queued, running := uuid.New(), uuid.New()
	superExec(t, d, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, created_at) VALUES
($1, 'default', 'x', $3, '{}', now(), 'queued', now()),
($2, 'default', 'x', $3, '{}', now(), 'running', now())`, queued, running, key)
	superExec(t, d, `INSERT INTO platform.data_key (id, purpose, ciphertext, kek_version, created_at) VALUES ($1, 'app_fields', '\x00', 1, now())`, "dek_app_"+key)
	inst := uuid.New()
	superExec(t, d, `INSERT INTO platform.instance (id, hostname, version, roles, started_at, last_seen) VALUES ($1, 'h', 'v', '{api}', now(), now())`, inst)
	defer superExec(t, d, `DELETE FROM platform.instance WHERE id = $1`, inst)

	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	mig, err := pgxpool.New(ctx, d.migratorDSN)
	require.NoError(t, err)
	defer mig.Close()
	ls, err := files.NewLocalStore(filepath.Join(d.dir, "files"))
	require.NoError(t, err)
	var aborted []string
	var exported []string
	del := &appDeleter{
		runtime: rt, migrator: mig, files: ls,
		export: func(_ context.Context, app, name string) ([]byte, error) {
			exported = append(exported, app+"/"+name)
			return []byte(`{"format":"zeokeel.app-bundle/v1"}`), nil
		},
		abort:   func(_ context.Context, app string) error { aborted = append(aborted, app); return nil },
		maxWait: time.Hour, poll: time.Second, settle: 0, now: time.Now,
	}
	created := time.Now()
	// 测试环境（v2，第 6.20 节）：删除应用时一并删除。
	ref := store.AppRef(key, contract.EnvTest)
	require.NoError(t, store.CreateAppRoles(ctx, mig, ref))
	require.NoError(t, store.CreateAppSchemas(ctx, mig, ref))
	require.NoError(t, store.GrantAppPrivileges(ctx, mig, ref))
	superExec(t, d, `UPDATE platform.app SET test_env_status = 'ready' WHERE key = $1`, key)

	// 第 1 步与第 2 步开始：中止迁移、取消 queued 任务，然后续推进等待。
	out, err := del.run(ctx, deleteJob(t, key, appID, true, 0, created))
	require.NoError(t, err)
	require.NotNil(t, out.Continue)
	assert.Equal(t, 1, out.Continue.NextSeq)
	assert.Equal(t, []string{key, ref}, aborted)
	assert.Equal(t, "deleting", superQuery[string](t, d, `SELECT test_env_status FROM platform.app WHERE key = $1`, key))
	assert.Equal(t, "cancelled", superQuery[string](t, d, `SELECT status FROM platform.job WHERE id = $1`, queued))

	// 有 running 任务：继续等待。
	out, err = del.run(ctx, deleteJob(t, key, appID, true, 1, created))
	require.NoError(t, err)
	require.NotNil(t, out.Continue)
	assert.Equal(t, 1, out.Continue.NextSeq)
	assert.Equal(t, "running", superQuery[string](t, d, `SELECT status FROM platform.job WHERE id = $1`, running))

	// 超过等待上限：取消 running 任务；存活实例尚未确认卸载，继续等待。
	del.maxWait = 0
	out, err = del.run(ctx, deleteJob(t, key, appID, true, 1, created))
	require.NoError(t, err)
	require.NotNil(t, out.Continue)
	assert.Equal(t, 1, out.Continue.NextSeq)
	assert.Equal(t, "cancelled", superQuery[string](t, d, `SELECT status FROM platform.job WHERE id = $1`, running))
	del.maxWait = time.Hour

	// 全部存活实例确认（loaded.<key> = -1）后等待 settle，进入第 3 步。
	superExec(t, d, `UPDATE platform.instance SET loaded = jsonb_set(loaded, ARRAY[$1::text], '-1')`, key)
	out, err = del.run(ctx, deleteJob(t, key, appID, true, 1, created))
	require.NoError(t, err)
	assert.Equal(t, 1, out.Continue.NextSeq, "测试环境尚未确认卸载")
	superExec(t, d, `UPDATE platform.instance SET loaded = jsonb_set(loaded, ARRAY[$1::text], '-1')`, ref)
	out, err = del.run(ctx, deleteJob(t, key, appID, true, 1, created))
	require.NoError(t, err)
	require.NotNil(t, out.Continue)
	assert.Equal(t, 2, out.Continue.NextSeq)

	// 第 3–8 步：导出备份放在任务结果中。
	out, err = del.run(ctx, deleteJob(t, key, appID, true, 2, created))
	require.NoError(t, err)
	assert.Nil(t, out.Continue)
	assert.Equal(t, []string{key + "/" + key}, exported)
	var res map[string]any
	require.NoError(t, json.Unmarshal(out.Result, &res))
	assert.Equal(t, key, res["app"])
	backup, _ := res["backup"].(map[string]any)
	assert.Equal(t, `{"format":"zeokeel.app-bundle/v1"}`, backup["content"])
	// 重复执行无害（schema 已删除，不再导出）。
	out, err = del.run(ctx, deleteJob(t, key, appID, true, 2, created))
	require.NoError(t, err)
	assert.Len(t, exported, 1)

	assert.Equal(t, 0, superQuery[int](t, d, `SELECT count(*)::int FROM pg_namespace WHERE nspname LIKE $1`, "app_"+key+"%"))
	assert.Equal(t, 0, superQuery[int](t, d, `SELECT count(*)::int FROM pg_roles WHERE rolname LIKE $1 OR rolname IN ($2, $3)`, "zeokeel_app_"+key+"_%", "zeokeel_bi_"+key, "zeokeel_sql_"+key))
	assert.Equal(t, 0, superQuery[int](t, d, `SELECT count(*)::int FROM platform.job WHERE app_key = $1`, key))
	assert.Equal(t, 0, superQuery[int](t, d, `SELECT count(*)::int FROM platform.data_key WHERE id = $1`, "dek_app_"+key))
	assert.Equal(t, "deleted", superQuery[string](t, d, `SELECT status FROM platform.app WHERE key = $1`, key))
	assert.Equal(t, "none", superQuery[string](t, d, `SELECT test_env_status FROM platform.app WHERE key = $1`, key))
	assert.True(t, superQuery[bool](t, d, `SELECT deleted_at IS NOT NULL FROM platform.app WHERE key = $1`, key))
	_, err = os.Stat(filepath.Join(d.dir, "files", "apps", key))
	assert.True(t, os.IsNotExist(err), "附件目录应已删除")
}

// 第 6.19.2 节：EnqueueDelete 入队 app.delete（unique_key = app.delete:<应用 ID>，app_key 为空：不被第 2 步取消、不被第 8 步删除）。
func TestEnqueueAppDelete(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	appID := uuid.New()
	var id uuid.UUID
	require.NoError(t, store.InTx(ctx, rt, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = enqueueAppDelete(ctx, tx, appID, "nokey", true, uuid.MustParse(store.SystemUserID))
		return err
	}))
	defer superExec(t, d, `DELETE FROM platform.job WHERE id = $1`, id)
	assert.Equal(t, "app.delete:"+appID.String(), superQuery[string](t, d, `SELECT unique_key FROM platform.job WHERE id = $1`, id))
	assert.True(t, superQuery[bool](t, d, `SELECT app_key IS NULL FROM platform.job WHERE id = $1`, id))
	var p map[string]any
	require.NoError(t, json.Unmarshal([]byte(superQuery[string](t, d, `SELECT payload::text FROM platform.job WHERE id = $1`, id)), &p))
	assert.Equal(t, "nokey", p["app"])
	assert.Equal(t, true, p["exportBackup"])
}
