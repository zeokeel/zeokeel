package main

// 附件文本提取（第 13.1.6 节）：上传完成（及 extract_text 读到 pending）时入队 file.extract_text 任务，
// 处理器执行 files.RunExtraction；提取完成后重建关联记录的检索索引（search_doc 的 file: 行，第 13.2.2 节）。

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

const fileExtractJobKind = "file.extract_text"

type fileExtractPayload struct {
	App    string    `json:"app"`
	FileID uuid.UUID `json:"fileId"`
}

// fileExtractJob 是一个文件的提取任务；unique_key 按文件去重。
func fileExtractJob(app string, id uuid.UUID) queue.NewJob {
	b, _ := json.Marshal(fileExtractPayload{App: app, FileID: id})
	return queue.NewJob{Queue: queue.QueueDefault, Kind: fileExtractJobKind, AppKey: app, Payload: b,
		UniqueKey: fileExtractJobKind + ":" + id.String()}
}

// enqueueFileExtraction 实现 files.Deps.EnqueueExtraction（在上传完成的应用 rw 事务中入队）。
func enqueueFileExtraction(ctx context.Context, tx pgx.Tx, app string, id uuid.UUID) error {
	_, _, err := queue.Enqueue(ctx, tx, fileExtractJob(app, id))
	return err
}

type textExtractor interface {
	RunExtraction(ctx context.Context, app string, fileID uuid.UUID) error
}

func runFileExtraction(ctx context.Context, payload []byte, ex textExtractor) error {
	var p fileExtractPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return queue.Permanent(fmt.Errorf("解析 %s 载荷: %w", fileExtractJobKind, err))
	}
	return ex.RunExtraction(ctx, p.App, p.FileID)
}

// reindexLinkedRecords 为关联了该文件的每条记录重建一次检索索引；检索未启用（idx 为空）时跳过。
func reindexLinkedRecords(ctx context.Context, idx recordIndexer, app string, links []files.Link) error {
	if idx == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, l := range links {
		k := l.ObjectID + "/" + l.RecordID.String()
		if seen[k] {
			continue
		}
		seen[k] = true
		if err := idx.Reindex(ctx, app, l.ObjectID, l.RecordID); err != nil {
			return fmt.Errorf("重建检索索引: %w", err)
		}
	}
	return nil
}

// onTextExtracted 是 files.Deps.OnTextExtracted（检索服务在 files 之后创建，调用时取得）。
func (w *wiring) onTextExtracted(ctx context.Context, app string, _ uuid.UUID, links []files.Link) error {
	if w.search == nil {
		return nil
	}
	return reindexLinkedRecords(ctx, w.search, app, links)
}

// startFileExtraction 在 worker 中登记提取任务处理器。
func (w *wiring) startFileExtraction() {
	if w.files == nil {
		return
	}
	w.worker.Handle(fileExtractJobKind, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		return queue.Outcome{}, runFileExtraction(ctx, j.Payload, w.files)
	}})
}
