package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 应用导出包 v2 的接入：导出任务生成 .zeokeel.tar.zst，app.import_data 任务在建库完成后导入数据与附件。

// importDataPoll 是等待建库任务完成的轮询间隔。
const importDataPoll = 3 * time.Second

// enqueueImportData 在 tx 中入队 app.import_data（同一应用同时只有一个）。
func enqueueImportData(ctx context.Context, tx store.DBTX, p importDataPayload) (uuid.UUID, error) {
	if err := p.validate(); err != nil {
		return uuid.Nil, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return uuid.Nil, err
	}
	id, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: importDataJobQueue, Kind: importDataJobKind, AppKey: p.App, Payload: b,
		UniqueKey: importDataUniqueKey(p.App), CreatedBy: p.CreatedBy})
	if err != nil {
		return uuid.Nil, fmt.Errorf("入队数据导入任务: %w", err)
	}
	return id, nil
}

// exportJobResultV2 是 v2 导出任务的结果：{format, versionNo, bytes, fileId, sha256, content?}；
// content 为只含 DSL 的 v1 兼容包（不超过 maxInlineExportBytes 时），可直接用于 platform.app.import 的 content。
func exportJobResultV2(m *bundle.Manifest, v1 *bundle.Bundle, size int64, fileID, sha string) json.RawMessage {
	out := map[string]any{"format": m.Format, "versionNo": m.VersionNo, "bytes": size, "fileId": fileID, "sha256": sha}
	if raw, err := bundle.Encode(v1); err == nil && len(raw) <= maxInlineExportBytes {
		out["content"] = string(raw)
	}
	res, _ := json.Marshal(out)
	return res
}

// bundler 返回接入 serve 依赖的 appBundler。
func (w *wiring) bundler() appBundler {
	b := appBundler{
		data:  dataBundleAdapter{w.data},
		model: w.dataModel,
		dsl: func(ctx context.Context, key, name string) (*bundle.Bundle, error) {
			return w.schema.ExportBundle(ctx, key, name)
		},
		knownUsers: w.knownUsers,
	}
	if w.files != nil {
		b.files = w.files
	}
	return b
}

