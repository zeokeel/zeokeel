package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 应用删除任务 app.delete（第 6.19.2 节）。platform.app.delete 已在同一事务中把状态置为 deleting 并发送 app_status。
//
// 任务以续推进分阶段执行（payload.seq）：
//   - 0：第 1 步（再次发送 deleting、中止未结束的迁移、停用 BI / SQL 登录角色）；第 2 步开始（取消该应用 queued 的任务）；
//   - 1：第 2 步等待：running 任务结束（自任务创建起最多 maxWait，超时后取消）、全部存活实例确认卸载（loaded.<key> = -1），
//     然后再等待 settle（大于请求超时上限）；
//   - 2：第 3–8 步（可选导出备份 → 撤销成员关系 → DROP schema → DROP 角色 → 删除附件 → 清理并置为 deleted），每步可重复执行。
//
// 任务行的 app_key 为空：第 2 步取消、第 8 步删除 app_key = <key> 的任务时不会波及自身。
// 导出备份放在本任务的结果中（{app, backup: {format, bytes, content}}）：应用的附件在第 7 步删除，不能存为应用文件。

const (
	appDeleteJobKind  = "app.delete"
	appDeleteJobQueue = "maintenance"
)

type appDeletePayload struct {
	App          string    `json:"app"`
	AppID        uuid.UUID `json:"appId"`
	ExportBackup bool      `json:"exportBackup"`
	CreatedBy    uuid.UUID `json:"createdBy"`
	Seq          int       `json:"seq"`
}

// enqueueAppDelete 在 platform.app.delete 的事务（zeokeel_platform_rw）中入队 app.delete。
func enqueueAppDelete(ctx context.Context, tx pgx.Tx, appID uuid.UUID, key string, exportBackup bool, createdBy uuid.UUID) (uuid.UUID, error) {
	p, err := json.Marshal(appDeletePayload{App: key, AppID: appID, ExportBackup: exportBackup, CreatedBy: createdBy})
	if err != nil {
		return uuid.Nil, err
	}
	id, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: appDeleteJobQueue, Kind: appDeleteJobKind, Payload: p,
		UniqueKey: appDeleteJobKind + ":" + appID.String(), CreatedBy: createdBy})
	if err != nil {
		return uuid.Nil, fmt.Errorf("入队应用删除任务: %w", err)
	}
	return id, nil
}

// migratorDB 是迁移器连接池（*pgxpool.Pool）：既能开事务，也能直接执行语句。
type migratorDB interface {
	store.Beginner
	store.DBTX
}

// appDeleter 执行 app.delete 任务。
type appDeleter struct {
	runtime  store.Beginner // zeokeel_platform_rw
	migrator migratorDB     // zeokeel_migrator
	files    files.Store    // 为空时跳过第 7 步
	// export 生成导出包（exportBackup）；为空时请求导出的删除任务失败。
	export func(ctx context.Context, app, name string) ([]byte, error)
	// abort 中止应用未结束的迁移（第 1 步）；可为空。
	abort func(ctx context.Context, app string) error
	// maxWait 是等待 running 任务与实例确认的上限（10 分钟）；poll 是续推进间隔；settle 是确认后再等待的时间（60 秒）。
	maxWait, poll, settle time.Duration
	now                   func() time.Time
}

func newAppDeleter(runtime store.Beginner, migrator migratorDB, st files.Store) *appDeleter {
	return &appDeleter{runtime: runtime, migrator: migrator, files: st,
		maxWait: 10 * time.Minute, poll: 5 * time.Second, settle: 60 * time.Second, now: time.Now}
}

func (a *appDeleter) handler() queue.Handler {
	return queue.Handler{Run: a.run}
}

func (a *appDeleter) cont(seq int, after time.Duration, j *queue.Job, p appDeletePayload) queue.Outcome {
	return queue.Outcome{Continue: &queue.Continuation{RunAt: a.now().Add(after), NextSeq: seq, UniqueKey: appDeleteJobKind + ":" + p.AppID.String()}}
}

func (a *appDeleter) run(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p appDeletePayload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return queue.Outcome{}, queue.Permanent(fmt.Errorf("解码 %s 任务参数: %w", appDeleteJobKind, err))
	}
	if err := store.ValidateAppKey(p.App); err != nil {
		return queue.Outcome{}, queue.Permanent(err)
	}
	switch p.Seq {
	case 0:
		if err := a.stop(ctx, p.App); err != nil {
			return queue.Outcome{}, err
		}
		return a.cont(1, 0, j, p), nil
	case 1:
		done, err := a.drained(ctx, p.App, a.now().Sub(j.CreatedAt) >= a.maxWait)
		if err != nil {
			return queue.Outcome{}, err
		}
		if !done {
			return a.cont(1, a.poll, j, p), nil
		}
		return a.cont(2, a.settle, j, p), nil
	default:
		return a.remove(ctx, p)
	}
}

func (a *appDeleter) platformTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, a.runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, fn)
}

