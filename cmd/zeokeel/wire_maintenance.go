package main

// 本文件装配平台维护类定时任务（第 11.6 节）：签名密钥轮换检查（第 9.3.5 节）、
// 回收站清理（字段 / 对象回收站，第 6.12 节；软删除记录物理删除，第 7.8 节）。

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// signingKeyMaintainer 由 *oauth.Server 实现。
type signingKeyMaintainer interface {
	MaintainSigningKeys(ctx context.Context, dekID string) error
}

// signingKeyHook 返回签名密钥轮换检查任务：最新密钥满 90 天时轮换（新私钥用 dek_platform_secrets 加密），
// retiring 密钥满 24 小时后置为 retired。get 返回 nil（oauth 尚未创建）时跳过。
func signingKeyHook(get func() signingKeyMaintainer) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		m := get()
		if m == nil {
			return nil
		}
		return m.MaintainSigningKeys(ctx, dekPlatformSecrets)
	}
}

// maintainSigningKeys 是 SystemHooks.SigningKeys（oauth 在挂载路由时创建，晚于流程引擎）。
func (w *wiring) maintainSigningKeys(ctx context.Context) error {
	return signingKeyHook(func() signingKeyMaintainer {
		if w.oauth == nil {
			return nil
		}
		return w.oauth
	})(ctx)
}

type perAppEnqueuer func(ctx context.Context, q, kind string, payload func(app string) any) error

// trashCleanupHook 返回每天 03:00 的回收站清理任务：为每个应用入队字段 / 对象回收站清理（schema.PurgeJobKind）
// 与软删除记录清理（data.PurgeJobKind）。
func trashCleanupHook(enqueue perAppEnqueuer) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if err := enqueue(ctx, schema.PurgeJobQueue, schema.PurgeJobKind, func(app string) any { return schema.PurgePayload{App: app} }); err != nil {
			return err
		}
		return enqueue(ctx, data.PurgeJobQueue, data.PurgeJobKind, func(app string) any { return data.PurgePayload{App: app} })
	}
}

// enqueueTrashCleanup 是 SystemHooks.Trash。
func (w *wiring) enqueueTrashCleanup(ctx context.Context) error {
	return trashCleanupHook(w.enqueuePerApp)(ctx)
}

// dataPurgeHandler 处理 data.purge_deleted：按应用 key 取当前快照（含 retention.trashDays）后物理删除到期的软删除记录。
func dataPurgeHandler(snapshot func(ctx context.Context, app string) (*model.App, error),
	purge func(ctx context.Context, app *model.App) (int64, error)) queue.Handler {
	return queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		p, err := data.DecodePurgePayload(j.Payload)
		if err != nil {
			return queue.Outcome{}, queue.Permanent(err)
		}
		app, err := snapshot(ctx, p.App)
		if err != nil {
			return queue.Outcome{}, fmt.Errorf("应用 %s 的快照不可用: %w", p.App, err)
		}
		n, err := purge(ctx, app)
		if err != nil {
			return queue.Outcome{}, err
		}
		res, _ := json.Marshal(map[string]int64{"purged": n})
		return queue.Outcome{Result: res}, nil
	}}
}

// registerMaintenanceJobs 在 worker 中登记维护类任务的处理器。
func (w *wiring) registerMaintenanceJobs() {
	w.worker.Handle(data.PurgeJobKind, dataPurgeHandler(w.dataModel, w.data.PurgeDeleted))
}