// knownUsers 返回 ids 中在 platform.users 中存在的用户。
func (w *wiring) knownUsers(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := make(map[uuid.UUID]bool, len(ids))
	err := w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.users WHERE id = ANY ($1)`, ids)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		for _, id := range found {
			out[id] = true
		}
		return err
	})
	return out, err
}

// exportV2 生成 v2 导出包并保存为来源应用中归属 createdBy 的文件。
func (w *wiring) exportV2(ctx context.Context, p schema.ExportPayload) (json.RawMessage, error) {
	tmp, err := os.CreateTemp("", "zeokeel-export-*.tar.zst")
	if err != nil {
		return nil, fmt.Errorf("创建临时文件: %w", err)
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	h := sha256.New()
	m, v1, err := w.bundler().Export(ctx, p.App, p.Name, io.MultiWriter(tmp, h))
	if err != nil {
		return nil, err
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	id, err := w.files.SaveExport(ctx, p.App, p.CreatedBy, p.App+".zeokeel.tar.zst", "application/zstd", tmp)
	if err != nil {
		return nil, err
	}
	return exportJobResultV2(m, v1, size, p.App+"/"+id.String(), hex.EncodeToString(h.Sum(nil))), nil
}

// appProvisionState 返回应用状态，以及应用的建库任务是否已失败（dead / cancelled）。
func (w *wiring) appProvisionState(ctx context.Context, key string) (status string, failed bool, err error) {
	err = w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT status FROM platform.app WHERE key = $1`, key).Scan(&status); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.job WHERE kind = $1 AND app_key = $2 AND status IN ('dead', 'cancelled')
  AND NOT EXISTS (SELECT 1 FROM platform.job j2 WHERE j2.kind = $1 AND j2.app_key = $2 AND j2.status IN ('queued', 'running', 'succeeded')))`,
			schema.ProvisionJobKind, key).Scan(&failed)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在", key)
	}
	return status, failed, err
}

// importDataJobHandler 处理 app.import_data：应用仍在建库时稍后再试（不计失败次数）；建库失败时放弃；
// 应用可用后从来源文件（或 CLI 暂存的对象）读取导出包并导入数据与附件。
func (w *wiring) importDataJobHandler() queue.Handler {
	return queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		var p importDataPayload
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return queue.Outcome{}, queue.Permanent(fmt.Errorf("解码 %s 任务参数: %w", importDataJobKind, err))
		}
		if err := p.validate(); err != nil {
			return queue.Outcome{}, queue.Permanent(err)
		}
		status, failed, err := w.appProvisionState(ctx, p.App)
		if err != nil {
			return queue.Outcome{}, err
		}
		switch {
		case status == "provisioning" && failed:
			return queue.Outcome{}, queue.Permanent(fmt.Errorf("应用 %s 的建库任务失败，未导入数据", p.App))
		case status == "provisioning":
			return queue.Outcome{Continue: &queue.Continuation{RunAt: time.Now().Add(importDataPoll), UniqueKey: importDataUniqueKey(p.App)}}, nil
		case status != "active" && status != "disabled":
			return queue.Outcome{}, queue.Permanent(fmt.Errorf("应用 %s 的状态为 %s，未导入数据", p.App, status))
		}
		if w.files == nil {
			return queue.Outcome{}, queue.Permanent(contract.Errorf(contract.CodeUnavailable, "文件存储未启用，无法读取导出包"))
		}
		var rc io.ReadCloser
		if p.Blob != "" {
			rc, err = w.files.OpenObject(ctx, p.App, p.Blob)
		} else {
			var id uuid.UUID
			if id, err = uuid.Parse(p.FileID); err == nil {
				rc, _, err = w.files.Open(ctx, p.SourceApp, id, p.CreatedBy)
			}
		}
		if err != nil {
			return queue.Outcome{}, queue.Permanent(fmt.Errorf("打开导出包: %w", err))
		}
		stats, err := w.bundler().Import(ctx, p.App, rc)
		rc.Close()
		if err != nil {
			if c := contract.AsError(err); c != nil && (c.Code == contract.CodeValidationFailed || c.Code == contract.CodeConflict) {
				return queue.Outcome{}, queue.Permanent(err)
			}
			return queue.Outcome{}, err
		}
		if p.Blob != "" {
			if err := w.files.DeleteObjectIfUnused(ctx, p.App, p.Blob); err != nil {
				return queue.Outcome{}, err
			}
		}
		if w.search != nil { // 导入的记录没有经过 search.index：为全部记录重建检索索引
			if err := w.platformTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
				b, _ := json.Marshal(appReindexPayload{App: p.App})
				_, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueBackfill, Kind: appReindexJobKind, AppKey: p.App,
					Payload: b, UniqueKey: appReindexJobKind + ":" + p.App, CreatedBy: p.CreatedBy})
				return err
			}); err != nil {
				return queue.Outcome{}, fmt.Errorf("入队检索重建任务: %w", err)
			}
		}
		res, _ := json.Marshal(stats)
		return queue.Outcome{Result: res}, nil
	}}
}

// appReindexJobHandler 处理 app.search_reindex：为应用全部对象的全部记录重建检索索引（与 search.index 相同的重建）。
func (w *wiring) appReindexJobHandler() queue.Handler {
	return queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		var p appReindexPayload
		if err := json.Unmarshal(j.Payload, &p); err != nil || p.App == "" {
			return queue.Outcome{}, queue.Permanent(fmt.Errorf("解码 %s 任务参数: %v", appReindexJobKind, err))
		}
		if w.search == nil {
			return queue.Outcome{}, nil
		}
		// 先按当前设置同步本实例的分词器：入队的实例与执行的实例可能不同，执行者可能尚未处理 settings_changed（第 13.2.1 节）
		if err := w.syncDict(ctx); err != nil {
			return queue.Outcome{}, err
		}
		m, err := w.dataModel(ctx, p.App)
		if err != nil {
			return queue.Outcome{}, err
		}
		objs := make([]string, 0, len(m.Objects))
		for _, o := range m.Objects {
			objs = append(objs, o.ID)
		}
		var vec vectorSyncer
		if w.sem != nil {
			vec = w.sem
		}
		ids := func(ctx context.Context, objectID string, after uuid.UUID, limit int) ([]uuid.UUID, error) {
			return w.data.RecordIDs(ctx, m, objectID, after, limit)
		}
		n, err := runAppReindex(ctx, p.App, objs, ids, appReindexBatch, w.search, vec)
		if err != nil {
			return queue.Outcome{}, err
		}
		res, _ := json.Marshal(map[string]int{"records": n})
		return queue.Outcome{Result: res}, nil
	}}
}
