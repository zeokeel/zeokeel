package main

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 应用删除（第 6.19.2 节）的接入：platform.app.delete 入队 app.delete（appdelete.go 处理），
// 各实例收到 app_status（deleting）后确认卸载。

// EnqueueDelete 入队 app.delete 任务。
func (appLifecycle) EnqueueDelete(ctx context.Context, tx pgx.Tx, app platform.AppRecord, exportBackup bool, createdBy uuid.UUID) (uuid.UUID, error) {
	return enqueueAppDelete(ctx, tx, app.ID, app.Key, exportBackup, createdBy)
}

// ackAppUnloaded 在 platform.instance.loaded 中写入 "<key>": -1，表示本实例已卸载该应用（第 6.19.2 节第 2 步）。
// app 为正式版 key 时同时写入测试环境 "<key>@test": -1（删除应用时两套环境一并卸载）；app 为 "<key>@test" 时只写测试环境。
func (w *wiring) ackAppUnloaded(ctx context.Context, app string) error {
	refs := []string{app}
	if key, env := store.SplitAppRef(app); !env.IsTest() {
		refs = append(refs, store.AppRef(key, contract.EnvTest))
	}
	return store.InTx(ctx, w.pools.Runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")},
		func(ctx context.Context, tx pgx.Tx) error {
			for _, r := range refs {
				if err := store.SetInstanceLoaded(ctx, tx, w.instanceID.String(), r, -1); err != nil {
					return err
				}
			}
			return nil
		})
}

// registerAppDelete 注册 app.delete 任务处理器（startWorkers 调用）。
func (w *wiring) registerAppDelete() {
	st, err := openFileStore(w.env.cfg, w.env.cfg.Files.Backend)
	if err != nil {
		w.log().Error("应用删除任务无法打开附件存储，删除应用时不删除附件", "err", err)
		st = nil
	}
	del := newAppDeleter(w.pools.Runtime, w.pools.Migrator, st)
	del.export = func(ctx context.Context, app, name string) ([]byte, error) {
		b, err := w.schema.ExportBundle(ctx, app, name)
		if err != nil {
			return nil, err
		}
		return bundle.Encode(b)
	}
	del.abort = w.abortOpenMigrations
	w.worker.Handle(appDeleteJobKind, del.handler())
}

// abortOpenMigrations 中止应用未结束且未在执行的迁移（approved / paused / failed）；running 的迁移由第 2 步等待其任务结束。
// 应用的系统表不存在（创建未完成）时没有可中止的迁移。
func (w *wiring) abortOpenMigrations(ctx context.Context, app string) error {
	ms, err := w.schema.ListMigrations(ctx, app, 100)
	if err != nil {
		w.log().Warn("删除应用：读取迁移失败，跳过中止", "app", app, "err", err)
		return nil
	}
	system := uuid.MustParse(store.SystemUserID)
	for _, m := range ms {
		switch m.Status {
		case "approved", "paused", "failed":
			if _, err := w.schema.Abort(ctx, app, system, m.ID); err != nil {
				var ce *contract.Error
				if errors.As(err, &ce) && ce.Code == contract.CodeConflict {
					continue // 已发布新版本等：schema 随后整体删除
				}
				return err
			}
		}
	}
	return nil
}
