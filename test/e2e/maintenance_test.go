package e2e

// 平台维护类定时任务接入 cmd/zeokeel 后的端到端冒烟（第 11.6 节）：签名密钥轮换检查（第 9.3.5 节）、
// 回收站清理中的软删除记录物理删除（第 7.8 节）。定时任务经 system.task 任务执行，这里直接入队代替等待 cron。
// DSL 存储版本转换（zeokeel upgrade）由 cmd/zeokeel 的 TestUpgrade 覆盖。

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

const maintDSL = `apiVersion: paas.example.com/v1alpha1
kind: Application
metadata: {name: memo, title: 备忘}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: note, title: 便签}
spec:
  titleField: title
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 标题}
`

// runSystemTask 入队一个 system.task（与调度器入队的形式相同）。
func (e *env) runSystemTask(name string) {
	e.t.Helper()
	p, _ := json.Marshal(map[string]any{"name": name, "scheduled_at": time.Now()})
	e.sql(`INSERT INTO platform.job (id, queue, kind, payload, run_at, max_attempts, status, created_at)
VALUES (uuidv7(), 'maintenance', 'system.task', $1, now(), 3, 'queued', now())`, p)
}

// count 以超级用户执行计数查询。
func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.super)
	require.NoError(e.t, err)
	defer conn.Close(ctx)
	var n int
	require.NoError(e.t, conn.QueryRow(ctx, query, args...).Scan(&n), query)
	return n
}

func TestMaintenanceTasks(t *testing.T) {
	e := setup(t)
	admin := e.login("admin", adminPass)

	t.Run("签名密钥轮换检查", func(t *testing.T) {
		// 当前 active 密钥已满 90 天：检查任务生成新的 active 密钥，旧密钥转为 retiring（仍可校验）。
		e.sql(`UPDATE platform.signing_key SET created_at = now() - interval '91 days' WHERE status = 'active'`)
		e.runSystemTask("signing_key_rotation")
		e.eventually(30*time.Second, "签名密钥已轮换", func() bool {
			return e.count(`SELECT count(*) FROM platform.signing_key WHERE status = 'active' AND created_at > now() - interval '1 hour'`) == 1 &&
				e.count(`SELECT count(*) FROM platform.signing_key WHERE status = 'retiring'`) == 1
		})
	})

	t.Run("软删除记录到期物理删除", func(t *testing.T) {
		e.createApp(admin, "memo", "备忘", maintDSL)
		e.eventually(30*time.Second, "对象能力已注册", func() bool {
			code, _ := e.call(admin, "memo.note.query", map[string]any{})
			return code == 200
		})
		old := e.callOK(admin, "memo.note.create", map[string]any{"title": "过期"})
		fresh := e.callOK(admin, "memo.note.create", map[string]any{"title": "刚删"})
		for _, r := range []map[string]any{old, fresh} {
			e.callOK(admin, "memo.note.delete", map[string]any{"id": r["id"], "row_version": r["row_version"]})
		}
		// 一条软删除超过 retention.trashDays（默认 30 天），一条刚删除。
		e.sql(`UPDATE app_memo.note SET deleted_at = now() - interval '40 days' WHERE id = $1`, old["id"])
		e.runSystemTask("trash_cleanup")
		e.eventually(30*time.Second, "到期的软删除记录被物理删除", func() bool {
			return e.count(`SELECT count(*) FROM app_memo.note WHERE id = $1`, old["id"]) == 0
		})
		require.Equal(t, 1, e.count(`SELECT count(*) FROM app_memo.note WHERE id = $1`, fresh["id"]), "未到期的保留")
	})
}