// stop：第 1 步与第 2 步开始。
func (a *appDeleter) stop(ctx context.Context, app string) error {
	err := a.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'cancelled', finished_at = now(), locked_by = NULL, locked_until = NULL
WHERE app_key = $1 AND status = 'queued'`, app); err != nil {
			return fmt.Errorf("取消应用任务: %w", err)
		}
		// 测试环境（v2）一并删除：test_env_status = deleting（第 6.20.2 节）
		if _, err := tx.Exec(ctx, `UPDATE platform.app SET test_env_status = 'deleting' WHERE key = $1 AND test_env_status <> 'none'`, app); err != nil {
			return fmt.Errorf("更新测试环境状态: %w", err)
		}
		return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAppStatus, App: app, Status: "deleting"})
	})
	if err != nil {
		return err
	}
	if a.abort != nil {
		for _, r := range []string{app, store.AppRef(app, contract.EnvTest)} {
			if err := a.abort(ctx, r); err != nil {
				return fmt.Errorf("中止未结束的迁移: %w", err)
			}
		}
	}
	return store.DisableBILogin(ctx, a.migrator, app)
}

// drained：第 2 步。force（已等待 maxWait）时取消仍在运行的任务；实例确认没有上限（存活实例由 30 秒兜底轮询发现状态变化）。
func (a *appDeleter) drained(ctx context.Context, app string, force bool) (bool, error) {
	done := false
	err := a.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if force {
			if _, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'cancelled', finished_at = now(), locked_by = NULL, locked_until = NULL
WHERE app_key = $1 AND status IN ('queued', 'running')`, app); err != nil {
				return fmt.Errorf("取消应用任务: %w", err)
			}
		}
		var running, pending int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.job WHERE app_key = $1 AND status IN ('queued', 'running')`, app).Scan(&running); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.instance
WHERE last_seen > now() - interval '30 seconds' AND (coalesce((loaded ->> $1)::bigint, 0) <> -1 OR coalesce((loaded ->> $2)::bigint, 0) <> -1)`,
			app, store.AppRef(app, contract.EnvTest)).Scan(&pending); err != nil {
			return err
		}
		done = running == 0 && pending == 0
		return nil
	})
	return done, err
}

// remove：第 3–8 步。
func (a *appDeleter) remove(ctx context.Context, p appDeletePayload) (queue.Outcome, error) {
	app := p.App
	n, err := store.AppNamesFor(app)
	if err != nil {
		return queue.Outcome{}, queue.Permanent(err)
	}
	result := map[string]any{"app": app}
	// 3. 导出备份（sys schema 已删除时说明上一轮已完成导出之后的步骤，不再导出）。
	if p.ExportBackup {
		var exists bool
		if err := a.migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, n.SysSchema).Scan(&exists); err != nil {
			return queue.Outcome{}, err
		}
		if exists {
			if a.export == nil {
				return queue.Outcome{}, fmt.Errorf("导出备份不可用")
			}
			var name string
			if err := a.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT name FROM platform.app WHERE key = $1`, app).Scan(&name)
			}); err != nil {
				return queue.Outcome{}, fmt.Errorf("读取应用: %w", err)
			}
			raw, err := a.export(ctx, app, name)
			if err != nil {
				return queue.Outcome{}, fmt.Errorf("导出备份: %w", err)
			}
			if len(raw) > maxInlineExportBytes {
				return queue.Outcome{}, queue.Permanent(fmt.Errorf("导出包 %d 字节，超过任务结果上限 %d 字节：请先用 platform.app.export 导出", len(raw), maxInlineExportBytes))
			}
			result["backup"] = map[string]any{"bytes": len(raw), "content": string(raw)}
		}
	}
	// 4–6. 撤销成员关系、DROP schema、DROP 角色：正式版与测试环境（<key>@test，第 6.20 节）。
	for _, r := range []string{app, store.AppRef(app, contract.EnvTest)} {
		if err := store.RevokeAppRuntime(ctx, a.migrator, r); err != nil {
			return queue.Outcome{}, err
		}
		if err := store.DropAppSchemas(ctx, a.migrator, r); err != nil {
			return queue.Outcome{}, err
		}
		if err := store.DropAppRoles(ctx, a.migrator, r); err != nil {
			return queue.Outcome{}, err
		}
	}
	// 7. 删除附件。
	if d, ok := a.files.(files.AppDeleter); ok && a.files != nil {
		if err := d.DeleteApp(ctx, app); err != nil {
			return queue.Outcome{}, err
		}
	}
	// 8. 清理（以 zeokeel_platform_owner：data_key 中的应用 DEK、任务记录与应用状态）。
	err = store.MigratorTx(ctx, a.migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM platform.job WHERE app_key = $1`, app); err != nil {
			return fmt.Errorf("删除应用任务: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM platform.data_key WHERE id = $1`, "dek_app_"+app); err != nil {
			return fmt.Errorf("删除应用数据密钥: %w", err)
		}
		tag, err := tx.Exec(ctx, `UPDATE platform.app SET status = 'deleted', deleted_at = now(), test_env_status = 'none' WHERE key = $1 AND status <> 'deleted'`, app)
		if err != nil {
			return fmt.Errorf("更新应用状态: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAppStatus, App: app, Status: "deleted"})
	})
	if err != nil {
		return queue.Outcome{}, err
	}
	res, _ := json.Marshal(result)
	return queue.Outcome{Result: res}, nil
}
